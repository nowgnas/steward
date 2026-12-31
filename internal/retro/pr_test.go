package retro

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
)

// fakeRunner는 git·gh 호출을 기록하고 정해 둔 응답을 돌려준다. worktree add는 실제 폴더를 만들고,
// status는 폴더의 실제 상태(파일 존재·add·commit 단계)를 흉내 낸다.
type fakeRunner struct {
	calls     [][]string
	origin    string
	pushURL   string // remote get-url --push 출력(빈 값이면 origin)
	fetchURL  string // ls-remote --get-url 출력(빈 값이면 origin)
	branchOut string // ls-remote --heads 출력
	prList    string // gh pr list 출력
	prHead    string // gh pr list --head 출력(빈 값이면 [])
	merged    bool   // 기본 브랜치에 문서가 있음(cat-file -e 성공)
	parent    string // rev-list --parents의 부모(빈 값이면 base1, "none"이면 부모 없음, 공백으로 여러 개)
	mergeBase string // merge-base 출력(빈 값이면 부모와 같음 = 부모가 기본 브랜치의 조상)
	lsTree    string // ls-tree 출력(빈 값이면 일반 파일 100644)
	revCount  string // rev-list --count 결과(빈 값이면 1)
	diffTree  string // diff-tree 출력(빈 값이면 개선안 문서 1건)
	remoteDoc string // cat-file blob 출력(빈 값이면 prRequest의 문서와 같음)
	// repoConfig는 config --list --show-scope --name-only -z 출력이다(빈 값이면 설정 없음).
	repoConfig string
	// beforeWrite는 worktree를 만든 뒤 호출해 worktree 안에 미리 파일·링크를 둘 때 쓴다.
	beforeWrite func(wt string)
	extra       string // status에 더할 예상 밖 줄
	fail        map[string]error
	staged      bool
	committed   bool
	wt          string
}

func (f *fakeRunner) Run(_ context.Context, dir, name string, args ...string) (string, error) {
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	key := strings.Join(call, " ")
	for prefix, err := range f.fail {
		if strings.HasPrefix(key, prefix) {
			return "", err
		}
	}
	switch {
	case name == "gh" && args[0] == "pr" && args[1] == "list":
		if slices.Contains(args, "--head") {
			if f.prHead == "" {
				return "[]", nil
			}
			return f.prHead, nil
		}
		return f.prList, nil
	case name == "gh" && args[0] == "pr" && args[1] == "create":
		return "https://github.com/me/proj/pull/7\n", nil
	case name != "git":
		return "", errors.New("unexpected")
	}
	switch args[0] {
	case "config":
		if args[1] == "--list" {
			return f.repoConfig, nil
		}
		return f.origin + "\n", nil
	case "remote":
		return or(f.pushURL, f.origin) + "\n", nil
	case "rev-parse":
		return dir + "\n", nil
	case "rev-list":
		if args[1] == "--parents" {
			if f.parent == "none" {
				return "head1\n", nil
			}
			return "head1 " + or(f.parent, "base1") + "\n", nil
		}
		return or(f.revCount, "1") + "\n", nil
	case "merge-base":
		return or(f.mergeBase, args[1]) + "\n", nil
	case "ls-tree":
		return or(f.lsTree, "100644 blob abc123\tdocs/retro/2026-12-30.md\n"), nil
	case "diff-tree":
		return or(f.diffTree, "docs/retro/2026-12-30.md\n"), nil
	case "cat-file":
		if args[1] == "blob" {
			return or(f.remoteDoc, "# doc\n"), nil
		}
		if f.merged {
			return "", nil
		}
		return "", errors.New("git cat-file 실패(종료 코드 1)")
	case "ls-remote":
		switch args[1] {
		case "--symref":
			return "ref: refs/heads/main\tHEAD\nabc123\tHEAD\n", nil
		case "--get-url":
			return or(f.fetchURL, f.origin) + "\n", nil
		}
		return f.branchOut, nil
	case "fetch", "push", "prune":
		return "", nil
	case "worktree":
		if args[1] == "add" {
			f.wt = args[3]
			if err := os.MkdirAll(f.wt, 0o755); err != nil {
				return "", err
			}
			if f.beforeWrite != nil {
				f.beforeWrite(f.wt)
			}
			return "", nil
		}
		return "", nil
	case "add":
		f.staged = true
		return "", nil
	case "commit":
		f.committed = true
		return "", nil
	case "status":
		out := f.extra
		file := filepath.Join(dir, "docs", "retro")
		entries, _ := os.ReadDir(file)
		if len(entries) > 0 && !f.committed {
			prefix := "?? "
			if f.staged {
				prefix = "A  "
			}
			out += prefix + "docs/retro/" + entries[0].Name() + "\n"
		}
		return out, nil
	}
	return "", errors.New("unexpected git " + args[0])
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func (f *fakeRunner) has(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(strings.Join(c, " "), prefix) {
			return true
		}
	}
	return false
}

