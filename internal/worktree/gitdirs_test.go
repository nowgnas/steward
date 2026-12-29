package worktree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
)

// createdWorktree는 steward wt create와 같은 방식(Manager.Create)으로 만든 worktree 기록을 돌려준다.
func createdWorktree(t *testing.T, repo string) state.Worktree {
	t.Helper()
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job", "")
	if err != nil {
		t.Fatal(err)
	}
	return state.Worktree{Slug: "job", Path: res.Path, RepoRoot: repo, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit}
}

// TestVerifyGitDirs는 steward wt create로 만든 worktree는 통과하고, 워커가 .git 파일을 다른 저장소·다른
// worktree의 gitdir로 바꾸거나 기록된 메인 저장소가 다르면 오류인지 본다.
func TestVerifyGitDirs(t *testing.T) {
	repo := newRepo(t, "main")
	wt := createdWorktree(t, repo)
	ctx := context.Background()
	if err := VerifyGitDirs(ctx, wt); err != nil {
		t.Fatalf("정상 linked worktree: %v", err)
	}
	sub := filepath.Join(wt.Path, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyGitDirs(ctx, state.Worktree{Path: sub, RepoRoot: repo}); err == nil {
		t.Fatal("worktree 안 하위 폴더는 기록된 worktree 최상위가 아님")
	}
	for _, rec := range []state.Worktree{
		{Path: wt.Path},
		{Path: wt.Path, RepoRoot: "relative"},
		{Path: wt.Path, RepoRoot: newRepo(t, "main")},
		{Path: "", RepoRoot: repo},
	} {
		if err := VerifyGitDirs(ctx, rec); err == nil {
			t.Errorf("%+v: 오류여야 함", rec)
		}
	}
	if err := VerifyGitDirs(ctx, state.Worktree{Path: repo, RepoRoot: repo}); err == nil {
		t.Fatal("메인 체크아웃(.git 폴더)은 linked worktree가 아님")
	}

	dotGit := filepath.Join(wt.Path, ".git")
	orig, err := os.ReadFile(dotGit)
	if err != nil {
		t.Fatal(err)
	}
	restore := func() {
		t.Helper()
		if err := os.RemoveAll(dotGit); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dotGit, orig, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 다른 저장소를 가리키는 .git 파일.
	other := newRepo(t, "main")
	writeFile(t, dotGit, "gitdir: "+filepath.Join(other, ".git")+"\n")
	if err := VerifyGitDirs(ctx, wt); err == nil {
		t.Fatal("다른 저장소를 가리키는 .git: 오류여야 함")
	}
	restore()

	// 같은 저장소의 다른 worktree gitdir을 빌려 쓰는 .git 파일.
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state2"))
	res2, err := m.Create(ctx, "other", "")
	if err != nil {
		t.Fatal(err)
	}
	otherDotGit, err := os.ReadFile(filepath.Join(res2.Path, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dotGit, string(otherDotGit))
	if err := VerifyGitDirs(ctx, wt); err == nil || !strings.Contains(err.Error(), "이 worktree") {
		t.Fatalf("다른 worktree의 gitdir: %v", err)
	}
	restore()

	// .git을 독립 저장소 폴더로 바꿔 넣은 경우.
	if err := os.Remove(dotGit); err != nil {
		t.Fatal(err)
	}
	run(t, wt.Path, "init", "-q")
	if err := VerifyGitDirs(ctx, wt); err == nil {
		t.Fatal(".git 폴더(독립 저장소): 오류여야 함")
	}
	restore()

	// gitdir의 commondir을 다른 저장소로 바꾼 경우.
	gitDir := strings.TrimSpace(strings.TrimPrefix(string(orig), "gitdir:"))
	commondir := filepath.Join(gitDir, "commondir")
	keep, err := os.ReadFile(commondir)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, commondir, filepath.Join(other, ".git")+"\n")
	if err := VerifyGitDirs(ctx, wt); err == nil {
		t.Fatal("commondir 변경: 오류여야 함")
	}
	writeFile(t, commondir, string(keep))
	if err := VerifyGitDirs(ctx, wt); err != nil {
		t.Fatalf("되돌린 뒤: %v", err)
	}
}
