package worktree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLookupWorker(t *testing.T) {
	repo := newRepo(t, "main")
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()
	res, err := m.Create(ctx, "feat-a")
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