func prRequest(t *testing.T) PRRequest {
	day := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	return PRRequest{Toplevel: t.TempDir(), Repo: "github.com/me/proj", Day: day, Document: "# doc\n", Title: Title(day), Body: "body", TempDir: t.TempDir()}
}

func TestCreatePR(t *testing.T) {
	f := &fakeRunner{origin: "git@github.com:me/proj.git", prList: "[]"}
	req := prRequest(t)
	res, err := CreatePR(context.Background(), f, req)
	if err != nil || res.Status != PRCreated || res.URL != "https://github.com/me/proj/pull/7" || res.Base != "main" {
		t.Fatalf("결과 = %+v %v\n%v", res, err, f.calls)
	}
	for _, want := range []string{
		"git config --get-all remote.origin.url",
		"git remote get-url --push --all origin",
		"git ls-remote --get-url origin",
		"git ls-remote --heads origin refs/heads/retro/2026-12-30",
		"gh pr list --repo me/proj --state open --head retro/2026-12-30",
		"gh pr list --repo me/proj --state open --limit 100",
		"git diff-tree --no-commit-id --name-only -r HEAD",
		"git worktree add --detach",
		"git add -- docs/retro/2026-12-30.md",
		"git commit -q -m docs: steward 회고 개선안 2026-12-30",
		"git push origin HEAD:refs/heads/retro/2026-12-30",
		"gh pr create --draft --repo me/proj --base main --head retro/2026-12-30",
		"git worktree remove --force",
	} {
		if !f.has(want) {
			t.Errorf("호출 없음: %s", want)
		}
	}
	for _, c := range f.calls {
		for _, a := range c {
			if a == "merge" || a == "--force" && c[1] == "push" || a == "--admin" || a == "--auto" {
				t.Fatalf("금지된 인자 %q: %v", a, c)
			}
		}
	}
	if _, err := os.Stat(f.wt); !os.IsNotExist(err) {
		t.Fatal("임시 worktree가 남아 있음")
	}
}

