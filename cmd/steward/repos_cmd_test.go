package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

func TestCollectRepos(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 22, h, 0, 0, 0, time.UTC) }
	uses := []state.RepoUse{{Path: "/r/old", LastUsed: at(1)}, {Path: "/r/gone", LastUsed: at(9)}, {Path: "/r/b", LastUsed: at(2)}}
	wts := []state.Worktree{{RepoRoot: "/r/a", CreatedAt: at(3)}, {RepoRoot: "/r/a", CreatedAt: at(4)}, {RepoRoot: "/r/b", CreatedAt: at(1)}}
	workers := []state.Worker{
		{RepoRoot: "/r/b", Status: "running", UpdatedAt: at(5)},
		{RepoRoot: "/r/b", Status: "done", UpdatedAt: at(2)},
		{RepoRoot: "/r/a", Status: "review", UpdatedAt: at(3)},
	}
	got := collectRepos(uses, wts, workers, func(p string) bool { return p != "/r/gone" })
	var names []string
	for _, r := range got {
		names = append(names, r.Name)
	}
	if strings.Join(names, ",") != "b,a,old" {
		t.Fatalf("최근 사용 순·없는 경로 제외 = %v", names)
	}
	if b := got[0]; !b.LastUsed.Equal(at(5)) || b.Worktrees != 1 || b.ActiveWorkers != 1 {
		t.Fatalf("b = %+v", b)
	}
	if a := got[1]; !a.LastUsed.Equal(at(4)) || a.Worktrees != 2 || a.ActiveWorkers != 1 {
		t.Fatalf("a = %+v", a)
	}
}

func TestTouchRepoKeepsNewestAndCaps(t *testing.T) {
	s := state.Open(t.TempDir())
	t0 := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 55; i++ {
		if err := s.TouchRepo(filepath.Join("/r", string(rune('a'+i%26)), string(rune('a'+i/26))), t0.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.TouchRepo("/r/a/a", t0.Add(-time.Hour)); err != nil { // 더 오래된 시각은 덮어쓰지 않음
		t.Fatal(err)
	}
	list, err := s.ListRepoUses()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 50 || list[0].Path != "/r/c/c" {
		t.Fatalf("상한 50·최근 순: %d개, 첫 항목 %+v", len(list), list[0])
	}
	for _, u := range list {
		if u.Path == "/r/a/a" {
			t.Fatal("가장 오래된 기록은 상한을 넘으면 빠져야 함")
		}
	}
}

// TestReposRemembersAfterCleanup은 wt create로 쓴 저장소가 worktree·워커 기록을 지운 뒤에도 후보로 남는지 본다.
func TestReposRemembersAfterCleanup(t *testing.T) {
	isolate(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(t.TempDir(), "my-repo")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if code, out, _ := runApp("", "repos"); code != exitOK || !strings.Contains(out, "기록이 없습니다") {
		t.Fatalf("기록 없음: %d %q", code, out)
	}
	if code, _, stderr := runApp("", "wt", "create", "job", "--repo", repo); code != exitOK {
		t.Fatalf("wt create: %s", stderr)
	}
	if code, _, stderr := runApp("", "wt", "clean", "--include-fresh", "--apply", "--repo", repo); code != exitOK {
		t.Fatalf("wt clean: %s", stderr)
	}
	code, out, _ := runApp("", "repos", "--json")
	var res reposOutput
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != exitOK {
		t.Fatalf("json: %d %v %q", code, err, out)
	}
	if len(res.Repos) != 1 || res.Repos[0].Name != "my-repo" || res.Repos[0].Worktrees != 0 || res.Repos[0].LastUsed.IsZero() {
		t.Fatalf("정리 후에도 기억: %+v", res.Repos)
	}
	if code, out, _ := runApp("", "repos"); code != exitOK || !strings.Contains(out, "1. my-repo") {
		t.Fatalf("텍스트: %q", out)
	}
	for _, args := range [][]string{{"repos", "x"}, {"repos", "--limit", "0"}} {
		if code, _, _ := runApp("", args...); code != exitUsage {
			t.Errorf("%v: %d", args, code)
		}
	}
}
