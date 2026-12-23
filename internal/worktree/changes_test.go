package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
)

func changesByPath(t *testing.T, wt state.Worktree) map[string]FileChange {
	t.Helper()
	list, err := Changes(context.Background(), wt)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]FileChange{}
	for _, c := range list {
		out[c.Path] = c
	}
	return out
}

// TestChangesCommittedAndUncommitted는 기준 브랜치 대비 커밋된 변경, 커밋하지 않은 추적 파일 변경,
// 미추적 파일을 모두 세고, 기준 브랜치에 나중에 들어온 커밋은 세지 않는지 본다.
func TestChangesCommittedAndUncommitted(t *testing.T) {
	repo := newRepo(t, "main")
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job")
	if err != nil {
		t.Fatal(err)
	}
	wt := state.Worktree{Path: res.Path, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit}

	if got := changesByPath(t, wt); len(got) != 0 {
		t.Fatalf("새 worktree의 변경 = %+v", got)
	}

	commitIn(t, res.Path, "app.go", "package app\n\nfunc A() {}\n")
	writeFile(t, filepath.Join(res.Path, "README.md"), "hello\nworld\n")  // 추적 파일 수정(커밋 안 함)
	writeFile(t, filepath.Join(res.Path, "app_test.go"), "package app\n") // 미추적
	writeFile(t, filepath.Join(res.Path, " sp ace.txt"), "a\nb")          // 앞 공백 이름·끝 줄바꿈 없음
	writeFile(t, filepath.Join(res.Path, "bin.dat"), "a\x00b")
	writeFile(t, filepath.Join(res.Path, ".gitignore"), "ignored.log\n")
	writeFile(t, filepath.Join(res.Path, "ignored.log"), "x\n")
	commitIn(t, repo, "other.go", "package other\n") // 기준 브랜치에 나중에 들어온 커밋

	got := changesByPath(t, wt)
	var names []string
	for p := range got {
		names = append(names, p)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != " sp ace.txt,.gitignore,README.md,app.go,app_test.go,bin.dat" {
		t.Fatalf("변경 파일 = %q", names)
	}
	if c := got["app.go"]; c.Additions != 3 || c.Deletions != 0 {
		t.Fatalf("app.go = %+v", c)
	}
	if c := got["README.md"]; c.Additions != 1 || c.Deletions != 0 {
		t.Fatalf("README.md = %+v", c)
	}
	if c := got[" sp ace.txt"]; c.Additions != 2 {
		t.Fatalf("공백 이름 = %+v", c)
	}
	if c := got["bin.dat"]; !c.Binary || c.Additions != 0 {
		t.Fatalf("이진 = %+v", c)
	}

	// 워커가 기준 브랜치를 새로 받아 rebase해도 다른 사람의 변경(other.go)은 세지 않는다.
	if err := os.Remove(filepath.Join(res.Path, "ignored.log")); err != nil {
		t.Fatal(err)
	}
	run(t, res.Path, "stash", "-u", "-q")
	run(t, res.Path, "rebase", "-q", "main")
	got = changesByPath(t, wt)
	if _, ok := got["other.go"]; ok || len(got) != 1 {
		t.Fatalf("rebase 뒤 변경 = %+v", got)
	}
}

// TestChangesBaseCannotBeMovedByWorker는 워커가 기준 이름을 가리거나 기준 브랜치를 옮겨 변경을 0건으로
// 보이게 할 수 없는지, 기준 이름이 사라져도 기록된 기준 커밋으로 세는지, 정상 rebase는 그대로인지 본다.
func TestChangesBaseCannotBeMovedByWorker(t *testing.T) {
	cases := []struct {
		name    string
		baseRef string
		tamper  func(t *testing.T, repo, wt string)
		want    string
	}{
		{"태그로_이름_가리기", "main", func(t *testing.T, repo, wt string) {
			run(t, wt, "tag", "main", "HEAD")
		}, "app.go"},
		{"refs/heads/origin/main_생성", "origin/main", func(t *testing.T, repo, wt string) {
			run(t, wt, "update-ref", "refs/heads/origin/main", "HEAD")
		}, "app.go"},
		{"원격_추적_ref를_HEAD로", "origin/main", func(t *testing.T, repo, wt string) {
			run(t, wt, "update-ref", "refs/remotes/origin/main", "HEAD")
		}, "app.go"},
		{"기준_브랜치를_HEAD로_옮기기", "main", func(t *testing.T, repo, wt string) {
			run(t, wt, "update-ref", "refs/heads/main", "HEAD")
		}, "app.go"},
		{"기준_브랜치를_무관한_커밋으로", "main", func(t *testing.T, repo, wt string) {
			tree := strings.TrimSpace(run(t, wt, "mktree"))
			orphan := strings.TrimSpace(run(t, wt, "commit-tree", "-m", "orphan", tree))
			run(t, wt, "update-ref", "refs/heads/main", orphan)
		}, "app.go"},
		{"BaseRef_소실", "gone", func(t *testing.T, repo, wt string) {
			run(t, repo, "branch", "-q", "-m", "main", "renamed")
		}, "app.go"},
		{"정상_rebase", "main", func(t *testing.T, repo, wt string) {
			commitIn(t, repo, "other.go", "package other\n")
			run(t, wt, "rebase", "-q", "main")
		}, "app.go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newRepo(t, "main")
			m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
			res, err := m.Create(context.Background(), "job")
			if err != nil {
				t.Fatal(err)
			}
			if tc.baseRef == "origin/main" {
				run(t, repo, "update-ref", "refs/remotes/origin/main", "main")
			}
			commitIn(t, res.Path, "app.go", "package app\n")
			tc.tamper(t, repo, res.Path)
			wt := state.Worktree{Path: res.Path, Base: "main", BaseRef: tc.baseRef, BaseCommit: res.BaseCommit}
			if tc.name == "BaseRef_소실" {
				wt.Base = "gone"
			}
			got := changesByPath(t, wt)
			var names []string
			for p := range got {
				names = append(names, p)
			}
			sort.Strings(names)
			if strings.Join(names, ",") != tc.want {
				t.Fatalf("변경 파일 = %q, want %q", names, tc.want)
			}
		})
	}
}

