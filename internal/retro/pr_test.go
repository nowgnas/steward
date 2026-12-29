package retro

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	branchOut string // ls-remote --heads 출력
	prList    string // gh pr list 출력
	extra     string // status에 더할 예상 밖 줄
	fail      map[string]error
	staged    bool
	committed bool
	wt        string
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
		return f.prList, nil
	case name == "gh" && args[0] == "pr" && args[1] == "create":
		return "https://github.com/me/proj/pull/7\n", nil
	case name != "git":
		return "", errors.New("unexpected")
	}
	switch args[0] {
	case "config":
		return f.origin + "\n", nil
	case "rev-parse":
		return dir + "\n", nil
	case "ls-remote":
		if args[1] == "--symref" {
			return "ref: refs/heads/main\tHEAD\nabc123\tHEAD\n", nil
		}
		return f.branchOut, nil
	case "fetch", "push", "prune":
		return "", nil
	case "worktree":
		if args[1] == "add" {
			f.wt = args[3]
			return "", os.MkdirAll(f.wt, 0o755)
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
		"git ls-remote --heads origin refs/heads/retro/2026-12-30",
		"gh pr list --repo me/proj --state open",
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
		{"원격 브랜치 있음", &fakeRunner{origin: "https://github.com/me/proj", branchOut: "abc\trefs/heads/retro/2026-12-30\n", prList: "[]"}, PRSkippedBranch},
		{"열린 retro PR 있음", &fakeRunner{origin: "https://github.com/me/proj", prList: `[{"headRefName":"feat/x"},{"headRefName":"retro/2026-12-29"}]`}, PRSkippedOpen},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := CreatePR(context.Background(), c.f, prRequest(t))
			if err != nil || res.Status != c.status {
				t.Fatalf("결과 = %+v %v", res, err)
			}
			if c.f.has("git worktree") || c.f.has("git push") || c.f.has("gh pr create") {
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

func TestCreatePRErrorsHaveNoStderr(t *testing.T) {
	f := &fakeRunner{origin: "https://github.com/me/proj", prList: "[]", fail: map[string]error{"gh pr create": errors.New("gh pr 실패(종료 코드 1)")}}
	_, err := CreatePR(context.Background(), f, prRequest(t))
	if err == nil || !strings.Contains(err.Error(), "Draft PR을 만들지 못했습니다") {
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
	if _, err := CheckPolicy(ctx, ExecRunner{}, ok, t.TempDir()); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("git 저장소 아님 = %v", err)
	}
	if _, err := CheckPolicy(ctx, ExecRunner{}, ok, filepath.Join(repo, "nope")); !errors.Is(err, ErrNotRepo) {
		t.Fatalf("없는 경로 = %v", err)
	}
}
