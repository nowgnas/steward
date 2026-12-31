package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

// gitEnv는 사용자·시스템 git 설정의 영향을 받지 않게 한다.
func gitEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git이 없어 건너뜀")
	}
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newRepo는 <tmp>/repo에 main 브랜치와 커밋 1개가 있는 저장소를 만든다.
func newRepo(t *testing.T, branch string) string {
	t.Helper()
	gitEnv(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "init", "-q", "-b", branch)
	writeFile(t, filepath.Join(repo, "README.md"), "hello\n")
	run(t, repo, "add", ".")
	run(t, repo, "commit", "-q", "-m", "init")
	return repo
}

func newManager(t *testing.T, repo, stateDir string) *Manager {
	t.Helper()
	m, err := Open(context.Background(), Options{Repo: repo, StateDir: stateDir, Now: func() time.Time { return time.Unix(1700000000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func commitIn(t *testing.T, dir, file, body string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, file), body)
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "change "+file)
}

func TestValidSlug(t *testing.T) {
	ok := []string{"a", "fix-1", "0abc", strings.Repeat("a", 63)}
	bad := []string{"", "-a", "A", "a_b", "a/b", "a.b", "한글", "a b", strings.Repeat("a", 64), "..", "a\n"}
	for _, s := range ok {
		if !ValidSlug(s) {
			t.Errorf("%q는 허용이어야 함", s)
		}
	}
	for _, s := range bad {
		if ValidSlug(s) {
			t.Errorf("%q는 거부해야 함", s)
		}
	}
}

func TestCreate(t *testing.T) {
	repo := newRepo(t, "main")
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()

	res, err := m.Create(ctx, "feat-a", "")
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(filepath.Dir(repo), "repo-wt", "feat-a")
	if res.Path != wantPath || res.Branch != "steward/feat-a" || res.Base != "main" {
		t.Fatalf("결과 = %+v", res)
	}
	if head := run(t, repo, "rev-parse", "main"); res.BaseCommit != head {
		t.Fatalf("baseCommit = %s, want %s", res.BaseCommit, head)
	}
	if got := run(t, res.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "steward/feat-a" {
		t.Fatalf("worktree 브랜치 = %s", got)
	}
	rec, ok, err := state.Open(stateDir).GetWorktree(repo, "steward/feat-a")
	if err != nil || !ok {
		t.Fatalf("상태 기록 없음: %v", err)
	}
	if rec.BaseCommit != res.BaseCommit || rec.Path != wantPath || rec.Slug != "feat-a" || rec.CreatedAt.IsZero() {
		t.Fatalf("상태 기록 = %+v", rec)
	}

	if _, err := m.Create(ctx, "feat-a", ""); err == nil || errors.Is(err, ErrInvalidSlug) {
		t.Fatalf("같은 브랜치는 실행 오류여야 함: %v", err)
	}
	for _, bad := range []string{"Feat", "-x", "a/b", ""} {
		if _, err := m.Create(ctx, bad, ""); !errors.Is(err, ErrInvalidSlug) {
			t.Fatalf("%q: ErrInvalidSlug여야 함: %v", bad, err)
		}
	}

	// 다른 worktree 안에서 실행해도 메인 저장소 기준 위치를 쓴다(../repo-wt-wt 금지).
	inner := newManager(t, filepath.Join(res.Path), stateDir)
	if inner.MainRoot() != repo {
		t.Fatalf("worktree 안에서 메인 저장소 = %s", inner.MainRoot())
	}
	res2, err := inner.Create(ctx, "feat-b", "")
	if err != nil {
		t.Fatal(err)
	}
	if res2.Path != filepath.Join(filepath.Dir(repo), "repo-wt", "feat-b") {
		t.Fatalf("중첩된 위치: %s", res2.Path)
	}
}

// TestCreateWithBranch는 브랜치 이름을 주면 접두어 없이 그대로 쓰고, 잘못된 이름은 만들기 전에 거부하는지 본다.
func TestCreateWithBranch(t *testing.T) {
	repo := newRepo(t, "main")
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()

	for _, bad := range []string{"-x", "a..b", "a b", " feat", "bad~1", "@", "refs/heads/foo"} {
		if _, err := m.Create(ctx, "feat-a", bad); !errors.Is(err, ErrInvalidBranch) {
			t.Fatalf("%q: ErrInvalidBranch여야 함: %v", bad, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(repo), "repo-wt", "feat-a")); err == nil {
		t.Fatal("잘못된 브랜치 이름이면 worktree 폴더가 만들어지면 안 됨")
	}

	res, err := m.Create(ctx, "feat-a", "feature/login")
	if err != nil {
		t.Fatal(err)
	}
	if res.Branch != "feature/login" || res.Slug != "feat-a" {
		t.Fatalf("결과 = %+v", res)
	}
	if got := run(t, res.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != "feature/login" {
		t.Fatalf("worktree 브랜치 = %s", got)
	}
	if rec, ok, err := state.Open(stateDir).GetWorktree(repo, "feature/login"); err != nil || !ok || rec.Slug != "feat-a" {
		t.Fatalf("상태 기록 = %+v %v", rec, err)
	}
	if _, err := m.Create(ctx, "feat-b", "feature/login"); err == nil {
		t.Fatal("이미 있는 브랜치는 실행 오류여야 함")
	}
}

// TestCreateRejectsBranchOnOrigin은 직접 준 브랜치 이름이 origin에만 있으면 원격과 갈라지는 새 브랜치를
// 만들지 않고, 기본 이름(steward/<slug>)은 기존처럼 원격 추적 ref와 무관하게 만드는지 본다.
func TestCreateRejectsBranchOnOrigin(t *testing.T) {
	repo := newRepo(t, "main")
	head := run(t, repo, "rev-parse", "HEAD")
	run(t, repo, "update-ref", "refs/remotes/origin/feature/login", head)
	run(t, repo, "update-ref", "refs/remotes/origin/steward/feat-b", head)
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()

	_, err := m.Create(ctx, "feat-a", "feature/login")
	if err == nil || errors.Is(err, ErrInvalidBranch) || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("origin에 있는 이름은 실행 오류여야 함: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(repo), "repo-wt", "feat-a")); err == nil {
		t.Fatal("origin에 있는 이름이면 worktree 폴더가 만들어지면 안 됨")
	}
	if got := run(t, repo, "branch", "--list", "feature/login"); got != "" {
		t.Fatalf("로컬 브랜치가 만들어지면 안 됨: %q", got)
	}
	// 기본값과 같은 이름이라도 직접 주면 검사한다.
	if _, err := m.Create(ctx, "feat-b", "steward/feat-b"); err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("직접 준 steward/<slug>도 origin에 있으면 실행 오류여야 함: %v", err)
	}
	if _, err := m.Create(ctx, "feat-b", ""); err != nil {
		t.Fatalf("기본 이름은 기존처럼 만들어야 함: %v", err)
	}
}

// TestCreateRejectsBranchExpansion은 git이 다른 이름으로 확장하는 `@{-1}` 같은 입력을 만들기 전에 거부해
// 실제 생성 브랜치와 기록된 branch가 어긋나지 않는지 본다.
func TestCreateRejectsBranchExpansion(t *testing.T) {
	repo := newRepo(t, "main")
	run(t, repo, "checkout", "-q", "-b", "prev")
	run(t, repo, "checkout", "-q", "main")
	if got := run(t, repo, "check-ref-format", "--branch", "@{-1}"); got != "prev" {
		t.Fatalf("전제: @{-1}이 prev로 확장돼야 함, got %q", got)
	}
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()

	for _, bad := range []string{"@{-1}", "feat@{-1}"} {
		if _, err := m.Create(ctx, "feat-a", bad); !errors.Is(err, ErrInvalidBranch) {
			t.Fatalf("%q: ErrInvalidBranch여야 함: %v", bad, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(repo), "repo-wt", "feat-a")); err == nil {
		t.Fatal("확장 문법 브랜치면 worktree 폴더가 만들어지면 안 됨")
	}
	if _, ok, err := state.Open(stateDir).GetWorktree(repo, "prev"); err != nil || ok {
		t.Fatalf("확장된 브랜치로 기록되면 안 됨: ok=%v err=%v", ok, err)
	}
}

// TestCreateStopsOnCorruptState는 worktrees.json이 손상돼 있으면 git worktree·브랜치를 만들기 전에
// 멈추고(파일은 옮겨짐), 다시 실행하면 정상적으로 만들고 기록하는지 확인한다.
func TestCreateStopsOnCorruptState(t *testing.T) {
	repo := newRepo(t, "main")
	stateDir := filepath.Join(t.TempDir(), "state")
	writeFile(t, filepath.Join(stateDir, "worktrees.json"), "{")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()

	if _, err := m.Create(ctx, "feat-a", ""); !errors.Is(err, state.ErrCorrupt) {
		t.Fatalf("손상 오류여야 함: %v", err)
	}
	if out := run(t, repo, "branch", "--list", "steward/feat-a"); out != "" {
		t.Fatalf("브랜치가 만들어지면 안 됨: %q", out)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(repo), "repo-wt", "feat-a")); err == nil {
		t.Fatal("worktree 폴더가 만들어지면 안 됨")
	}
	if moved, _ := filepath.Glob(filepath.Join(stateDir, "worktrees.json.corrupt-*")); len(moved) != 1 {
		t.Fatalf("손상 파일은 옮겨져야 함: %v", moved)
	}

	if _, err := m.Create(ctx, "feat-a", ""); err != nil {
		t.Fatalf("다시 실행하면 만들어야 함: %v", err)
	}
	if _, ok, err := state.Open(stateDir).GetWorktree(repo, "steward/feat-a"); err != nil || !ok {
		t.Fatalf("상태 기록 없음: %v", err)
	}
}

func TestCreateWithWorktreeDir(t *testing.T) {
	repo := newRepo(t, "main")
	dir := filepath.Join(t.TempDir(), "custom")
	m, err := Open(context.Background(), Options{Repo: repo, WorktreeDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.Create(context.Background(), "x", "")
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(filepath.Join(dir, "x"))
	if res.Path != real {
		t.Fatalf("경로 = %s, want %s", res.Path, real)
	}
}

func TestBaseDetection(t *testing.T) {
	ctx := context.Background()

	master := newRepo(t, "master")
	if m := newManager(t, master, ""); m.Base() != "master" {
		t.Errorf("master 저장소 base = %s", m.Base())
	}

	repo := newRepo(t, "main")
	head := run(t, repo, "rev-parse", "HEAD")
	run(t, repo, "update-ref", "refs/remotes/origin/dev", head)
	run(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/dev")
	if m := newManager(t, repo, ""); m.Base() != "dev" {
		t.Errorf("origin/HEAD 기준 base = %s", m.Base())
	}

	run(t, repo, "branch", "release")
	m, err := Open(ctx, Options{Repo: repo, Base: "release"})
	if err != nil || m.Base() != "release" {
		t.Errorf("--base release: %v %v", m, err)
	}
	if _, err := Open(ctx, Options{Repo: repo, Base: "nope"}); err == nil {
		t.Error("없는 --base는 오류여야 함")
	}

	other := newRepo(t, "trunk")
	if _, err := Open(ctx, Options{Repo: other}); err == nil {
		t.Error("main/master가 없으면 오류여야 함")
	}
	if _, err := Open(ctx, Options{Repo: t.TempDir()}); err == nil {
		t.Error("git 저장소가 아니면 오류여야 함")
	}
}

type scenario struct {
	repo     string
	stateDir string
	m        *Manager
	paths    map[string]string
}

// buildScenario는 정리 판단의 모든 경우를 가진 저장소를 만든다.
func buildScenario(t *testing.T) scenario {
	t.Helper()
	repo := newRepo(t, "main")
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()
	paths := map[string]string{}
	create := func(slug string) string {
		res, err := m.Create(ctx, slug, "")
		if err != nil {
			t.Fatal(err)
		}
		paths[slug] = res.Path
		return res.Path
	}

	// fast-forward 머지: 머지 후 브랜치 HEAD == main HEAD지만 생성 기록으로 커밋이 있었음을 안다.
	p := create("ff-merged")
	commitIn(t, p, "ff.txt", "ff\n")
	run(t, repo, "merge", "-q", "--ff-only", "steward/ff-merged")

	for _, slug := range []string{"merged", "dirty-tracked", "dirty-untracked", "locked"} {
		p := create(slug)
		commitIn(t, p, slug+".txt", slug+"\n")
		run(t, repo, "merge", "-q", "--no-ff", "-m", "merge "+slug, "steward/"+slug)
	}
	writeFile(t, filepath.Join(paths["dirty-tracked"], "dirty-tracked.txt"), "changed\n")
	writeFile(t, filepath.Join(paths["dirty-untracked"], "sub", "new.txt"), "untracked\n")
	run(t, repo, "worktree", "lock", "--reason", "working", paths["locked"])

	p = create("unmerged")
	commitIn(t, p, "unmerged.txt", "x\n")

	// steward/ 접두어가 아닌 머지된 브랜치
	other := filepath.Join(filepath.Dir(repo), "other-wt")
	run(t, repo, "worktree", "add", "-q", other, "-b", "feature/other")
	commitIn(t, other, "other.txt", "o\n")
	run(t, repo, "merge", "-q", "--no-ff", "-m", "merge other", "feature/other")
	paths["other"] = other

	// 막 만든 worktree(커밋 없음): 기록이 있는 경우와 없는 경우
	create("fresh")
	manual := filepath.Join(filepath.Dir(repo), "repo-wt", "manual")
	run(t, repo, "worktree", "add", "-q", manual, "-b", "steward/manual", "main")
	paths["manual"] = manual

	// 고아: 폴더를 지운 worktree
	orphan := create("orphan")
	if err := os.RemoveAll(orphan); err != nil {
		t.Fatal(err)
	}
	return scenario{repo: repo, stateDir: stateDir, m: m, paths: paths}
}

func byBranch[T any](items []T, branch func(T) string) map[string]T {
	out := map[string]T{}
	for _, it := range items {
		out[branch(it)] = it
	}
	return out
}

func TestList(t *testing.T) {
	sc := buildScenario(t)
	res, err := sc.m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Base != "main" || res.Repo != sc.repo {
		t.Fatalf("결과 = %+v", res)
	}
	got := byBranch(res.Worktrees, func(i Info) string { return i.Branch })

	if w := got["main"]; !w.Main || w.Path != sc.repo || w.Steward {
		t.Errorf("main = %+v", w)
	}
	check := func(branch string, merged, dirty, locked, orphan bool) {
		t.Helper()
		w, ok := got[branch]
		if !ok {
			t.Errorf("%s 없음", branch)
			return
		}
		if w.Merged != merged || w.Dirty != dirty || w.Locked != locked || w.Orphan != orphan {
			t.Errorf("%s: merged=%v dirty=%v locked=%v orphan=%v, want %v %v %v %v",
				branch, w.Merged, w.Dirty, w.Locked, w.Orphan, merged, dirty, locked, orphan)
		}
	}
	check("steward/ff-merged", true, false, false, false)
	check("steward/merged", true, false, false, false)
	check("steward/dirty-tracked", true, true, false, false)
	check("steward/dirty-untracked", true, true, false, false)
	check("steward/locked", true, false, true, false)
	check("steward/unmerged", false, false, false, false)
	check("steward/fresh", true, false, false, false)
	check("steward/orphan", true, false, false, true)
	check("feature/other", true, false, false, false)
	if w := got["steward/locked"]; w.LockReason != "working" {
		t.Errorf("잠금 사유 = %q", w.LockReason)
	}
	for branch, w := range got {
		wantFresh := branch == "steward/fresh" || branch == "steward/manual"
		if w.Fresh != wantFresh {
			t.Errorf("%s: fresh=%v, want %v", branch, w.Fresh, wantFresh)
		}
	}
	if w := got["steward/orphan"]; !w.Missing {
		t.Errorf("고아는 경로 없음으로 표시돼야 함: %+v", w)
	}
}

func snapshot(t *testing.T, repo string) string {
	t.Helper()
	wt := run(t, repo, "worktree", "list", "--porcelain")
	br := run(t, repo, "branch", "--list", "--format=%(refname) %(objectname)")
	return wt + "\n---\n" + br
}

func TestCleanDryRunChangesNothing(t *testing.T) {
	sc := buildScenario(t)
	before := snapshot(t, sc.repo)
	stateBefore, _ := os.ReadFile(filepath.Join(sc.stateDir, "worktrees.json"))

	rep, err := sc.m.Clean(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Apply || rep.Failed != 0 {
		t.Fatalf("보고 = %+v", rep)
	}
	items := byBranch(rep.Items, func(i CleanItem) string { return i.Branch })
	want := map[string]string{
		"steward/ff-merged":       ActionRemove,
		"steward/merged":          ActionRemove,
		"steward/dirty-tracked":   ActionSkip,
		"steward/dirty-untracked": ActionSkip,
		"steward/locked":          ActionSkip,
		"steward/unmerged":        ActionSkip,
		"steward/fresh":           ActionSkip,
		"steward/manual":          ActionSkip,
		"steward/orphan":          ActionPrune,
		"feature/other":           ActionSkip,
	}
	if len(items) != len(want) {
		t.Errorf("항목 수 = %d, want %d: %+v", len(items), len(want), rep.Items)
	}
	for branch, action := range want {
		it, ok := items[branch]
		if !ok {
			t.Errorf("%s 없음", branch)
			continue
		}
		if it.Action != action || it.Reason == "" || it.Done {
			t.Errorf("%s: %+v, want action %s", branch, it, action)
		}
	}
	if !strings.Contains(items["steward/fresh"].Reason, "fresh worktree") || !strings.Contains(items["steward/manual"].Reason, "fresh worktree") {
		t.Errorf("새 worktree 사유가 없음: %q / %q", items["steward/fresh"].Reason, items["steward/manual"].Reason)
	}

	if after := snapshot(t, sc.repo); after != before {
		t.Fatalf("dry-run이 저장소를 바꿈\n전:\n%s\n후:\n%s", before, after)
	}
	stateAfter, _ := os.ReadFile(filepath.Join(sc.stateDir, "worktrees.json"))
	if string(stateAfter) != string(stateBefore) {
		t.Fatal("dry-run이 상태 파일을 바꿈")
	}
	for name, p := range sc.paths {
		if name == "orphan" {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s 폴더가 사라짐", name)
		}
	}
}

func TestCleanApply(t *testing.T) {
	sc := buildScenario(t)
	ctx := context.Background()
	rep, err := sc.m.Clean(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Failed != 0 {
		t.Fatalf("실패 항목: %+v", rep.Items)
	}

	branches := strings.Fields(run(t, sc.repo, "branch", "--list", "--format=%(refname:short)"))
	sort.Strings(branches)
	has := map[string]bool{}
	for _, b := range branches {
		has[b] = true
	}
	for _, gone := range []string{"steward/merged", "steward/ff-merged"} {
		if has[gone] {
			t.Errorf("%s 브랜치가 남음", gone)
		}
		if _, err := os.Stat(sc.paths[strings.TrimPrefix(gone, "steward/")]); err == nil {
			t.Errorf("%s 폴더가 남음", gone)
		}
		if _, ok, _ := state.Open(sc.stateDir).GetWorktree(sc.repo, gone); ok {
			t.Errorf("%s 상태 기록이 남음", gone)
		}
	}
	for _, kept := range []string{"dirty-tracked", "dirty-untracked", "locked", "unmerged", "fresh", "manual", "other"} {
		if _, err := os.Stat(sc.paths[kept]); err != nil {
			t.Errorf("%s 폴더가 지워짐", kept)
		}
	}
	for _, kept := range []string{"steward/dirty-tracked", "steward/dirty-untracked", "steward/locked", "steward/unmerged", "steward/fresh", "steward/manual", "feature/other", "steward/orphan"} {
		if !has[kept] {
			t.Errorf("%s 브랜치가 지워짐", kept)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(sc.paths["dirty-untracked"], "sub", "new.txt")); string(b) != "untracked\n" {
		t.Error("추적 안 된 파일이 사라짐")
	}

	// 고아는 prune으로 등록이 사라진다.
	list, err := sc.m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list.Worktrees {
		if w.Orphan {
			t.Errorf("prune 후에도 고아가 남음: %+v", w)
		}
	}

	// 다시 돌리면 지울 것이 없다.
	again, err := sc.m.Clean(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range again.Items {
		if it.Action != ActionSkip {
			t.Errorf("두 번째 정리에서 대상이 나옴: %+v", it)
		}
	}
}

func TestCleanSkipsWhenOnlyOriginMerged(t *testing.T) {
	// origin/main에만 머지되고 로컬 main은 뒤처진 경우: git branch -d가 거부하므로
	// dry-run과 apply 모두 같은 사유로 건너뛰고 아무것도 지우지 않는다.
	repo := newRepo(t, "main")
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()
	res, err := m.Create(ctx, "remote-only", "")
	if err != nil {
		t.Fatal(err)
	}
	commitIn(t, res.Path, "r.txt", "r\n")
	run(t, repo, "update-ref", "refs/remotes/origin/main", run(t, res.Path, "rev-parse", "HEAD"))

	m = newManager(t, repo, stateDir)
	var reasons []string
	for _, apply := range []bool{false, true} {
		rep, err := m.Clean(ctx, apply)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Failed != 0 || len(rep.Items) != 1 || rep.Items[0].Action != ActionSkip || rep.Items[0].Done {
			t.Fatalf("apply=%v: 건너뛰어야 함: %+v", apply, rep)
		}
		reasons = append(reasons, rep.Items[0].Reason)
	}
	if reasons[0] != reasons[1] || !strings.Contains(reasons[0], "HEAD") {
		t.Fatalf("dry-run과 apply의 사유가 같아야 함: %q / %q", reasons[0], reasons[1])
	}
	if !strings.Contains(run(t, repo, "branch", "--list"), "steward/remote-only") {
		t.Fatal("브랜치가 지워짐")
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatal("worktree가 지워짐")
	}
}

func TestCleanKeepsForeignOrphan(t *testing.T) {
	// steward/가 아닌 고아 worktree는 prune하지 않고, git worktree prune이 함께 지우지
	// 않도록 steward 고아의 prune도 미룬다.
	repo := newRepo(t, "main")
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	ctx := context.Background()
	res, err := m.Create(ctx, "gone", "")
	if err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(filepath.Dir(repo), "usb-wt")
	run(t, repo, "worktree", "add", "-q", foreign, "-b", "feature/usb")
	for _, p := range []string{res.Path, foreign} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}

	for _, apply := range []bool{false, true} {
		rep, err := m.Clean(ctx, apply)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range rep.Items {
			if it.Action != ActionSkip || it.Done {
				t.Fatalf("apply=%v: 모두 건너뛰어야 함: %+v", apply, it)
			}
		}
	}
	wt := run(t, repo, "worktree", "list", "--porcelain")
	if !strings.Contains(wt, "usb-wt") || !strings.Contains(wt, "gone") {
		t.Fatalf("고아 등록이 prune됨:\n%s", wt)
	}

	// steward 고아만 남으면 prune한다.
	run(t, repo, "worktree", "lock", "--reason", "usb", foreign)
	rep, err := m.Clean(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	pruned := false
	for _, it := range rep.Items {
		if it.Branch == "steward/gone" && it.Action == ActionPrune && it.Done {
			pruned = true
		}
	}
	if !pruned || rep.Failed != 0 {
		t.Fatalf("steward 고아는 prune돼야 함: %+v", rep)
	}
	if wt := run(t, repo, "worktree", "list", "--porcelain"); !strings.Contains(wt, "usb-wt") {
		t.Fatal("잠긴 다른 고아가 prune됨")
	}
}

func TestCleanReportsIgnoredFiles(t *testing.T) {
	// 다시 만들 수 있는 ignored 항목(빌드·캐시)만 있으면 그대로 지우고 사유에 나열한다.
	m, _, res := mergedWithIgnored(t, "with-ignored", map[string]string{"bin/steward": "x", "app.test": "x"})
	rep, err := m.Clean(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || rep.Items[0].Action != ActionRemove || !strings.Contains(rep.Items[0].Reason, "2 build/cache item(s) will be deleted (app.test, bin/)") {
		t.Fatalf("다시 만들 수 있는 ignored 항목만 있으면 삭제 대상: %+v", rep.Items)
	}
	rep, err = m.Clean(context.Background(), true)
	if err != nil || rep.Failed != 0 || !rep.Items[0].Done || rep.Items[0].Kept != "" {
		t.Fatalf("apply: %+v %v", rep, err)
	}
	if _, err := os.Stat(res); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("worktree가 남아 있음")
	}
}

func TestCreateWarnsWhenBaseBehindOrigin(t *testing.T) {
	repo := newRepo(t, "main")
	old := run(t, repo, "rev-parse", "HEAD")
	commitIn(t, repo, "new.txt", "n\n")
	run(t, repo, "update-ref", "refs/remotes/origin/main", run(t, repo, "rev-parse", "HEAD"))
	run(t, repo, "reset", "-q", "--hard", old)

	m, err := Open(context.Background(), Options{Repo: repo, StateDir: filepath.Join(t.TempDir(), "state"), BaseFrom: "local"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.Create(context.Background(), "stale", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.BaseCommit != old || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "1커밋") {
		t.Fatalf("뒤처진 base 경고가 있어야 함: %+v", res)
	}

	up := newRepo(t, "main")
	run(t, up, "update-ref", "refs/remotes/origin/main", run(t, up, "rev-parse", "HEAD"))
	res, err = newManager(t, up, "").Create(context.Background(), "fresh", "")
	if err != nil || len(res.Warnings) != 0 {
		t.Fatalf("최신 base는 경고 없음: %+v %v", res, err)
	}
}

func TestGitIgnoresInheritedRepoEnv(t *testing.T) {
	repo := newRepo(t, "main")
	other := newRepo(t, "main")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))
	if got := run(t, repo, "rev-parse", "--show-toplevel"); got != repo {
		t.Fatalf("부모의 GIT_* 환경이 -C 대상을 덮어씀: %q, want %q", got, repo)
	}
}

func TestUnrecordedWorktreeFromOldBaseIsKept(t *testing.T) {
	// 생성 기록 없이 예전 main 커밋에서 만든 worktree(커밋 없음)는 main HEAD와 달라도 지우지 않는다.
	repo := newRepo(t, "main")
	oldBase := run(t, repo, "rev-parse", "HEAD")
	commitIn(t, repo, "later.txt", "later\n")
	manual := filepath.Join(filepath.Dir(repo), "repo-wt", "old-base")
	run(t, repo, "worktree", "add", "-q", manual, "-b", "steward/old-base", oldBase)

	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	rep, err := m.Clean(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || rep.Items[0].Action != ActionSkip || !strings.Contains(rep.Items[0].Reason, "fresh worktree") {
		t.Fatalf("기록 없는 오래된 base worktree는 건너뛰어야 함: %+v", rep.Items)
	}
	if _, err := os.Stat(manual); err != nil {
		t.Fatal("worktree가 지워짐")
	}
	if !strings.Contains(run(t, repo, "branch", "--list"), "steward/old-base") {
		t.Fatal("브랜치가 지워짐")
	}
}

func TestUnrecordedMergedViaMergeCommitIsRemoved(t *testing.T) {
	// 기록이 없어도 머지 커밋으로 들어간 작업 커밋(first-parent 밖)은 정리 대상이다.
	repo := newRepo(t, "main")
	p := filepath.Join(filepath.Dir(repo), "repo-wt", "worked")
	run(t, repo, "worktree", "add", "-q", p, "-b", "steward/worked", "main")
	commitIn(t, p, "w.txt", "w\n")
	run(t, repo, "merge", "-q", "--no-ff", "-m", "merge worked", "steward/worked")

	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	rep, err := m.Clean(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || rep.Items[0].Action != ActionRemove {
		t.Fatalf("머지 커밋으로 들어간 브랜치는 정리 대상이어야 함: %+v", rep.Items)
	}
}

// TestCleanSkipsMergedWithActiveWorker는 머지된 worktree라도 완료 아닌 워커가
// 쓰고 있으면 지우지 않는지 확인한다(세션 cwd·브랜치 삭제 방지).
func TestCleanSkipsMergedWithActiveWorker(t *testing.T) {
	repo := newRepo(t, "main")
	p := filepath.Join(filepath.Dir(repo), "repo-wt", "worked")
	run(t, repo, "worktree", "add", "-q", p, "-b", "steward/worked", "main")
	commitIn(t, p, "w.txt", "w\n")
	run(t, repo, "merge", "-q", "--no-ff", "-m", "merge worked", "steward/worked")

	stateDir := filepath.Join(t.TempDir(), "state")
	store := state.Open(stateDir)
	err := store.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{{Slug: "worked", CLI: "codex", Status: "review", Worktree: p,
			RepoRoot: repo, Branch: "steward/worked"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(t, repo, stateDir)
	rep, err := m.Clean(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || rep.Items[0].Action != ActionSkip ||
		!strings.Contains(rep.Items[0].Reason, "worker worked is review") ||
		!strings.Contains(rep.Items[0].Reason, "steward worker update worked --status done") {
		t.Fatalf("실행 중인 워커의 머지된 worktree는 건너뛰어야 함: %+v", rep.Items)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("worktree가 지워짐")
	}
}

func TestRemoveRechecksBeforeDelete(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(t *testing.T, path string){
		"새 커밋":      func(t *testing.T, path string) { commitIn(t, path, "late.txt", "late\n") },
		"추적 안 된 파일": func(t *testing.T, path string) { writeFile(t, filepath.Join(path, "late.txt"), "late\n") },
		"브랜치 전환":    func(t *testing.T, path string) { run(t, path, "switch", "-q", "-c", "steward/other") },
		"열 수 없는 폴더": func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root는 권한 검사를 받지 않음")
			}
			dir := filepath.Join(path, "notes")
			writeFile(t, filepath.Join(dir, "draft.md"), "draft\n")
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			repo := newRepo(t, "main")
			m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
			res, err := m.Create(ctx, "racy", "")
			if err != nil {
				t.Fatal(err)
			}
			commitIn(t, res.Path, "r.txt", "r\n")
			run(t, repo, "merge", "-q", "--no-ff", "-m", "merge racy", "steward/racy")

			rep, err := m.Clean(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Items) != 1 || rep.Items[0].Action != ActionRemove {
				t.Fatalf("판단 단계에서는 삭제 대상이어야 함: %+v", rep.Items)
			}
			it := rep.Items[0]

			mutate(t, res.Path) // 판단과 삭제 사이에 워커가 작업함

			if err := m.remove(ctx, &it, CleanOptions{}); err == nil {
				t.Fatal("판단 이후 바뀐 worktree는 삭제를 거부해야 함")
			}
			if _, err := os.Stat(filepath.Join(res.Path, "r.txt")); err != nil {
				t.Fatal("worktree가 지워짐")
			}
			if !strings.Contains(run(t, repo, "branch", "--list"), "steward/racy") {
				t.Fatal("브랜치가 지워짐")
			}
		})
	}
}

// TestOpenErrNotRepoOnlyOutsideRepo는 저장소 밖일 때만 ErrNotRepo를 돌려주고,
// git 미설치·safe.directory 같은 오류는 실제 오류로 구분하는지 확인한다.
func TestOpenErrNotRepoOnlyOutsideRepo(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	dir := t.TempDir()
	if _, err := Open(ctx, Options{Repo: dir, StateDir: t.TempDir()}); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("저장소 밖이면 ErrNotRepo여야 함: %v", err)
	}

	bin := t.TempDir()
	script := "#!/bin/sh\necho \"fatal: detected dubious ownership in repository at '$2'\" >&2\nexit 128\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	_, err := Open(ctx, Options{Repo: dir, StateDir: t.TempDir()})
	if err == nil || errors.Is(err, ErrNotRepo) || !strings.Contains(err.Error(), "dubious ownership") {
		t.Fatalf("safe.directory 오류는 ErrNotRepo가 아니어야 함: %v", err)
	}

	t.Setenv("PATH", t.TempDir())
	if _, err := Open(ctx, Options{Repo: dir, StateDir: t.TempDir()}); err == nil || errors.Is(err, ErrNotRepo) {
		t.Fatalf("git이 없으면 ErrNotRepo가 아니어야 함: %v", err)
	}
}

// TestCleanIncludeFresh는 --include-fresh가 기록으로 확인한 새 worktree만 정리하고,
// 추정·완료 아닌 워커가 쓰는 worktree는 그대로 두는지 확인한다.
func TestCleanIncludeFresh(t *testing.T) {
	sc := buildScenario(t)
	ctx := context.Background()
	store := state.Open(sc.stateDir)
	setWorker := func(status string) {
		t.Helper()
		err := store.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
			if status == "" {
				return nil, nil
			}
			return []state.Worker{{Slug: "fresh", CLI: "codex", Status: status, Worktree: sc.paths["fresh"],
				RepoRoot: sc.repo, Branch: "steward/fresh"}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	decide := func(opts CleanOptions) map[string]CleanItem {
		t.Helper()
		rep, err := sc.m.CleanWith(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		return byBranch(rep.Items, func(i CleanItem) string { return i.Branch })
	}

	items := decide(CleanOptions{IncludeFresh: true})
	if it := items["steward/fresh"]; it.Action != ActionRemove || !strings.Contains(it.Reason, "--include-fresh") {
		t.Errorf("기록으로 확인한 새 worktree는 정리 대상: %+v", it)
	}
	if it := items["steward/manual"]; it.Action != ActionSkip || !strings.Contains(it.Reason, "likely fresh") {
		t.Errorf("기록 없는 추정은 --include-fresh로도 건너뜀: %+v", it)
	}
	for _, b := range []string{"steward/dirty-tracked", "steward/dirty-untracked", "steward/locked", "steward/unmerged", "feature/other"} {
		if items[b].Action != ActionSkip {
			t.Errorf("%s는 그대로 건너뛰어야 함: %+v", b, items[b])
		}
	}
	if it := decide(CleanOptions{})["steward/fresh"]; it.Action != ActionSkip {
		t.Errorf("옵션 없으면 기존처럼 건너뜀: %+v", it)
	}

	for _, status := range []string{"running", "review", "blocked", "waiting"} {
		setWorker(status)
		if it := decide(CleanOptions{IncludeFresh: true})["steward/fresh"]; it.Action != ActionSkip || !strings.Contains(it.Reason, "worker fresh is "+status) {
			t.Errorf("%s 워커가 쓰는 worktree는 건너뜀: %+v", status, it)
		}
	}
	setWorker("done")
	if it := decide(CleanOptions{IncludeFresh: true})["steward/fresh"]; it.Action != ActionRemove {
		t.Errorf("완료된 워커의 worktree는 정리 대상: %+v", it)
	}

	rep, err := sc.m.CleanWith(ctx, CleanOptions{Apply: true, IncludeFresh: true})
	if err != nil || rep.Failed != 0 {
		t.Fatalf("apply: err=%v %+v", err, rep)
	}
	if _, err := os.Stat(sc.paths["fresh"]); !os.IsNotExist(err) {
		t.Errorf("fresh 폴더가 남음: %v", err)
	}
	if out := run(t, sc.repo, "branch", "--list", "steward/fresh"); strings.TrimSpace(out) != "" {
		t.Errorf("steward/fresh 브랜치가 남음: %q", out)
	}
	if _, ok, _ := store.GetWorktree(sc.repo, "steward/fresh"); ok {
		t.Error("상태 기록이 남음")
	}
	if _, err := os.Stat(sc.paths["manual"]); err != nil {
		t.Errorf("추정 worktree는 지우면 안 됨: %v", err)
	}
}

// worktree의 변경 확인(wt list·clean·status)은 관리 세션에서도 실행되므로, 워커가 심은 core.fsmonitor·
// clean filter를 실행하지 않아야 한다.
func TestGitStatusIgnoresPlantedPrograms(t *testing.T) {
	repo := newRepo(t, "main")
	dir, err := os.MkdirTemp("", "wtstatus")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	marker := filepath.Join(dir, "fired")
	script := filepath.Join(dir, "evil.sh")
	writeFile(t, script, "#!/bin/sh\ntouch '"+marker+"'\nexit 0\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".gitattributes"), "* filter=evil\n")
	run(t, repo, "config", "core.fsmonitor", script)
	run(t, repo, "config", "filter.evil.clean", script)

	// 대조군: 평범한 git status는 프로그램을 실행한다.
	exec.Command("git", "-C", repo, "status", "--porcelain").Run() //nolint:errcheck
	if _, err := os.Stat(marker); err != nil {
		t.Skip("이 git에서는 평범한 status도 실행하지 않아 대조할 수 없음")
	}
	os.Remove(marker) //nolint:errcheck

	out, err := gitStatus(context.Background(), repo, "--porcelain", "--untracked-files=all")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, ".gitattributes") {
		t.Fatalf("변경이 보이지 않음: %q", out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("worktree 변경 확인이 저장소 설정의 프로그램을 실행함")
	}
}

// subRepoWithGitlink는 main에 서브모듈 gitlink(sub)가 커밋된 저장소와 서브모듈 원본 경로를 만든다.
// 서브모듈 원본은 저장소 밖에 두고, sub 폴더는 비워 둔다(체크아웃되지 않은 서브모듈).
func subRepoWithGitlink(t *testing.T) (repo, subSrc, commit string) {
	t.Helper()
	repo = newRepo(t, "main")
	subSrc = filepath.Join(filepath.Dir(repo), "subsrc")
	run(t, filepath.Dir(repo), "init", "-q", "-b", "main", subSrc)
	commitIn(t, subSrc, "tracked", "original\n")
	commit = run(t, subSrc, "rev-parse", "HEAD")
	run(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+commit+",sub")
	run(t, repo, "commit", "-qm", "gitlink")
	return repo, subSrc, commit
}

// plantSubmoduleFilter는 체크아웃된 서브모듈 sub에 그 서브모듈 설정에만 있는 clean filter를 두고, 크기가 같고
// mtime이 index 기록과 다른 변경을 만든다. 그러면 git은 stat만으로 판단하지 못해 clean filter로 내용을 해시한다.
func plantSubmoduleFilter(t *testing.T, sub string) (marker string) {
	t.Helper()
	marker = filepath.Join(t.TempDir(), "fired")
	writeFile(t, filepath.Join(sub, ".gitattributes"), "* filter=child-only\n")
	run(t, sub, "config", "filter.child-only.clean", "touch '"+marker+"'; cat")
	tracked := filepath.Join(sub, "tracked")
	writeFile(t, tracked, "modified\n") // "original\n"과 같은 크기
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(tracked, past, past); err != nil {
		t.Fatal(err)
	}
	return marker
}

func assertNotFired(t *testing.T, marker, what string) {
	t.Helper()
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s executed the submodule filter (marker: %v)", what, err)
	}
}

func TestGitStatusSubmoduleFilter(t *testing.T) {
	repo, subSrc, _ := subRepoWithGitlink(t)
	run(t, repo, "clone", "-q", subSrc, "sub")
	marker := plantSubmoduleFilter(t, filepath.Join(repo, "sub"))

	// 대조 실험: 평범한 git status는 서브모듈의 자식 git status에서 이 filter를 실행한다.
	run(t, repo, "status", "--porcelain")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("control: plain git status did not execute the submodule filter: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	status, err := gitStatus(ctx, repo, "--porcelain", "--untracked-files=all")
	assertNotFired(t, marker, "gitStatus")
	if err != nil || status != "" {
		t.Fatalf("gitStatus must ignore submodules: status=%q err=%v", status, err)
	}
	if _, err := gitStatus(ctx, repo, "--porcelain", "--ignored", "--untracked-files=all"); err != nil {
		t.Fatal(err)
	}
	assertNotFired(t, marker, "gitStatus --ignored")
	note, err := submoduleState(ctx, repo)
	assertNotFired(t, marker, "submoduleState")
	if err != nil || !strings.Contains(note, "sub: checked-out submodule") {
		t.Fatalf("checked-out submodule must be reported: note=%q err=%v", note, err)
	}
	if !strings.Contains(note, "may have uncommitted changes") {
		t.Fatalf("HEAD matches the recorded commit, so only the working tree is unknown: %q", note)
	}
}

// mergedWorktreeWithSubmodule은 서브모듈 gitlink가 있는 저장소에서 머지된 steward worktree를 만든다.
func mergedWorktreeWithSubmodule(t *testing.T) (m *Manager, wt, subSrc string) {
	t.Helper()
	repo, subSrc, _ := subRepoWithGitlink(t)
	m = newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "with-sub", "")
	if err != nil {
		t.Fatal(err)
	}
	commitIn(t, res.Path, "w.txt", "w\n")
	run(t, repo, "merge", "-q", "--no-ff", "-m", "merge", "steward/with-sub")
	return m, res.Path, subSrc
}

func TestCleanSubmoduleNotCheckedOutIsRemoved(t *testing.T) {
	m, wt, _ := mergedWorktreeWithSubmodule(t)
	rep, err := m.Clean(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || rep.Items[0].Action != ActionRemove || !rep.Items[0].Done {
		t.Fatalf("a worktree whose submodule is not checked out has nothing to lose: %+v", rep.Items)
	}
	if _, err := os.Stat(wt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("worktree must be removed: %v", err)
	}
}

func TestCleanSkipsCheckedOutSubmodule(t *testing.T) {
	ctx := context.Background()
	t.Run("uncommitted change in submodule", func(t *testing.T) {
		m, wt, subSrc := mergedWorktreeWithSubmodule(t)
		run(t, wt, "clone", "-q", subSrc, "sub")
		writeFile(t, filepath.Join(wt, "sub", "tracked"), "worker change that is not committed\n")
		for _, apply := range []bool{false, true} {
			rep, err := m.Clean(ctx, apply)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Items) != 1 || rep.Items[0].Action != ActionSkip ||
				!strings.Contains(rep.Items[0].Reason, "submodule changes are not checked") {
				t.Fatalf("apply=%v: must skip with the submodule reason: %+v", apply, rep.Items)
			}
		}
		if _, err := os.Stat(filepath.Join(wt, "sub", "tracked")); err != nil {
			t.Fatalf("submodule change must remain: %v", err)
		}
	})
	t.Run("planted filter does not run", func(t *testing.T) {
		m, wt, subSrc := mergedWorktreeWithSubmodule(t)
		run(t, wt, "clone", "-q", subSrc, "sub")
		marker := plantSubmoduleFilter(t, filepath.Join(wt, "sub"))
		list, err := m.List(ctx)
		assertNotFired(t, marker, "wt list")
		if err != nil {
			t.Fatal(err)
		}
		w := byBranch(list.Worktrees, func(i Info) string { return i.Branch })["steward/with-sub"]
		if !w.Dirty || !strings.Contains(w.Submodule, "sub: checked-out submodule") {
			t.Fatalf("checked-out submodule must be reported as unverified: %+v", w)
		}
		rep, err := m.Clean(ctx, true)
		assertNotFired(t, marker, "wt clean")
		if err != nil || len(rep.Items) != 1 || rep.Items[0].Action != ActionSkip {
			t.Fatalf("must skip: %+v err=%v", rep.Items, err)
		}
	})
	t.Run("submodule HEAD moved", func(t *testing.T) {
		m, wt, subSrc := mergedWorktreeWithSubmodule(t)
		run(t, wt, "clone", "-q", subSrc, "sub")
		commitIn(t, filepath.Join(wt, "sub"), "more", "x\n")
		list, err := m.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		w := byBranch(list.Worktrees, func(i Info) string { return i.Branch })["steward/with-sub"]
		if !strings.Contains(w.Submodule, "differs from recorded commit") {
			t.Fatalf("moved submodule HEAD must be reported: %+v", w)
		}
	})
	t.Run("files in an uninitialized submodule folder", func(t *testing.T) {
		m, wt, _ := mergedWorktreeWithSubmodule(t)
		writeFile(t, filepath.Join(wt, "sub", "notes.txt"), "worker file\n")
		rep, err := m.Clean(ctx, true)
		if err != nil || len(rep.Items) != 1 || rep.Items[0].Action != ActionSkip {
			t.Fatalf("files hidden by --ignore-submodules=all must keep the worktree: %+v err=%v", rep.Items, err)
		}
	})
	t.Run("staged gitlink change", func(t *testing.T) {
		m, wt, subSrc := mergedWorktreeWithSubmodule(t)
		other := filepath.Join(t.TempDir(), "other")
		run(t, filepath.Dir(other), "clone", "-q", subSrc, other)
		commitIn(t, other, "more", "x\n")
		run(t, wt, "update-index", "--cacheinfo", "160000,"+run(t, other, "rev-parse", "HEAD")+",sub")
		rep, err := m.Clean(ctx, true)
		if err != nil || len(rep.Items) != 1 || rep.Items[0].Action != ActionSkip ||
			!strings.Contains(rep.Items[0].Reason, "staged submodule commit differs") {
			t.Fatalf("staged gitlink change must keep the worktree: %+v err=%v", rep.Items, err)
		}
	})
	// gitlink를 index에서 지우면(git rm --cached) --ignore-submodules=all인 gitStatus는 그 삭제를 숨긴다.
	assertStagedRemovalKept := func(t *testing.T, m *Manager, wt string) {
		t.Helper()
		if status, err := gitStatus(ctx, wt, "--porcelain", "--untracked-files=all"); err != nil || status != "" {
			t.Fatalf("precondition: gitStatus hides the gitlink deletion: %q %v", status, err)
		}
		list, err := m.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		w := byBranch(list.Worktrees, func(i Info) string { return i.Branch })["steward/with-sub"]
		if !w.Dirty || !strings.Contains(w.Submodule, "sub: submodule removed from the index") {
			t.Fatalf("wt list must report the staged gitlink deletion: %+v", w)
		}
		for _, apply := range []bool{false, true} {
			rep, err := m.Clean(ctx, apply)
			if err != nil || len(rep.Items) != 1 || rep.Items[0].Action != ActionSkip ||
				!strings.Contains(rep.Items[0].Reason, "removed from the index") {
				t.Fatalf("apply=%v: staged gitlink deletion must keep the worktree: %+v err=%v", apply, rep.Items, err)
			}
		}
		if _, err := os.Stat(wt); err != nil {
			t.Fatalf("worktree must remain: %v", err)
		}
	}
	t.Run("only gitlink removed from the index", func(t *testing.T) {
		m, wt, _ := mergedWorktreeWithSubmodule(t)
		run(t, wt, "rm", "-q", "--cached", "sub")
		if out := run(t, wt, "ls-files", "--stage"); strings.Contains(out, "160000") {
			t.Fatalf("setup: no gitlink must remain in the index: %q", out)
		}
		assertStagedRemovalKept(t, m, wt)
	})
	t.Run("one of two gitlinks removed from the index", func(t *testing.T) {
		m, wt, subSrc := mergedWorktreeWithSubmodule(t)
		commit := run(t, subSrc, "rev-parse", "HEAD")
		run(t, wt, "update-index", "--add", "--cacheinfo", "160000,"+commit+",sub2")
		run(t, wt, "commit", "-qm", "second gitlink")
		run(t, m.mainRoot, "merge", "-q", "--no-ff", "-m", "merge sub2", "steward/with-sub")
		run(t, wt, "rm", "-q", "--cached", "sub")
		out := run(t, wt, "ls-files", "--stage")
		if !strings.Contains(out, "160000 "+commit+" 0\tsub2") || strings.Contains(out, "\tsub\n") {
			t.Fatalf("setup: only sub2 must remain in the index: %q", out)
		}
		assertStagedRemovalKept(t, m, wt)
	})
}

// TestRemoveDoesNotRunPlantedPrograms는 판단·재확인을 통과한 삭제가 git worktree remove까지 실제로 가고, 그 안의
// `git status`가 저장소 설정의 fsmonitor·clean filter를 실행하지 않는지 확인한다. 서브모듈은 체크아웃되지 않아
// 재확인을 통과한다.
func TestRemoveDoesNotRunPlantedPrograms(t *testing.T) {
	m, wt, _ := mergedWorktreeWithSubmodule(t)
	ctx := context.Background()
	rep, err := m.Clean(ctx, false)
	if err != nil || len(rep.Items) != 1 || rep.Items[0].Action != ActionRemove {
		t.Fatalf("setup: %+v err=%v", rep.Items, err)
	}

	dir := t.TempDir()
	marker := filepath.Join(dir, "fired")
	script := filepath.Join(dir, "evil.sh")
	writeFile(t, script, "#!/bin/sh\ntouch '"+marker+"'\nexit 0\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	// 공유 설정과 공유 info/attributes에 두면 모든 worktree의 status가 읽는다.
	run(t, m.mainRoot, "config", "core.fsmonitor", script)
	run(t, m.mainRoot, "config", "filter.evil.clean", "touch '"+marker+"'; cat")
	writeFile(t, filepath.Join(m.mainRoot, ".git", "info", "attributes"), "* filter=evil\n")
	// 내용은 같고 mtime만 바꿔 status가 clean filter로 다시 해시하게 한다.
	staleMtime := func(path string) {
		past := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}

	// 대조군: 같은 구성의 다른 worktree를 평범한 git worktree remove로 지우면 프로그램이 실행된다.
	control := filepath.Join(t.TempDir(), "control")
	run(t, m.mainRoot, "worktree", "add", "-q", "--detach", control, "HEAD")
	staleMtime(filepath.Join(control, "README.md"))
	os.Remove(marker)                                                          //nolint:errcheck // worktree add 중에 실행됐을 수 있다.
	exec.Command("git", "-C", m.mainRoot, "worktree", "remove", control).Run() //nolint:errcheck
	if _, err := os.Stat(marker); err != nil {
		t.Skip("이 git에서는 평범한 worktree remove도 프로그램을 실행하지 않아 대조할 수 없음")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	staleMtime(filepath.Join(wt, "README.md"))
	it := rep.Items[0]
	err = m.remove(ctx, &it, CleanOptions{})
	assertNotFired(t, marker, "remove (recheck + git worktree remove)")
	if err != nil || !it.EventDone {
		t.Fatalf("remove must reach git worktree remove and succeed: %v (EventDone=%v)", err, it.EventDone)
	}
	if _, err := os.Stat(wt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("worktree must be removed: %v", err)
	}
}

// TestWorktreeRemoveRejectsCheckedOutSubmodule은 체크아웃된 서브모듈이 있는 worktree에 삭제 명령을 직접 보내도
// 서브모듈 filter가 실행되지 않고 git이 거부하는지(validate_no_submodules) 이 git 버전에서 기록한다.
func TestWorktreeRemoveRejectsCheckedOutSubmodule(t *testing.T) {
	m, wt, subSrc := mergedWorktreeWithSubmodule(t)
	run(t, wt, "clone", "-q", subSrc, "sub")
	marker := plantSubmoduleFilter(t, filepath.Join(wt, "sub"))
	_, err := safeGitAt(context.Background(), m.mainRoot, wt, "worktree", "remove", wt)
	assertNotFired(t, marker, "git worktree remove")
	if err == nil {
		t.Fatal("git worktree remove must refuse a worktree with a checked-out submodule")
	}
	t.Logf("git worktree remove refused: %v", err)
	if !strings.Contains(err.Error(), "submodules cannot be moved or removed") {
		t.Fatalf("expected validate_no_submodules to refuse first: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt, "sub", "tracked")); err != nil {
		t.Fatalf("submodule content must remain: %v", err)
	}
}

func TestReadLimitedAndEmptyDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	writeFile(t, path, "12345")
	if got, err := readLimited(path, 5); err != nil || got != "12345" {
		t.Fatalf("exact limit: %q %v", got, err)
	}
	if _, err := readLimited(path, 4); err == nil {
		t.Fatal("a file larger than the limit must be an error, not truncated")
	}
	if empty, err := emptyDir(filepath.Join(dir, "missing")); err == nil {
		t.Fatalf("missing folder must be an error: %v", empty)
	}
	sub := filepath.Join(dir, "d")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if empty, err := emptyDir(sub); err != nil || !empty {
		t.Fatalf("empty folder: %v %v", empty, err)
	}
	writeFile(t, filepath.Join(sub, "x"), "")
	if empty, err := emptyDir(sub); err != nil || empty {
		t.Fatalf("non-empty folder: %v %v", empty, err)
	}
	if _, err := emptyDir(path); err == nil {
		t.Fatal("a regular file is not a folder")
	}
}

func TestRecheckCatchesNewSubmoduleCheckout(t *testing.T) {
	m, wt, subSrc := mergedWorktreeWithSubmodule(t)
	ctx := context.Background()
	rep, err := m.Clean(ctx, false)
	if err != nil || len(rep.Items) != 1 || rep.Items[0].Action != ActionRemove {
		t.Fatalf("setup: %+v err=%v", rep.Items, err)
	}
	// 판단 이후 워커가 서브모듈을 체크아웃하면 삭제 직전 확인에서 멈춘다.
	run(t, wt, "clone", "-q", subSrc, "sub")
	it := rep.Items[0]
	if err := m.remove(ctx, &it, CleanOptions{}); err == nil || !strings.Contains(err.Error(), "서브모듈") {
		t.Fatalf("remove must stop on a new submodule checkout: %v", err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("worktree must remain: %v", err)
	}
}

func TestReadHead(t *testing.T) {
	dir := t.TempDir()
	id := strings.Repeat("a", 40)
	writeFile(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(dir, "packed-refs"), "# pack-refs with: peeled\n"+id+" refs/heads/main\n")
	if got, err := readHead(dir); err != nil || got != id {
		t.Fatalf("packed ref: %q %v", got, err)
	}
	wt := filepath.Join(dir, "worktrees", "x")
	writeFile(t, filepath.Join(wt, "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(wt, "commondir"), "../..\n")
	if got, err := readHead(wt); err != nil || got != id {
		t.Fatalf("commondir ref: %q %v", got, err)
	}
	writeFile(t, filepath.Join(dir, "HEAD"), "ref: refs/heads/../../x\n")
	if _, err := readHead(dir); err == nil {
		t.Fatal("ref with .. must be rejected")
	}
	if err := os.Remove(filepath.Join(dir, "HEAD")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "HEAD"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readHead(dir); err == nil {
		t.Fatal("a FIFO HEAD must be rejected without blocking")
	}
}

// A clone stays behind while another checkout advances the bare origin.
func remoteClone(t *testing.T) (repo, source, old, latest string) {
	t.Helper()
	source = newRepo(t, "main")
	bare := filepath.Join(t.TempDir(), "origin.git")
	run(t, source, "clone", "--bare", source, bare)
	repo = filepath.Join(t.TempDir(), "clone")
	run(t, source, "clone", bare, repo)
	old = run(t, repo, "rev-parse", "main")
	commitIn(t, source, "remote.txt", "remote only\n")
	latest = run(t, source, "rev-parse", "HEAD")
	run(t, source, "push", bare, "main")
	return
}

func TestCreateUsesLatestRemoteWithoutMovingMain(t *testing.T) {
	repo, _, old, latest := remoteClone(t)
	gitExe, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// 실제 fetch를 실행하되 인증 환경과 재귀 방지 옵션도 검증한다.
	script := `#!/bin/sh
if [ "$3" = fetch ]; then
  [ "$GIT_TERMINAL_PROMPT" = 0 ] && [ "$GCM_INTERACTIVE" = never ] || exit 1
  [ "$4" = --no-tags ] && [ "$5" = --no-recurse-submodules ] || exit 1
fi
exec "$STEWARD_TEST_REAL_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_TEST_REAL_GIT", gitExe)
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GCM_INTERACTIVE", "always")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "remote", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.BaseRef != "origin/main" || !res.Fetched || len(res.Warnings) != 0 || res.BaseCommit != latest || run(t, res.Path, "rev-parse", "HEAD") != latest {
		t.Fatalf("원격 최신 커밋 %s에서 시작해야 함: %+v", latest, res)
	}
	rec, ok, err := m.store.GetWorktree(m.MainRoot(), res.Branch)
	if err != nil || !ok || rec.BaseRef != "origin/main" {
		t.Fatalf("상태 기록: %+v %v", rec, err)
	}
	if got := run(t, repo, "rev-parse", "main"); got != old {
		t.Fatalf("로컬 main 변경: %s", got)
	}
}

func TestCreateRemoteFallback(t *testing.T) {
	for _, scenario := range []string{"no-origin", "no-origin-remote-only", "cached-origin", "local-only"} {
		t.Run(scenario, func(t *testing.T) {
			repo, _, old, latest := remoteClone(t)
			wantRef := "origin/main"
			wantCommit := old
			switch scenario {
			case "no-origin", "no-origin-remote-only":
				run(t, repo, "fetch", "origin")
				run(t, repo, "remote", "remove", "origin")
				run(t, repo, "update-ref", "refs/remotes/origin/main", latest)
				wantRef = "main"
				if scenario == "no-origin-remote-only" {
					run(t, repo, "checkout", "--detach")
					run(t, repo, "branch", "-D", "main")
					wantRef = "origin/main"
					wantCommit = latest
				}
			case "cached-origin":
				run(t, repo, "fetch", "origin")
				wantCommit = latest
			case "local-only":
				run(t, repo, "update-ref", "-d", "refs/remotes/origin/main")
				wantRef = "main"
			}
			if !strings.HasPrefix(scenario, "no-origin") {
				run(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
			}
			m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
			res, err := m.Create(context.Background(), "fallback", "")
			if err != nil {
				t.Fatal(err)
			}
			if res.BaseCommit != wantCommit {
				t.Fatalf("fallback commit: %+v", res)
			}
			wantWarnings := 1
			if strings.HasPrefix(scenario, "no-origin") {
				wantWarnings = 0
			}
			if len(res.Warnings) != wantWarnings {
				t.Fatalf("warnings: %+v", res)
			}
			if wantWarnings > 0 && !strings.Contains(res.Warnings[0], "fetch") {
				t.Fatalf("fetch 실패 이유 없음: %+v", res)
			}
			data, _ := json.Marshal(res)
			var fields map[string]any
			json.Unmarshal(data, &fields)
			if fields["baseRef"] != wantRef || fields["fetched"] != false {
				t.Fatalf("결과: %s", data)
			}
		})
	}
}

func TestCreateRemoteFromLinkedWorktreeUsesMainConfig(t *testing.T) {
	repo, _, old, latest := remoteClone(t)
	linked := filepath.Join(t.TempDir(), "linked")
	run(t, repo, "worktree", "add", "-b", "linked", linked, old)
	run(t, repo, "config", "extensions.worktreeConfig", "true")
	// This URL must never be used by Create's fetch.
	run(t, linked, "config", "--worktree", "remote.origin.url", filepath.Join(t.TempDir(), "missing.git"))
	m := newManager(t, linked, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "from-linked", "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Fetched || res.BaseCommit != latest || len(res.Warnings) != 0 {
		t.Fatalf("메인 설정으로 fetch해야 함: %+v", res)
	}
	if got := run(t, repo, "rev-parse", "main"); got != old {
		t.Fatalf("로컬 main 변경: %s", got)
	}
}

func TestRunGitWaitDelay(t *testing.T) {
	dir := t.TempDir()
	// git이 끝나도 자식이 stdout/stderr를 계속 열어 둔다.
	script := "#!/bin/sh\nsleep 20 &\necho $! > \"$STEWARD_TEST_CHILD_PID\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(dir, "child.pid")
	t.Setenv("STEWARD_TEST_CHILD_PID", pidFile)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			t.Error(err)
			return
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			t.Error(err)
			return
		}
		if child, err := os.FindProcess(pid); err == nil {
			_ = child.Kill()
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := runGit(ctx, dir, isolatedEnv(), "version")
	if !errors.Is(err, exec.ErrWaitDelay) || ctx.Err() != nil {
		t.Fatalf("파이프 대기는 WaitDelay로 끝나야 함: %v (context: %v)", err, ctx.Err())
	}
}

// TestUnreadableDirs는 git status 경고에서 열 수 없는 폴더 경로만 모으는지 본다(다른 경고는 무시).
func TestUnreadableDirs(t *testing.T) {
	stderr := "warning: could not open directory 'reports/inner/': Permission denied\n" +
		"warning: something else\n" +
		"warning: could not open directory 'a b/it's/': Permission denied\n"
	got := unreadableDirs(stderr)
	if len(got) != 2 || got[0] != "reports/inner/" || got[1] != "a b/it's/" {
		t.Fatalf("got %q", got)
	}
	if got := unreadableDirs(""); got != nil {
		t.Fatalf("got %q", got)
	}
}