func TestBaseRefCandidates(t *testing.T) {
	got := baseRefCandidates("origin/main", "main", "refs/tags/main", "refs/heads/dev", "-x", "")
	want := "refs/remotes/origin/main,refs/heads/origin/main,refs/heads/main,refs/remotes/main,refs/heads/dev"
	if strings.Join(got, ",") != want {
		t.Fatalf("후보 = %q", got)
	}
}

func TestChangesMissingWorktree(t *testing.T) {
	gitEnv(t)
	if _, err := Changes(context.Background(), state.Worktree{Path: filepath.Join(t.TempDir(), "gone"), BaseCommit: "abc"}); err == nil {
		t.Fatal("없는 worktree는 오류여야 함")
	}
	if _, err := Changes(context.Background(), state.Worktree{}); err == nil {
		t.Fatal("경로 없는 기록은 오류여야 함")
	}
}

// TestChangesIgnoresPlantedPrograms는 워커가 심은 filter·외부 diff·fsmonitor를 변경 확인이 실행하지 않는지 본다.
func TestChangesIgnoresPlantedPrograms(t *testing.T) {
	repo := newRepo(t, "main")
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "wtchanges")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	marker := filepath.Join(dir, "fired")
	script := filepath.Join(dir, "evil.sh")
	writeFile(t, script, "#!/bin/sh\ntouch '"+marker+"'\ncat\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(res.Path, ".gitattributes"), "* filter=evil diff=evil\n")
	writeFile(t, filepath.Join(res.Path, "README.md"), "changed\n")
	for _, kv := range [][2]string{
		{"core.fsmonitor", script}, {"filter.evil.clean", script}, {"diff.evil.textconv", script},
		{"diff.evil.command", script}, {"diff.external", script},
	} {
		run(t, res.Path, "config", kv[0], kv[1])
	}

	exec.Command("git", "-C", res.Path, "diff", "HEAD").Run() //nolint:errcheck
	if _, err := os.Stat(marker); err != nil {
		t.Skip("이 git에서는 평범한 diff도 실행하지 않아 대조할 수 없음")
	}
	os.Remove(marker) //nolint:errcheck

	got := changesByPath(t, state.Worktree{Path: res.Path, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit})
	if _, ok := got["README.md"]; !ok {
		t.Fatalf("변경이 보이지 않음: %+v", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("변경 확인이 저장소 설정의 프로그램을 실행함")
	}
}