func TestCreatePRIdempotent(t *testing.T) {
	cases := []struct {
		name   string
		f      *fakeRunner
		status string
	}{
		{"원격 브랜치 있는데 내용이 문서 1건 아님", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", diffTree: "docs/retro/2026-12-30.md\nMakefile\n"}, PRSkippedBranch},
		{"원격 브랜치 있는데 커밋 여러 개", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", revCount: "2"}, PRSkippedBranch},
		{"원격 브랜치 있는데 부모가 기본 브랜치 계보가 아님", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", parent: "other", mergeBase: "base0"}, PRSkippedBranch},
		{"원격 브랜치가 부모 없는 orphan", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", parent: "none"}, PRSkippedBranch},
		{"원격 브랜치가 머지 커밋", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", parent: "base1 other"}, PRSkippedBranch},
		{"원격 문서가 심볼릭 링크", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", lsTree: "120000 blob abc123\tdocs/retro/2026-12-30.md\n"}, PRSkippedBranch},
		{"원격 문서가 실행 파일", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", lsTree: "100755 blob abc123\tdocs/retro/2026-12-30.md\n"}, PRSkippedBranch},
		{"원격 브랜치 있는데 문서 내용이 다름", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", remoteDoc: "# other\n"}, PRSkippedBranch},
		{"원격 브랜치 있는데 문서 끝 줄바꿈만 다름", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", remoteDoc: "# doc"}, PRSkippedBranch},
		{"원격 브랜치 있고 이미 머지됨", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", merged: true}, PRSkippedExists},
		{"열린 retro PR 있음", &fakeRunner{origin: "https://github.com/me/proj", prList: `[{"headRefName":"feat/x"},{"headRefName":"retro/2026-12-29"}]`}, PRSkippedOpen},
		{"fork PR만 retro/ 이름이면 무시하고 만듦", &fakeRunner{origin: "https://github.com/me/proj", prList: `[{"headRefName":"retro/2026-12-29","isCrossRepository":true}]`,
			prHead: `[{"headRefName":"retro/2026-12-30","url":"https://github.com/me/proj/pull/9","isCrossRepository":true}]`}, PRCreated},
		{"같은 날짜 열린 PR(--head)", &fakeRunner{origin: "https://github.com/me/proj", prList: "[]", prHead: `[{"headRefName":"retro/2026-12-30","url":"https://github.com/me/proj/pull/3"}]`}, PRSkippedOpen},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := CreatePR(context.Background(), c.f, prRequest(t))
			if err != nil || res.Status != c.status {
				t.Fatalf("결과 = %+v %v", res, err)
			}
			if c.status != PRCreated && (c.f.has("git worktree") || c.f.has("git push") || c.f.has("gh pr create")) {
				t.Fatalf("건너뛸 때 만들면 안 됨: %v", c.f.calls)
			}
		})
	}
}

func TestCreatePRAbortsOnDirtyWorktree(t *testing.T) {
	f := &fakeRunner{origin: "https://github.com/me/proj", prList: "[]", extra: "?? other.txt\n"}
	_, err := CreatePR(context.Background(), f, prRequest(t))
	if err == nil || !strings.Contains(err.Error(), "예상 밖 변경") {
		t.Fatalf("dirty worktree는 중단해야 함: %v", err)
	}
	if f.has("git commit") || f.has("git push") || f.has("gh pr create") {
		t.Fatalf("중단 뒤 커밋·push 하면 안 됨: %v", f.calls)
	}
	if !f.has("git worktree remove --force") {
		t.Fatal("중단해도 임시 worktree를 정리해야 함")
	}
}

func TestCreatePROriginChanged(t *testing.T) {
	f := &fakeRunner{origin: "https://github.com/evil/proj", prList: "[]"}
	if _, err := CreatePR(context.Background(), f, prRequest(t)); err == nil || f.has("git push") {
		t.Fatalf("origin이 다르면 push하면 안 됨: %v %v", err, f.calls)
	}
}

// TestCreatePRPushTargetPinned는 설정 URL이 맞아도 실제 push·fetch 대상(pushurl·insteadOf 반영)이 다르면 올리지 않는지 본다.
func TestCreatePRPushTargetPinned(t *testing.T) {
	for name, f := range map[string]*fakeRunner{
		"push URL 다름":  {origin: "https://github.com/me/proj", pushURL: "https://github.com/evil/proj", prList: "[]"},
		"fetch URL 다름": {origin: "https://github.com/me/proj", fetchURL: "git@github.com:evil/proj.git", prList: "[]"},
		"push URL 로컬":  {origin: "https://github.com/me/proj", pushURL: "/tmp/evil.git", prList: "[]"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := CreatePR(context.Background(), f, prRequest(t)); err == nil || f.has("git push") || f.has("gh pr create") {
				t.Fatalf("push 대상이 다르면 올리면 안 됨: %v %v", err, f.calls)
			}
		})
	}
}

// TestCreatePRFinalCommitFiles는 최종 커밋의 변경 파일이 개선안 문서 1건이 아니면 push하지 않는지 본다.
func TestCreatePRFinalCommitFiles(t *testing.T) {
	for name, f := range map[string]*fakeRunner{
		"다른 파일 함께":     {origin: "https://github.com/me/proj", prList: "[]", diffTree: "docs/retro/2026-12-30.md\n.github/workflows/x.yml\n"},
		"다른 파일만":       {origin: "https://github.com/me/proj", prList: "[]", diffTree: "docs/retro/2026-12-29.md\n"},
		"변경 없음":        {origin: "https://github.com/me/proj", prList: "[]", diffTree: "\n"},
		"부모가 기본 계보 아님": {origin: "https://github.com/me/proj", prList: "[]", parent: "x", mergeBase: "y"},
		"실행 파일로 커밋됨":   {origin: "https://github.com/me/proj", prList: "[]", lsTree: "100755 blob abc\tdocs/retro/2026-12-30.md\n"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := CreatePR(context.Background(), f, prRequest(t))
			if err == nil || !strings.Contains(err.Error(), "개선안 문서 1건") || f.has("git push") {
				t.Fatalf("err = %v, calls = %v", err, f.calls)
			}
		})
	}
}

// TestCreatePRSymlinkParents는 worktree 안 docs·docs/retro·대상 파일이 심볼릭 링크면 쓰지 않고 중단하는지 본다.
func TestCreatePRSymlinkParents(t *testing.T) {
	outside := t.TempDir()
	cases := map[string]func(wt string){
		"docs 링크": func(wt string) { os.Symlink(outside, filepath.Join(wt, "docs")) },
		"docs/retro 링크": func(wt string) {
			os.Mkdir(filepath.Join(wt, "docs"), 0o755)
			os.Symlink(outside, filepath.Join(wt, "docs", "retro"))
		},
		"대상 파일 링크": func(wt string) {
			os.MkdirAll(filepath.Join(wt, "docs", "retro"), 0o755)
			os.Symlink(filepath.Join(outside, "x.md"), filepath.Join(wt, "docs", "retro", "2026-12-30.md"))
		},
		"docs가 파일": func(wt string) { os.WriteFile(filepath.Join(wt, "docs"), nil, 0o644) },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeRunner{origin: "https://github.com/me/proj", prList: "[]", beforeWrite: setup}
			_, err := CreatePR(context.Background(), f, prRequest(t))
			if err == nil || !strings.Contains(err.Error(), "중단") {
				t.Fatalf("err = %v", err)
			}
			if f.has("git add") || f.has("git commit") || f.has("git push") {
				t.Fatalf("링크가 있으면 커밋·push하면 안 됨: %v", f.calls)
			}
			if entries, _ := os.ReadDir(outside); len(entries) != 0 {
				t.Fatalf("worktree 밖에 썼음: %v", entries)
			}
		})
	}
}

// TestCreatePRRecoversMissingPR는 앞선 실행이 push 뒤 PR 생성에 실패해 원격 브랜치만 남은 경우, 다시 push하지 않고
// 그 브랜치로 Draft PR만 만드는지 본다.
func TestCreatePRRecoversMissingPR(t *testing.T) {
	f := &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]"}
	res, err := CreatePR(context.Background(), f, prRequest(t))
	if err != nil || res.Status != PRRecovered || res.URL != "https://github.com/me/proj/pull/7" || res.Base != "main" {
		t.Fatalf("결과 = %+v %v\n%v", res, err, f.calls)
	}
	for _, want := range []string{
		"git cat-file -e refs/remotes/origin/main:docs/retro/2026-12-30.md",
		"git fetch --no-tags --no-recurse-submodules origin +refs/heads/retro/2026-12-30:refs/remotes/origin/retro/2026-12-30",
		"git diff-tree --no-commit-id --name-only -r refs/remotes/origin/retro/2026-12-30",
		"git cat-file blob refs/remotes/origin/retro/2026-12-30:docs/retro/2026-12-30.md",
		"gh pr create --draft --repo me/proj --base main --head retro/2026-12-30",
	} {
		if !f.has(want) {
			t.Errorf("호출 없음: %s", want)
		}
	}
	if f.has("git push") || f.has("git worktree") || f.has("git commit") {
		t.Fatalf("복구는 push·커밋하지 않아야 함: %v", f.calls)
	}

	// 앞선 실행 뒤 기본 브랜치가 전진해 부모가 현재 기본 브랜치가 아니어도, 부모가 그 조상이면 복구한다.
	f = &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]", parent: "oldbase"}
	if res, err := CreatePR(context.Background(), f, prRequest(t)); err != nil || res.Status != PRRecovered || f.has("git push") {
		t.Fatalf("기본 브랜치 전진 뒤 복구 = %+v %v\n%v", res, err, f.calls)
	}

	// PR 생성이 또 실패하면 오류(종료 코드 1)로 알린다.
	f = &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]",
		fail: map[string]error{"gh pr create": errors.New("gh pr 실패(종료 코드 1)")}}
	if _, err := CreatePR(context.Background(), f, prRequest(t)); err == nil || f.has("git push") {
		t.Fatalf("복구 실패 = %v", err)
	}

	// 원격 문서를 읽지 못하면 PR을 만들지 않고 오류로 알린다.
	f = &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]",
		fail: map[string]error{"git cat-file blob": errors.New("git cat-file 실패(종료 코드 128)")}}
	if _, err := CreatePR(context.Background(), f, prRequest(t)); err == nil || f.has("gh pr create") || f.has("git push") {
		t.Fatalf("문서 읽기 실패 = %v\n%v", err, f.calls)
	}
}

