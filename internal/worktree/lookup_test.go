package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
)

func TestLookupWorker(t *testing.T) {
	repo := newRepo(t, "main")
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()
	res, err := m.Create(ctx, "feat-a", "")
	if err != nil {
		t.Fatal(err)
	}

	sub := filepath.Join(res.Path, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{res.Path, sub} {
		rec, err := LookupWorker(ctx, dir, stateDir)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if rec.Slug != "feat-a" || rec.Branch != "steward/feat-a" {
			t.Fatalf("기록 = %+v", rec)
		}
	}

	// 기록 없이 직접 만든 worktree
	manual := filepath.Join(t.TempDir(), "manual")
	run(t, repo, "worktree", "add", manual, "-b", "steward/manual")
	// detached HEAD worktree
	detached := filepath.Join(t.TempDir(), "detached")
	run(t, repo, "worktree", "add", "--detach", detached)

	notWorker := map[string]string{
		"메인 체크아웃":        repo,
		"기록 없는 worktree": manual,
		"detached HEAD":  detached,
		"git 아님":         t.TempDir(),
	}
	for name, dir := range notWorker {
		if _, err := LookupWorker(ctx, dir, stateDir); !errors.Is(err, ErrNotWorker) {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	// 다른 상태 폴더(기록 없음)에서는 같은 worktree도 거부한다.
	if _, err := LookupWorker(ctx, res.Path, t.TempDir()); !errors.Is(err, ErrNotWorker) {
		t.Errorf("다른 상태 폴더: err = %v", err)
	}
}

func TestRecordForSlug(t *testing.T) {
	a := state.Worktree{Slug: "job", RepoRoot: "/r1", Path: "/r1-wt/job"}
	b := state.Worktree{Slug: "job", RepoRoot: "/r2", Path: "/r2-wt/job"}
	other := state.Worktree{Slug: "x", RepoRoot: "/r1", Path: "/r1-wt/x"}
	if got, err := RecordForSlug("job", nil, []state.Worktree{a, other}); err != nil || got != a {
		t.Fatalf("하나뿐: %+v %v", got, err)
	}
	if _, err := RecordForSlug("job", nil, []state.Worktree{a, b}); err == nil || !strings.Contains(err.Error(), "같은 slug(job)의 worktree 기록이 여러 개") || strings.Contains(err.Error(), "--worktree") {
		t.Fatalf("여러 개: %v", err)
	}
	workers := []state.Worker{{Slug: "job"}, {Slug: "job", Worktree: "/r2-wt/job"}}
	if got, err := RecordForSlug("job", workers, []state.Worktree{a, b}); err != nil || got != b {
		t.Fatalf("워커 기록의 경로 우선: %+v %v", got, err)
	}
	if _, err := RecordForSlug("job", []state.Worker{{Slug: "job", Worktree: "/elsewhere"}}, []state.Worktree{a}); err == nil || !strings.Contains(err.Error(), "/elsewhere") {
		t.Fatalf("워커 경로가 기록에 없음: %v", err)
	}
	if _, err := RecordForSlug("nope", nil, []state.Worktree{a}); err == nil || !strings.Contains(err.Error(), "worktree 기록이 없습니다") {
		t.Fatalf("기록 없음: %v", err)
	}
}