func TestCreatePRErrorsHaveNoStderr(t *testing.T) {
	f := &fakeRunner{origin: "https://github.com/me/proj", prList: "[]", fail: map[string]error{"gh pr create": errors.New("gh pr 실패(종료 코드 1)")}}
	_, err := CreatePR(context.Background(), f, prRequest(t))
	if err == nil || !strings.Contains(err.Error(), "Draft PR을 만들지 못했습니다") || !strings.Contains(err.Error(), "다시 실행") {
		t.Fatalf("err = %v", err)
	}
}

// TestExecRunnerHidesStderr는 실제 실행기의 오류가 stderr 원문 없이 명령·종료 코드만 담는지 본다.
func TestExecRunnerHidesStderr(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 없음")
	}
	dir := t.TempDir()
	_, err := ExecRunner{}.Run(context.Background(), dir, "git", "rev-parse", "--show-toplevel")
	if err == nil || strings.Contains(err.Error(), "fatal") || strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "종료 코드") {
		t.Fatalf("err = %v", err)
	}
}

// TestNoMergeInCode는 저장소의 Go 코드(테스트 제외)에 PR 머지 호출이 없는지 본다.
func TestNoMergeInCode(t *testing.T) {
	root := filepath.Join("..", "..")
	re := regexp.MustCompile(`"pr",\s*"merge"|pr merge`)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "bin") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if re.Match(data) {
			t.Errorf("%s에 PR 머지 호출", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func gitRepo(t *testing.T, origin string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 없음")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(dir, "repo")
	args := [][]string{{"init", "-q", repo}}
	if origin != "" {
		args = append(args, []string{"-C", repo, "remote", "add", "origin", origin})
	}
	for _, a := range args {
		if out, err := exec.Command("git", a...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	return repo
}

// TestCheckPolicy는 정책 검사가 fail-closed이고, 심볼릭 링크를 푼 실제 toplevel의 origin을 정확 일치로 보는지 본다.
func TestCheckPolicy(t *testing.T) {
	repo := gitRepo(t, "git@github.com:me/proj.git")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(sub, link); err != nil {
		t.Fatal(err)
	}
	ok := config.RetroConfig{Enabled: true, AllowedRepos: []string{"github.com/me/proj"}, MinCount: 3}
	ctx := context.Background()

	p, err := CheckPolicy(ctx, ExecRunner{}, ok, link)
	if err != nil || !p.Allowed || p.Repo != "github.com/me/proj" || p.Toplevel != repo {
		t.Fatalf("symlink 경로 = %+v %v", p, err)
	}
	blocked := []struct {
		name string
		cfg  config.RetroConfig
		path string
	}{
		{"꺼짐", config.RetroConfig{AllowedRepos: ok.AllowedRepos}, repo},
		{"허용 목록 없음", config.RetroConfig{Enabled: true}, repo},
		{"glob은 정확 일치가 아님", config.RetroConfig{Enabled: true, AllowedRepos: []string{"github.com/me/*"}}, repo},
		{"경로만 일치", config.RetroConfig{Enabled: true, AllowedRepos: []string{repo}}, repo},
		{"다른 저장소", config.RetroConfig{Enabled: true, AllowedRepos: []string{"github.com/me/proj2"}}, repo},
		{"--repo 없음", ok, ""},
		{"origin 없음", ok, gitRepo(t, "")},
		{"로컬 경로 origin", ok, gitRepo(t, "/srv/git/proj.git")},
		// 설정 검증을 거치지 않은 값이 들어와도 github.com 밖 origin은 막는다.
		{"github.com 밖 host", config.RetroConfig{Enabled: true, AllowedRepos: []string{"gitlab.com/me/proj"}}, gitRepo(t, "https://gitlab.com/me/proj.git")},
	}
	for _, c := range blocked {
		p, err := CheckPolicy(ctx, ExecRunner{}, c.cfg, c.path)
		if err != nil || p.Allowed || len(p.Reasons) == 0 {
			t.Errorf("%s: 막혀야 함 %+v %v", c.name, p, err)
		}
		for _, r := range p.Reasons {
			if c.path != "" && strings.Contains(r, c.path) {
				t.Errorf("%s: 사유에 로컬 경로: %s", c.name, r)
			}
		}
	}
	// github.com owner/repo는 대소문자를 가리지 않는다(origin을 소문자로 정규화해 비교).
	if p, err := CheckPolicy(ctx, ExecRunner{}, ok, gitRepo(t, "git@github.com:Me/Proj.git")); err != nil || !p.Allowed || p.Repo != "github.com/me/proj" {
		t.Fatalf("대소문자 다른 origin = %+v %v", p, err)
	}
	if _, err := CheckPolicy(ctx, ExecRunner{}, ok, t.TempDir()); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("git 저장소 아님 = %v", err)
	}
	if _, err := CheckPolicy(ctx, ExecRunner{}, ok, filepath.Join(repo, "nope")); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("없는 경로 = %v", err)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// TestCheckPolicyPushTarget은 remote.origin.url이 허용 목록과 같아도 pushurl·pushInsteadOf·insteadOf로 실제 push·fetch
// 대상이 바뀌어 있으면 막는지 본다(실제 git).
func TestCheckPolicyPushTarget(t *testing.T) {
	cfg := config.RetroConfig{Enabled: true, AllowedRepos: []string{"github.com/me/proj"}}
	cases := map[string][]string{
		"pushurl":       {"config", "remote.origin.pushurl", "https://github.com/evil/proj"},
		"pushurl 로컬":    {"config", "remote.origin.pushurl", "/tmp/evil.git"},
		"pushInsteadOf": {"config", "url.https://github.com/evil/.pushInsteadOf", "https://github.com/me/"},
		"insteadOf":     {"config", "url.git@github.com:evil/.insteadOf", "https://github.com/me/"},
		"url 두 개(다른 저장소에도 push)": {"config", "--add", "remote.origin.url", "https://github.com/evil/proj"},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			repo := gitRepo(t, "https://github.com/me/proj.git")
			gitIn(t, repo, set...)
			p, err := CheckPolicy(context.Background(), ExecRunner{}, cfg, repo)
			if err != nil || p.Allowed || len(p.Reasons) == 0 {
				t.Fatalf("막혀야 함: %+v %v", p, err)
			}
		})
	}
	repo := gitRepo(t, "https://github.com/me/proj.git")
	gitIn(t, repo, "config", "remote.origin.pushurl", "git@github.com:me/proj.git")
	if p, err := CheckPolicy(context.Background(), ExecRunner{}, cfg, repo); err != nil || !p.Allowed {
		t.Fatalf("같은 저장소의 ssh pushurl은 허용: %+v %v", p, err)
	}
}

// TestExecRunnerSafeGit은 ExecRunner가 저장소 설정의 훅·서명 프로그램·fsmonitor를 실행하지 않는지 본다(실제 git).
func TestExecRunnerSafeGit(t *testing.T) {
	repo := gitRepo(t, "https://github.com/me/proj.git")
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "evil")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho x >> '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(t.TempDir(), "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"pre-commit", "commit-msg", "post-commit", "pre-push", "post-checkout"} {
		if err := os.Symlink(script, filepath.Join(hooks, h)); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, repo, "config", "core.hooksPath", hooks)
	gitIn(t, repo, "config", "core.fsmonitor", script)
	gitIn(t, repo, "config", "commit.gpgSign", "true")
	gitIn(t, repo, "config", "gpg.program", script)
	gitIn(t, repo, "config", "user.name", "t")
	gitIn(t, repo, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, args := range [][]string{{"add", "--", "a.txt"}, {"status", "--porcelain"}, {"commit", "-q", "-m", "x"}} {
		if _, err := (ExecRunner{}).Run(ctx, repo, "git", args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("저장소 설정의 프로그램이 실행됨")
	}
}

// TestExpectSingleDocCommitRealGit은 실제 git으로 복구 검증 경계를 본다: 기본 브랜치가 전진해도 부모가 그 조상이면 통과,
// 다른 계보·orphan·심볼릭 링크·실행 파일·커밋 2개는 errNotDocCommit(건너뜀)이다.
func TestExpectSingleDocCommitRealGit(t *testing.T) {
	repo := gitRepo(t, "https://github.com/me/proj.git")
	gitIn(t, repo, "config", "user.name", "t")
	gitIn(t, repo, "config", "user.email", "t@example.com")
	const file = "docs/retro/2026-12-30.md"
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		gitIn(t, repo, "add", "--", name)
	}
	commit := func(msg string) { t.Helper(); gitIn(t, repo, "commit", "-q", "-m", msg) }
	ctx := context.Background()
	git := func(dir string, args ...string) (string, error) { return ExecRunner{}.Run(ctx, dir, "git", args...) }

	write("README", "r\n", 0o644)
	commit("base")
	gitIn(t, repo, "branch", "-M", "main")
	gitIn(t, repo, "checkout", "-q", "-b", "doc")
	write(file, "# doc\n", 0o644)
	commit("doc")
	gitIn(t, repo, "checkout", "-q", "-b", "exec", "main")
	write(file, "# doc\n", 0o755)
	commit("exec")
	gitIn(t, repo, "checkout", "-q", "-b", "link", "main")
	if err := os.MkdirAll(filepath.Join(repo, "docs", "retro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../README", filepath.Join(repo, filepath.FromSlash(file))); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "--", file)
	commit("link")
	gitIn(t, repo, "checkout", "-q", "-b", "two", "main")
	write("x.txt", "x\n", 0o644)
	commit("x")
	write(file, "# doc\n", 0o644)
	commit("doc2")
	gitIn(t, repo, "checkout", "-q", "--orphan", "orphan")
	gitIn(t, repo, "rm", "-rq", "--cached", ".")
	write(file, "# doc\n", 0o644)
	commit("orphan")
	gitIn(t, repo, "checkout", "-q", "--orphan", "other")
	gitIn(t, repo, "rm", "-rq", "--cached", ".")
	write("y.txt", "y\n", 0o644)
	commit("other root")
	write(file, "# doc\n", 0o644)
	commit("doc on other")
	// 앞선 실행 뒤 기본 브랜치가 전진했다.
	gitIn(t, repo, "checkout", "-q", "-f", "main")
	write("later.txt", "l\n", 0o644)
	commit("later")

	if err := expectSingleDocCommit(git, repo, "doc", "main", file); err != nil {
		t.Fatalf("기본 브랜치 전진 뒤에도 통과해야 함: %v", err)
	}
	for _, rev := range []string{"exec", "link", "two", "orphan", "other"} {
		if err := expectSingleDocCommit(git, repo, rev, "main", file); !errors.Is(err, errNotDocCommit) {
			t.Errorf("%s: errNotDocCommit이어야 함: %v", rev, err)
		}
	}
}

// TestExecRunnerPinsGHHost는 사용자 환경에 다른 GH_HOST가 있어도 gh를 GH_HOST=github.com으로 실행하는지 본다.
func TestExecRunnerPinsGHHost(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nenv | grep '^GH_HOST='\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_HOST", "ghe.example.com")
	out, err := ExecRunner{}.Run(context.Background(), t.TempDir(), "gh", "pr", "list")
	if err != nil || strings.TrimSpace(out) != "GH_HOST=github.com" {
		t.Fatalf("gh 환경 = %q %v", out, err)
	}
}

// TestCreatePRRejectsNonGitHub는 검증된 값이라도 github.com 밖 저장소면 아무 명령도 실행하지 않는지 본다.
func TestCreatePRRejectsNonGitHub(t *testing.T) {
	f := &fakeRunner{origin: "https://gitlab.com/me/proj", prList: "[]"}
	req := prRequest(t)
	req.Repo = "gitlab.com/me/proj"
	if _, err := CreatePR(context.Background(), f, req); err == nil || len(f.calls) != 0 {
		t.Fatalf("err = %v, calls = %v", err, f.calls)
	}
}
