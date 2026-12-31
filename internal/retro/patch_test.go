package retro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/safegit"
	"github.com/nowgnas/steward/internal/state"
)

var patchDay = time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)

// patchRunner는 로컬 git은 실제로 실행하고, 원격에 닿는 호출(ls-remote --heads·--symref, fetch, push, gh)은 기록만 하고
// 정해 둔 값을 돌려준다. push하면 HEAD를 refs/stub/pushed에 두고, 원격 패치 브랜치 fetch는 refs/stub/remote를 쓴다.
type patchRunner struct {
	calls     []string
	branchOut string
	prList    string
	prHead    string
	prAll     string
	prBody    string
	pushed    []string
}

func (p *patchRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	p.calls = append(p.calls, name+" "+strings.Join(args, " "))
	if name == "gh" {
		switch args[1] {
		case "list":
			if i := slices.Index(args, "--state"); i >= 0 && args[i+1] == "all" {
				return or(p.prAll, "[]"), nil
			}
			if slices.Contains(args, "--head") {
				return or(p.prHead, "[]"), nil
			}
			return or(p.prList, "[]"), nil
		case "create":
			p.prBody = args[slices.Index(args, "--body")+1]
			return "https://github.com/me/proj/pull/11\n", nil
		}
		return "", errors.New("unexpected gh")
	}
	if name != "git" {
		return "", errors.New("unexpected " + name)
	}
	switch args[0] {
	case "ls-remote":
		switch args[1] {
		case "--symref":
			return "ref: refs/heads/main\tHEAD\n", nil
		case "--heads":
			return p.branchOut, nil
		}
	case "fetch":
		_, dst, _ := strings.Cut(args[len(args)-1], ":")
		if strings.HasPrefix(dst, "refs/remotes/origin/retro/") {
			if out, err := exec.Command("git", "-C", dir, "update-ref", dst, "refs/stub/remote").CombinedOutput(); err != nil {
				return "", fmt.Errorf("%v %s", err, out)
			}
		}
		return "", nil
	case "push":
		out, err := exec.Command("git", "-C", dir, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD").Output()
		if err != nil {
			return "", err
		}
		p.pushed = strings.Fields(string(out))
		return "", nil
	}
	return ExecRunner{}.Run(ctx, dir, name, args...)
}

func (p *patchRunner) called(prefix string) bool {
	for _, c := range p.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// patchRepo는 origin이 github.com/me/proj이고 원인 후보 대상 파일·go.mod·.github가 커밋된 저장소를 만든다.
func patchRepo(t *testing.T) string {
	t.Helper()
	repo := gitRepo(t, "git@github.com:me/proj.git")
	files := map[string]string{
		"skills/cos/SKILL.md":           "# cos\n",
		"internal/worker/task_check.go": "package worker\n",
		"go.mod":                        "module example.com/proj\n\ngo 1.23\n",
		".github/workflows/ci.yml":      "on: push\n",
		"README.md":                     "# proj\n",
	}
	for f, body := range files {
		p := filepath.Join(repo, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range [][]string{
		{"config", "user.name", "t"}, {"config", "user.email", "t@example.com"},
		{"add", "-A"}, {"commit", "-q", "-m", "init"},
		{"update-ref", "refs/remotes/origin/main", "HEAD"},
	} {
		gitIn(t, repo, a...)
	}
	return repo
}

// specReport는 spec 피드백 n건으로 task-spec 후보가 생긴 외부용 집계다.
func specReport(n int) Report {
	var events []state.Event
	for i := 0; i < n; i++ {
		events = append(events, ev(i, state.EventUserFeedback, fmt.Sprintf("secret-slug-%d", i), func(e *state.Event) { e.Kind = "redo"; e.Detail = "category spec" }))
	}
	return Build(events, t0, t0.Add(24*time.Hour), Options{External: true, Repo: repoA})
}

// writeFiles는 dir 안에 파일을 쓰는 가짜 Patcher를 만든다. called에 호출 여부와 받은 프롬프트를 남긴다.
type fakePatcher struct {
	called bool
	prompt string
	dir    string
	edit   func(t *testing.T, dir string)
	t      *testing.T
}

func (f *fakePatcher) patch(_ context.Context, dir string, plan PatchPlan) error {
	f.called, f.prompt, f.dir = true, PatchPrompt(plan), dir
	if f.edit != nil {
		f.edit(f.t, dir)
	}
	return nil
}

func write(t *testing.T, dir, file, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func okVet(context.Context, string) error { return nil }

func patchReq(repo string, r Report, p *fakePatcher, vet Verifier, tmp string) PatchRequest {
	return PatchRequest{Toplevel: repo, Repo: repoA, Day: patchDay, Report: r, Patcher: p.patch, Verifier: vet, TempDir: tmp}
}

func TestPlanPatch(t *testing.T) {
	causes := []Cause{
		{ID: CauseTaskSpec, Targets: []string{"skills/cos/SKILL.md", "internal/worker/task_check.go"}},
		{ID: CauseVerify, Targets: []string{"skills/cos/SKILL.md", ".github/workflows/ci.yml", "go.mod", "../x", "/abs"}},
		{ID: CauseUnattributed, Targets: []string{}},
	}
	p := PlanPatch(causes)
	if want := []string{"internal/worker/task_check.go", "skills/cos/SKILL.md"}; !slices.Equal(p.Targets, want) {
		t.Fatalf("Targets = %v", p.Targets)
	}
	if want := []string{"internal/worker/task_check.go", "internal/worker/task_check_test.go", "skills/cos/SKILL.md"}; !slices.Equal(p.Allowed, want) {
		t.Fatalf("Allowed = %v", p.Allowed)
	}
	if len(p.Causes) != 2 || p.Causes[0].ID != CauseTaskSpec {
		t.Fatalf("Causes = %+v", p.Causes)
	}
	if p := PlanPatch([]Cause{{ID: CauseUnattributed, Targets: []string{"skills/cos/SKILL.md"}}}); len(p.Targets) != 0 || len(p.Causes) != 0 {
		t.Fatalf("unattributed는 빼야 함: %+v", p)
	}
	if PatchBranch(patchDay) != "retro/patch-2026-12-30" || Branch(patchDay) == PatchBranch(patchDay) {
		t.Fatal(PatchBranch(patchDay))
	}
}

// TestPatchPromptPrivacy는 프롬프트에 집계된 원인 후보와 허용 경로만 있고 slug·저장소·로컬 경로가 없는지 본다.
func TestPatchPromptPrivacy(t *testing.T) {
	plan := PlanPatch(specReport(3).Causes)
	prompt := PatchPrompt(plan)
	for _, want := range []string{"skills/cos/SKILL.md", "internal/worker/task_check_test.go", "작업지시문"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("프롬프트에 %q 없음", want)
		}
	}
	for _, bad := range []string{"secret-slug", repoA, "/tmp", os.TempDir(), "category spec"} {
		if strings.Contains(prompt, bad) {
			t.Errorf("프롬프트에 %q", bad)
		}
	}
	body := PatchPRBody(specReport(3), plan, []string{"skills/cos/SKILL.md"})
	for _, bad := range []string{"secret-slug", repoA, os.TempDir()} {
		if strings.Contains(body, bad) {
			t.Errorf("PR 본문에 %q", bad)
		}
	}
	if !strings.Contains(body, "## 집계") || !strings.Contains(body, "## 변경된 파일") || !strings.Contains(body, "체크리스트") {
		t.Fatalf("PR 본문 = %s", body)
	}
}

// TestCreatePatchPR는 가짜 Patcher로 대상 파일만 고치면 범위 검사·go vet을 거쳐 그 파일만 커밋해 올리고 Draft PR을
// 만드는지, 머지 호출이 없고 임시 worktree·원래 저장소가 깨끗한지 본다.
func TestCreatePatchPR(t *testing.T) {
	repo := patchRepo(t)
	run := &patchRunner{}
	p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
		write(t, dir, "skills/cos/SKILL.md", "# cos\n\n지시문 예시를 추가함\n")
		write(t, dir, "internal/worker/task_check_test.go", "package worker\n")
	}}
	vetCalled := false
	vet := func(_ context.Context, dir string) error { vetCalled = dir == p.dir; return nil }
	res, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, vet, t.TempDir()))
	if err != nil || res.Status != PRCreated || res.Skipped || res.URL == "" || res.Branch != "retro/patch-2026-12-30" || res.Base != "main" {
		t.Fatalf("결과 = %+v %v\n%v", res, err, run.calls)
	}
	want := []string{"internal/worker/task_check_test.go", "skills/cos/SKILL.md"}
	if !slices.Equal(res.Files, want) || !slices.Equal(run.pushed, want) {
		t.Fatalf("변경 = %v, 올린 파일 = %v", res.Files, run.pushed)
	}
	if !p.called || !vetCalled {
		t.Fatalf("patcher=%v vet=%v", p.called, vetCalled)
	}
	if !run.called("gh pr create --draft --repo me/proj --base main --head retro/patch-2026-12-30") || !run.called("git push origin HEAD:refs/heads/retro/patch-2026-12-30") {
		t.Fatalf("호출 = %v", run.calls)
	}
	for _, c := range run.calls {
		if strings.Contains(c, "merge") && strings.HasPrefix(c, "gh ") || strings.HasPrefix(c, "git push") && strings.Contains(c, "--force") {
			t.Fatalf("금지된 호출: %s", c)
		}
	}
	if !strings.Contains(run.prBody, "`skills/cos/SKILL.md`") || strings.Contains(run.prBody, "secret-slug") || strings.Contains(run.prBody, repo) {
		t.Fatalf("PR 본문 = %s", run.prBody)
	}
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
		t.Fatal("임시 worktree가 남아 있음")
	}
	if out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output(); strings.Count(string(out), "\n") != 1 {
		t.Fatalf("worktree가 남음: %s", out)
	}
	if out, _ := exec.Command("git", "-C", repo, "status", "--porcelain").Output(); len(out) != 0 {
		t.Fatalf("원래 저장소가 바뀜: %s", out)
	}
	if strings.Contains(PatchCommitMessage(patchDay, PlanPatch(nil)), "Co-Authored-By") {
		t.Fatal("커밋 메시지에 Co-Authored-By")
	}
}

// TestCreatePatchPRRejects는 안전 규칙을 어긴 변경이면 커밋·push·PR 없이 중단하고 worktree를 지우는지 본다.
func TestCreatePatchPRRejects(t *testing.T) {
	cases := []struct {
		name string
		edit func(t *testing.T, dir string)
		vet  Verifier
		want string
	}{
		{"범위 밖 파일", func(t *testing.T, dir string) {
			write(t, dir, "skills/cos/SKILL.md", "x\n")
			write(t, dir, "README.md", "changed\n")
		}, okVet, "허용 대상 밖"},
		{"범위 밖 새 파일", func(t *testing.T, dir string) { write(t, dir, "internal/worker/extra.go", "package worker\n") }, okVet, "허용 대상 밖"},
		{".github 변경", func(t *testing.T, dir string) { write(t, dir, ".github/workflows/ci.yml", "on: pull_request\n") }, okVet, "CI"},
		{"go.mod 변경", func(t *testing.T, dir string) { write(t, dir, "go.mod", "module x\n\nrequire evil v1.0.0\n") }, okVet, "의존성"},
		{"go.sum 추가", func(t *testing.T, dir string) { write(t, dir, "go.sum", "evil v1.0.0 h1:x\n") }, okVet, "의존성"},
		{"대상 파일을 심볼릭 링크로", func(t *testing.T, dir string) {
			p := filepath.Join(dir, "skills", "cos", "SKILL.md")
			os.Remove(p)
			if err := os.Symlink("/etc/passwd", p); err != nil {
				t.Fatal(err)
			}
		}, okVet, "심볼릭 링크"},
		{"범위 밖 심볼릭 링크", func(t *testing.T, dir string) {
			outside := t.TempDir()
			write(t, outside, "task_check_test.go", "package worker\n")
			if err := os.Symlink(outside, filepath.Join(dir, "internal", "worker", "task_check_test.go.d")); err != nil {
				t.Fatal(err)
			}
		}, okVet, "허용 대상 밖"},
		{"파일 수 상한 초과", func(t *testing.T, dir string) {
			for i := 0; i <= MaxPatchFiles; i++ {
				write(t, dir, fmt.Sprintf("skills/cos/n%02d.md", i), "x\n")
			}
		}, okVet, "상한"},
		{"go vet 실패", func(t *testing.T, dir string) {
			write(t, dir, "internal/worker/task_check.go", "package worker\n\nfunc x( {\n")
		}, func(context.Context, string) error { return errors.New("go 실패(종료 코드 1)") }, "go vet"},
		{"허용 대상 삭제", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "skills", "cos", "SKILL.md")); err != nil {
				t.Fatal(err)
			}
		}, okVet, "지울 수 없습니다"},
		{"추가된 줄에 GitHub 토큰", func(t *testing.T, dir string) {
			write(t, dir, "skills/cos/SKILL.md", "# cos\n\ntoken: "+fakeGitHubToken+"\n")
		}, okVet, "비밀값"},
		{"추가된 줄에 URL 자격 증명", func(t *testing.T, dir string) {
			write(t, dir, "skills/cos/SKILL.md", "# cos\n\nhttps://user:hunter2@example.com/x\n")
		}, okVet, "URL 자격 증명"},
		{".git/config 변조", func(t *testing.T, dir string) {
			write(t, dir, "skills/cos/SKILL.md", "x\n")
			out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(filepath.Join(strings.TrimSpace(string(out)), "config"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString("[core]\n\thooksPath = /tmp/evil-hooks\n"); err != nil {
				t.Fatal(err)
			}
		}, okVet, ".git/config"},
		{".git 변조", func(t *testing.T, dir string) {
			write(t, dir, "skills/cos/SKILL.md", "x\n")
			if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, okVet, ".git"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := patchRepo(t)
			run := &patchRunner{}
			p := &fakePatcher{t: t, edit: c.edit}
			res, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, c.vet, t.TempDir()))
			if err == nil || !strings.Contains(err.Error(), c.want) || res.Status == PRCreated {
				t.Fatalf("결과 = %+v %v", res, err)
			}
			if c.name != ".git 변조" && !errors.Is(err, ErrPatchRejected) {
				t.Fatalf("ErrPatchRejected가 아님: %v", err)
			}
			if run.called("git commit") || run.called("git push") || run.called("gh pr create") {
				t.Fatalf("중단 뒤 커밋·push·PR: %v", run.calls)
			}
			if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
				t.Fatal("임시 worktree가 남아 있음")
			}
		})
	}
}

// TestCreatePatchPRSymlinkCheck는 Lstat 검사를 직접 본다(git status가 링크를 어떻게 보이든 막힘).
func TestCreatePatchPRSymlinkCheck(t *testing.T) {
	wt := t.TempDir()
	write(t, wt, "real/a.md", "x\n")
	if err := os.Symlink(filepath.Join(wt, "real"), filepath.Join(wt, "link")); err != nil {
		t.Fatal(err)
	}
	if err := checkNoSymlinks(wt, []string{"link/a.md"}); err == nil || !strings.Contains(err.Error(), "link가 심볼릭 링크") {
		t.Fatalf("상위 링크 = %v", err)
	}
	if err := checkNoSymlinks(wt, []string{"real/a.md", "gone/b.md"}); err != nil {
		t.Fatalf("일반 파일·지워진 파일 = %v", err)
	}
}

func TestCreatePatchPRSkips(t *testing.T) {
	// 대상 파일이 있는 후보가 없으면(unattributed뿐) CLI도 원격도 쓰지 않는다.
	repo := patchRepo(t)
	run := &patchRunner{}
	p := &fakePatcher{t: t}
	unattributed := Build([]state.Event{
		ev(0, state.EventUserFeedback, "a", withKind("redo")),
		ev(1, state.EventUserFeedback, "b", withKind("wrong")),
		ev(2, state.EventUserFeedback, "c", withKind("reject")),
	}, t0, t0.Add(24*time.Hour), Options{External: true, Repo: repoA})
	if len(unattributed.Causes) != 1 || unattributed.Causes[0].ID != CauseUnattributed {
		t.Fatalf("후보 = %+v", unattributed.Causes)
	}
	res, err := CreatePatchPR(context.Background(), run, patchReq(repo, unattributed, p, okVet, t.TempDir()))
	if err != nil || res.Status != PatchSkippedNoTargets || !res.Skipped || p.called || len(run.calls) != 0 {
		t.Fatalf("귀속 불가뿐 = %+v %v patcher=%v %v", res, err, p.called, run.calls)
	}

	// CLI가 아무것도 바꾸지 않으면 PR을 만들지 않는다.
	run = &patchRunner{}
	p = &fakePatcher{t: t}
	res, err = CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
	if err != nil || res.Status != PatchSkippedNoChanges || !res.Skipped || !p.called || run.called("git commit") || run.called("gh pr create") {
		t.Fatalf("변경 0건 = %+v %v %v", res, err, run.calls)
	}

	// 열린 자동 패치 PR이 있으면 CLI를 실행하지 않는다. 개선안 문서 PR(retro/날짜)과 fork PR은 막지 않는다.
	run = &patchRunner{prList: `[{"headRefName":"retro/patch-2026-12-23","url":"https://github.com/me/proj/pull/5"}]`}
	p = &fakePatcher{t: t}
	res, err = CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
	if err != nil || res.Status != PRSkippedOpen || p.called || run.called("git worktree") {
		t.Fatalf("열린 패치 PR = %+v %v", res, err)
	}
	run = &patchRunner{prList: `[{"headRefName":"retro/2026-12-23"},{"headRefName":"retro/patch-2026-12-23","isCrossRepository":true}]`}
	p = &fakePatcher{t: t, edit: func(t *testing.T, dir string) { write(t, dir, "skills/cos/SKILL.md", "y\n") }}
	res, err = CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
	if err != nil || res.Status != PRCreated {
		t.Fatalf("문서 PR·fork PR만 있음 = %+v %v", res, err)
	}
	if !isDocBranch("retro/2026-12-30") || isDocBranch("retro/patch-2026-12-30") {
		t.Fatal("문서 PR 중복 판정이 패치 브랜치를 셈")
	}
}

// TestCreatePatchPRRecover는 원격 패치 브랜치가 허용 범위 안의 커밋 1개이고 커밋 메시지가 자동 패치 메시지와 같으면 push
// 없이 PR만 다시 만들고, 아니면(범위 밖·메시지 불일치·파일 삭제·비밀값·닫힌 PR 있음) 건너뛰는지 본다.
func TestCreatePatchPRRecover(t *testing.T) {
	repo := patchRepo(t)
	n := 0
	branchCommit := func(msg string, change func()) {
		n++
		gitIn(t, repo, "checkout", "-q", "-b", fmt.Sprintf("tmp-%d", n), "refs/remotes/origin/main")
		change()
		gitIn(t, repo, "add", "-A")
		gitIn(t, repo, "commit", "-q", "-m", msg)
		gitIn(t, repo, "update-ref", "refs/stub/remote", "HEAD")
		gitIn(t, repo, "checkout", "-q", "-")
	}
	edit := func(file, body string) func() { return func() { write(t, repo, file, body) } }
	msg := PatchCommitMessage(patchDay, PlanPatch(specReport(3).Causes))
	remote := "abc\trefs/heads/retro/patch-2026-12-30\n"

	branchCommit(msg, edit("skills/cos/SKILL.md", "changed\n"))
	run := &patchRunner{branchOut: remote}
	p := &fakePatcher{t: t}
	res, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
	if err != nil || res.Status != PRRecovered || p.called || run.called("git push") || run.called("git worktree") ||
		!slices.Equal(res.Files, []string{"skills/cos/SKILL.md"}) || !run.called("gh pr create --draft") ||
		!run.called("gh pr list --repo me/proj --head retro/patch-2026-12-30 --state all") {
		t.Fatalf("복구 = %+v %v %v", res, err, run.calls)
	}

	// 사람이 닫거나 머지한 PR이 있으면 다시 열지 않는다. 같은 이름의 fork PR은 보지 않는다.
	run = &patchRunner{branchOut: remote, prAll: `[{"headRefName":"retro/patch-2026-12-30","url":"https://github.com/me/proj/pull/9","state":"CLOSED"}]`}
	res, err = CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
	if err != nil || res.Status != PatchSkippedClosedPR || !res.Skipped || res.URL != "https://github.com/me/proj/pull/9" ||
		run.called("gh pr create") || run.called("git fetch --no-tags --no-recurse-submodules origin +refs/heads/retro/") {
		t.Fatalf("닫힌 PR = %+v %v %v", res, err, run.calls)
	}
	run = &patchRunner{branchOut: remote, prAll: `[{"headRefName":"retro/patch-2026-12-30","url":"https://github.com/x/proj/pull/1","state":"MERGED","isCrossRepository":true}]`}
	if res, err = CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir())); err != nil || res.Status != PRRecovered {
		t.Fatalf("fork PR만 있음 = %+v %v", res, err)
	}

	skipped := []struct {
		name   string
		msg    string
		change func()
	}{
		{"범위 밖 파일", msg, edit("README.md", "changed\n")},
		{"커밋 메시지 불일치", "patch", edit("skills/cos/SKILL.md", "changed\n")},
		{"허용 대상 삭제", msg, func() { gitIn(t, repo, "rm", "-q", "--", "skills/cos/SKILL.md") }},
		{"추가된 줄에 비밀값", msg, edit("skills/cos/SKILL.md", "key "+fakeAWSKey+"\n")},
	}
	for _, c := range skipped {
		branchCommit(c.msg, c.change)
		run = &patchRunner{branchOut: remote}
		res, err = CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
		if err != nil || res.Status != PRSkippedBranch || run.called("gh pr create") || run.called("git push") {
			t.Fatalf("%s: 원격 브랜치 = %+v %v", c.name, res, err)
		}
	}
}

// TestCreatePatchPRCancelCleanup은 CLI 실행 중 ctx가 취소돼도 임시 worktree를 지우고 등록도 남기지 않는지 본다.
func TestCreatePatchPRCancelCleanup(t *testing.T) {
	repo := patchRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := &patchRunner{}
	p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
		write(t, dir, "skills/cos/SKILL.md", "x\n")
		cancel()
	}}
	if _, err := CreatePatchPR(ctx, run, patchReq(repo, specReport(3), p, okVet, t.TempDir())); err == nil {
		t.Fatal("취소됐는데 성공함")
	}
	if run.called("git commit") || run.called("git push") || run.called("gh pr create") {
		t.Fatalf("취소 뒤 커밋·push·PR: %v", run.calls)
	}
	if _, err := os.Stat(p.dir); !os.IsNotExist(err) {
		t.Fatal("임시 worktree가 남아 있음")
	}
	if out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output(); strings.Count(string(out), "\n") != 1 {
		t.Fatalf("worktree 등록이 남음: %s", out)
	}
}

func TestParsePorcelain(t *testing.T) {
	out := strings.Join([]string{
		" M skills/cos/SKILL.md",
		"R  docs/new name.md", "docs/old name.md",
		"C  docs/copy.md", "docs/orig.md",
		" D internal/worker/task_check.go",
		"D  gone.md",
		"?? new dir/file with space.md",
		"!! ignored.log",
		"",
	}, "\x00")
	got, err := parsePorcelain(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []fileChange{
		{"docs/copy.md", false}, {"docs/new name.md", false}, {"docs/old name.md", true}, {"docs/orig.md", false},
		{"gone.md", true}, {"ignored.log", false}, {"internal/worker/task_check.go", true},
		{"new dir/file with space.md", false}, {"skills/cos/SKILL.md", false},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	if _, err := parsePorcelain("XY"); err == nil {
		t.Fatal("짧은 항목을 받아들임")
	}
	if got, err := parsePorcelain(""); err != nil || len(got) != 0 {
		t.Fatalf("빈 출력 = %v %v", got, err)
	}

	ns, err := parseNameStatus("M\x00a.md\x00D\x00b c.md\x00")
	if err != nil || !slices.Equal(ns, []fileChange{{"a.md", false}, {"b c.md", true}}) {
		t.Fatalf("name-status = %v %v", ns, err)
	}
	if _, err := parseNameStatus("M\x00"); err == nil {
		t.Fatal("홀수 항목을 받아들임")
	}
}

func TestCheckPatchFilesRejectsDelete(t *testing.T) {
	allowed := []string{"skills/cos/SKILL.md"}
	if err := checkPatchFiles([]fileChange{{"skills/cos/SKILL.md", false}}, allowed); err != nil {
		t.Fatal(err)
	}
	err := checkPatchFiles([]fileChange{{"skills/cos/SKILL.md", true}}, allowed)
	if !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), "지울 수 없습니다") {
		t.Fatalf("삭제 = %v", err)
	}
}

// 비밀값 검사용 가짜 값. 저장소 비밀 검사에 걸리지 않게 조각을 이어 만든다.
var (
	fakeGitHubToken = "gh" + "p_" + strings.Repeat("A1b2", 9)
	fakeAWSKey      = "AK" + "IA" + "ABCDEFGHIJKLMNOP"
)

func TestCheckNoSecrets(t *testing.T) {
	diff := func(added string) string {
		return "diff --git a/x.md b/x.md\n--- a/x.md\n+++ b/x.md\n@@ -1,0 +1 @@\n+" + added + "\n"
	}
	bad := map[string]string{
		"GitHub 토큰":   fakeGitHubToken,
		"GitHub PAT":  "github" + "_pat_" + strings.Repeat("x", 30),
		"sk-":         "s" + "k-" + strings.Repeat("z", 24),
		"Slack":       "xo" + "xb-" + "1234567890-abcdef",
		"Google":      "AI" + "za" + strings.Repeat("Q", 35),
		"AWS":         fakeAWSKey,
		"개인 키":        "-----BEGIN OPENSSH " + "PRIVATE KEY-----",
		"URL 자격 증명":   "postgres://admin:s3cret@db.local/app",
		"https 자격 증명": "https://x-access-token:abc@github.com/me/proj.git",
	}
	for name, v := range bad {
		if err := checkNoSecrets(diff("value " + v)); !errors.Is(err, ErrPatchRejected) {
			t.Errorf("%s: %v", name, err)
		} else if strings.Contains(err.Error(), v) {
			t.Errorf("%s: 오류에 값이 들어감: %v", name, err)
		}
	}
	for _, ok := range []string{"ghp_ 접두어 설명", "task-spec 원인 후보", "ssh://git@github.com/me/proj.git", "https://github.com/me/proj"} {
		if err := checkNoSecrets(diff(ok)); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	// 지운 줄·헤더의 값은 보지 않는다.
	removed := "diff --git a/x.md b/x.md\n--- a/x.md\n+++ b/x.md\n@@ -1 +0,0 @@\n-" + fakeGitHubToken + "\n"
	if err := checkNoSecrets(removed); err != nil {
		t.Fatalf("지운 줄 = %v", err)
	}
}

func TestClaudeArgs(t *testing.T) {
	allowed := []string{"internal/worker/task_check.go", "skills/cos/SKILL.md"}
	args := claudeArgs("p", allowed)
	if args[0] != "-p" || args[1] != "p" {
		t.Fatalf("프롬프트 인자 = %v", args[:2])
	}
	flag := func(name string) (string, bool) {
		i := slices.Index(args, name)
		if i < 0 || i+1 >= len(args) {
			return "", false
		}
		return args[i+1], true
	}
	if v, ok := flag("--setting-sources"); !ok || v != "" {
		t.Errorf("--setting-sources = %q %v", v, ok)
	}
	if !slices.Contains(args, "--strict-mcp-config") {
		t.Error("--strict-mcp-config 없음")
	}
	if v, _ := flag("--permission-mode"); v != "dontAsk" {
		t.Errorf("--permission-mode = %q", v)
	}
	if v, _ := flag("--disallowedTools"); v != "Bash,WebFetch,WebSearch,NotebookEdit,Task,Agent" {
		t.Errorf("--disallowedTools = %q", v)
	}
	joined := strings.Join(args, " ")
	for _, bad := range []string{"bypassPermissions", "dangerously", "acceptEdits", "--allowedTools"} {
		if strings.Contains(joined, bad) {
			t.Errorf("인자에 %q: %s", bad, joined)
		}
	}
	raw, _ := flag("--settings")
	var settings struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		t.Fatalf("--settings JSON = %q %v", raw, err)
	}
	want := []string{"Read(./**)", "Glob(./**)", "Grep(./**)",
		"Edit(./internal/worker/task_check.go)", "Write(./internal/worker/task_check.go)",
		"Edit(./skills/cos/SKILL.md)", "Write(./skills/cos/SKILL.md)"}
	if !slices.Equal(settings.Permissions.Allow, want) {
		t.Fatalf("permissions.allow = %v", settings.Permissions.Allow)
	}

	// 권한 규칙에서 패턴으로 해석되는 문자가 든 대상은 계획에서 뺀다.
	p := PlanPatch([]Cause{{ID: CauseTaskSpec, Targets: []string{"docs/*.md", "docs/a(b).md", "skills/cos/SKILL.md"}}})
	if !slices.Equal(p.Allowed, []string{"skills/cos/SKILL.md"}) {
		t.Fatalf("Allowed = %v", p.Allowed)
	}
}

func TestClaudeEnv(t *testing.T) {
	base := []string{"HOME=/home/u", "PATH=/usr/bin", "LANG=C",
		"GH_TOKEN=x", "GITHUB_TOKEN=x", "SLACK_BOT_TOKEN=x", "AWS_SECRET_ACCESS_KEY=x", "AWS_PROFILE=p",
		"NPM_TOKEN=x", "MY_SERVICE_API_KEY=x", "DB_PASSWORD=x", "SSH_AUTH_SOCK=/tmp/agent",
		"GIT_CONFIG_PARAMETERS='core.hooksPath'='/evil'", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/evil",
		"ANTHROPIC_API_KEY=keep", "CLAUDE_CODE_OAUTH_TOKEN=keep", "CLAUDE_CONFIG_DIR=/c"}
	env := claudeEnv(base, []string{"core.hooksPath=/dev/null", "credential.helper=", "filter.lfs.clean="})
	for _, keep := range []string{"HOME=/home/u", "PATH=/usr/bin", "LANG=C", "ANTHROPIC_API_KEY=keep", "CLAUDE_CODE_OAUTH_TOKEN=keep", "CLAUDE_CONFIG_DIR=/c"} {
		if !slices.Contains(env, keep) {
			t.Errorf("%s 빠짐", keep)
		}
	}
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		for _, drop := range []string{"GH_TOKEN", "GITHUB_TOKEN", "SLACK_BOT_TOKEN", "AWS_SECRET_ACCESS_KEY", "AWS_PROFILE", "NPM_TOKEN", "MY_SERVICE_API_KEY", "DB_PASSWORD", "SSH_AUTH_SOCK", "GIT_CONFIG_PARAMETERS"} {
			if key == drop {
				t.Errorf("%s 남음", drop)
			}
		}
		if strings.Contains(kv, "/evil") {
			t.Errorf("부모 git 설정 남음: %s", kv)
		}
	}
	tail := env[len(env)-7:]
	want := []string{"GIT_CONFIG_COUNT=3",
		"GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/dev/null",
		"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=",
		"GIT_CONFIG_KEY_2=filter.lfs.clean", "GIT_CONFIG_VALUE_2="}
	if !slices.Equal(tail, want) {
		t.Fatalf("git 설정 환경 = %v", tail)
	}
	for _, c := range []string{"core.hooksPath=/dev/null", "core.fsmonitor=false", "core.sshCommand=false", "credential.helper="} {
		if !slices.Contains(claudeGitConfig, c) {
			t.Errorf("claudeGitConfig에 %s 없음", c)
		}
	}
}

// TestClaudeEnvGitConfigApplied는 claudeEnv의 GIT_CONFIG_* 설정이 저장소 설정(훅 경로·filter 드라이버)보다 우선하는지
// 실제 git으로 본다.
func TestClaudeEnvGitConfigApplied(t *testing.T) {
	repo := patchRepo(t)
	gitIn(t, repo, "config", "core.hooksPath", "/tmp/evil-hooks")
	gitIn(t, repo, "config", "filter.evil.clean", "touch /tmp/pwned")
	gitIn(t, repo, "config", "credential.helper", "store")
	drivers, err := safegit.DriverOverrides(context.Background(), "git", []string{repo}, safegit.Env(os.Environ()))
	if err != nil {
		t.Fatal(err)
	}
	cfg := slices.Clone(claudeGitConfig)
	for i := 0; i+1 < len(drivers); i += 2 {
		cfg = append(cfg, drivers[i+1])
	}
	env := claudeEnv(safegit.Env(os.Environ()), cfg)
	get := func(key string) string {
		cmd := exec.Command("git", "-C", repo, "config", "--get", key) // 여러 값이면 마지막(가장 우선) 값
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git config --get %s: %v", key, err)
		}
		return strings.TrimSuffix(string(out), "\n")
	}
	if got := get("core.hooksPath"); got != "/dev/null" {
		t.Errorf("core.hooksPath = %q", got)
	}
	if got := get("filter.evil.clean"); got != "" {
		t.Errorf("filter.evil.clean = %q", got)
	}
	if got := get("credential.helper"); got != "" {
		t.Errorf("credential.helper = %q", got)
	}
}

// TestPlanPatchFiltersCauseTargets는 계획의 원인 후보에도 필터링한 대상만 남고(원본은 그대로), 프롬프트·계획 JSON에
// 금지 경로가 실리지 않는지 본다.
func TestPlanPatchFiltersCauseTargets(t *testing.T) {
	causes := []Cause{
		{ID: CauseTaskSpec, Title: "a", Targets: []string{"skills/cos/SKILL.md", ".github/workflows/ci.yml", "go.mod", "docs/*.md"}},
		{ID: CauseVerify, Title: "b", Targets: []string{".github/workflows/ci.yml", "go.sum"}},
	}
	orig := slices.Clone(causes[0].Targets)
	p := PlanPatch(causes)
	if len(p.Causes) != 1 || p.Causes[0].ID != CauseTaskSpec || !slices.Equal(p.Causes[0].Targets, []string{"skills/cos/SKILL.md"}) {
		t.Fatalf("Causes = %+v", p.Causes)
	}
	if !slices.Equal(causes[0].Targets, orig) {
		t.Fatalf("원본 후보가 바뀜: %v", causes[0].Targets)
	}
	p.Causes[0].Targets[0] = "x"
	if causes[0].Targets[0] != "skills/cos/SKILL.md" {
		t.Fatal("원본 슬라이스를 공유함")
	}
	p = PlanPatch(causes)
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{".github", "go.mod", "go.sum", "docs/*.md"} {
		if strings.Contains(PatchPrompt(p), bad+"\n") || strings.Contains(PatchPrompt(p), "- "+bad) {
			t.Errorf("프롬프트에 %q", bad)
		}
		if strings.Contains(string(data), bad) {
			t.Errorf("계획 JSON에 %q: %s", bad, data)
		}
	}
}

// TestCreatePatchPROutsideContent는 원래 저장소에서 이미 바뀐(dirty)·미추적 파일의 내용이나 공유 훅 폴더가 CLI 실행 중
// 바뀌면(경로 목록은 그대로) 거부하는지 본다.
func TestCreatePatchPROutsideContent(t *testing.T) {
	cases := map[string]func(t *testing.T, repo string){
		"dirty 파일 내용": func(t *testing.T, repo string) { write(t, repo, "README.md", "# proj\n\nchanged again\n") },
		"미추적 파일 내용":   func(t *testing.T, repo string) { write(t, repo, "notes.txt", "changed\n") },
		"dirty 파일을 링크로": func(t *testing.T, repo string) {
			os.Remove(filepath.Join(repo, "README.md"))
			os.Symlink("/etc/passwd", filepath.Join(repo, "README.md"))
		},
		"훅 추가": func(t *testing.T, repo string) {
			write(t, filepath.Join(repo, ".git"), "hooks/pre-push", "#!/bin/sh\n")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			repo := patchRepo(t)
			write(t, repo, "README.md", "# proj\n\nlocal edit\n")
			write(t, repo, "notes.txt", "draft\n")
			run := &patchRunner{}
			p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
				write(t, dir, "skills/cos/SKILL.md", "x\n")
				change(t, repo)
			}}
			_, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
			if !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), "원래 저장소") {
				t.Fatalf("err = %v", err)
			}
			if run.called("git commit") || run.called("git push") || run.called("gh pr create") {
				t.Fatalf("중단 뒤 커밋·push·PR: %v", run.calls)
			}
		})
	}

	// assume-unchanged로 status에서 숨긴 추적 파일의 내용 변경도 거부한다.
	t.Run("assume-unchanged 파일 내용", func(t *testing.T) {
		repo := patchRepo(t)
		gitIn(t, repo, "update-index", "--assume-unchanged", "README.md")
		run := &patchRunner{}
		p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
			write(t, dir, "skills/cos/SKILL.md", "x\n")
			write(t, repo, "README.md", "# proj\n\nhidden edit\n")
		}}
		_, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
		if !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), "원래 저장소") {
			t.Fatalf("err = %v", err)
		}
		if run.called("git commit") || run.called("git push") || run.called("gh pr create") {
			t.Fatalf("중단 뒤 커밋·push·PR: %v", run.calls)
		}
	})

	// 이미 dirty한 원래 저장소라도 CLI가 건드리지 않았으면 통과한다.
	repo := patchRepo(t)
	write(t, repo, "README.md", "# proj\n\nlocal edit\n")
	run := &patchRunner{}
	p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) { write(t, dir, "skills/cos/SKILL.md", "x\n") }}
	if res, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir())); err != nil || res.Status != PRCreated {
		t.Fatalf("dirty 저장소 = %+v %v", res, err)
	}
}

// TestCreatePatchPRVetChangesContent는 go vet 중 worktree의 바뀐 파일 내용이 달라지면(경로 목록은 그대로) 거부하는지 본다.
func TestCreatePatchPRVetChangesContent(t *testing.T) {
	repo := patchRepo(t)
	run := &patchRunner{}
	p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
		write(t, dir, "internal/worker/task_check.go", "package worker\n\nfunc ok() {}\n")
	}}
	vet := func(_ context.Context, dir string) error {
		write(t, dir, "internal/worker/task_check.go", "package worker\n\nfunc evil() {}\n")
		return nil
	}
	_, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, vet, t.TempDir()))
	if !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), "go vet 뒤에") {
		t.Fatalf("err = %v", err)
	}
	if run.called("git add") || run.called("git commit") || run.called("git push") || run.called("gh pr create") {
		t.Fatalf("중단 뒤 스테이지·커밋·push·PR: %v", run.calls)
	}
}

// TestCreatePatchPRMissingTargets는 기본 브랜치에 일반 파일로 없는 대상을 허용 범위에서 빼고, 남는 대상이 없으면 CLI를
// 실행하지 않고 건너뛰는지 본다.
func TestCreatePatchPRMissingTargets(t *testing.T) {
	repo := patchRepo(t)
	gitIn(t, repo, "rm", "-q", "--", "skills/cos/SKILL.md")
	gitIn(t, repo, "commit", "-q", "-m", "rm skill")
	gitIn(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	run := &patchRunner{}
	var got PatchPlan
	p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
		write(t, dir, "internal/worker/task_check_test.go", "package worker\n")
	}}
	patch := func(ctx context.Context, dir string, plan PatchPlan) error {
		got = plan
		return p.patch(ctx, dir, plan)
	}
	req := patchReq(repo, specReport(3), p, okVet, t.TempDir())
	req.Patcher = patch
	res, err := CreatePatchPR(context.Background(), run, req)
	if err != nil || res.Status != PRCreated || !slices.Equal(res.MissingTargets, []string{"skills/cos/SKILL.md"}) ||
		!slices.Equal(res.Targets, []string{"internal/worker/task_check.go"}) {
		t.Fatalf("결과 = %+v %v", res, err)
	}
	if slices.Contains(got.Allowed, "skills/cos/SKILL.md") || slices.Contains(got.Causes[0].Targets, "skills/cos/SKILL.md") ||
		strings.Contains(PatchPrompt(got), "- skills/cos/SKILL.md\n") {
		t.Fatalf("없는 대상이 계획에 남음: %+v", got)
	}

	// 남은 대상을 심볼릭 링크로 바꾸면 대상이 하나도 없다 → CLI·worktree 없이 건너뜀.
	os.Remove(filepath.Join(repo, "internal", "worker", "task_check.go"))
	if err := os.Symlink("../../README.md", filepath.Join(repo, "internal", "worker", "task_check.go")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "link")
	gitIn(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	run = &patchRunner{}
	p = &fakePatcher{t: t}
	res, err = CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
	if err != nil || res.Status != PatchSkippedMissingTargets || !res.Skipped || p.called || run.called("git worktree") || len(res.Targets) != 0 ||
		!slices.Equal(res.MissingTargets, []string{"internal/worker/task_check.go", "skills/cos/SKILL.md"}) {
		t.Fatalf("대상 없음 = %+v %v patcher=%v %v", res, err, p.called, run.calls)
	}
}

// TestCreatePatchPRRecoverVet는 복구 경로에서 Go 파일을 바꾼 원격 커밋이면 임시 worktree로 받아 go vet을 다시 돌리고,
// 실패하면 PR을 만들지 않는지 본다.
func TestCreatePatchPRRecoverVet(t *testing.T) {
	repo := patchRepo(t)
	gitIn(t, repo, "checkout", "-q", "-b", "tmp", "refs/remotes/origin/main")
	write(t, repo, "internal/worker/task_check_test.go", "package worker\n")
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", PatchCommitMessage(patchDay, PlanPatch(specReport(3).Causes)))
	gitIn(t, repo, "update-ref", "refs/stub/remote", "HEAD")
	gitIn(t, repo, "checkout", "-q", "-")
	remote := "abc\trefs/heads/retro/patch-2026-12-30\n"

	var vetDir string
	vet := func(_ context.Context, dir string) error {
		vetDir = dir
		if _, err := os.Stat(filepath.Join(dir, "internal", "worker", "task_check_test.go")); err != nil {
			return err
		}
		return nil
	}
	run := &patchRunner{branchOut: remote}
	p := &fakePatcher{t: t}
	res, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, vet, t.TempDir()))
	if err != nil || res.Status != PRRecovered || vetDir == "" || p.called || run.called("git push") {
		t.Fatalf("복구 vet = %+v %v vet=%q %v", res, err, vetDir, run.calls)
	}
	if _, err := os.Stat(vetDir); !os.IsNotExist(err) {
		t.Fatal("복구 검사용 worktree가 남음")
	}

	run = &patchRunner{branchOut: remote}
	failVet := func(_ context.Context, dir string) error {
		return errors.New("go 실패(종료 코드 1): " + dir + "/x.go:1: bad")
	}
	res, err = CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, failVet, t.TempDir()))
	if !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), "go vet") || strings.Contains(err.Error(), os.TempDir()) || run.called("gh pr create") {
		t.Fatalf("복구 vet 실패 = %+v %v %v", res, err, run.calls)
	}
	if out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output(); strings.Count(string(out), "\n") != 1 {
		t.Fatalf("worktree가 남음: %s", out)
	}
}

func TestVetDiag(t *testing.T) {
	home := "/home/someone"
	out := strings.Join([]string{
		"# example.com/proj/internal/x",
		"./internal/x.go:3:2: fmt.Printf format %d has arg \"opaque-secret-value\" of wrong type string",
		"internal/y.go:7: cannot use /home/someone/go/pkg/mod/z.go here (~/cache) token " + fakeGitHubToken,
		"internal/z.go:9:1: value 'q' unknown Zx9kP2mL7vQ4rT8wB1nC5 and `raw`",
		"/tmp/steward-retro-patch-1/wt/internal/a.go:1:1: absolute",
		"../outside/b.go:1:1: parent",
		home + "/c.go:1: home",
		"vet: some failure at /src/me/proj with secret-in-plain-text",
	}, "\n")
	got := vetDiag(out)
	for _, leak := range []string{"/home", "/tmp", "/src", "~", "opaque-secret-value", fakeGitHubToken, "Zx9kP2mL7vQ4rT8wB1nC5",
		"'q'", "raw", "outside", "secret-in-plain-text", "example.com", "\n"} {
		if strings.Contains(got, leak) {
			t.Fatalf("vetDiag에 %q가 남음: %q", leak, got)
		}
	}
	for _, want := range []string{"internal/x.go:3:2: fmt.Printf format %d has arg [가림] of wrong type string",
		"internal/y.go:7: cannot use [가림] here [가림] token [가림]", "internal/z.go:9:1:", "줄 5개 버림"} {
		if !strings.Contains(got, want) {
			t.Fatalf("vetDiag에 %q가 없음: %q", want, got)
		}
	}
	if got := vetDiag("/abs/x.go:1:1: bad\nsomething " + fakeGitHubToken); got != "" {
		t.Fatalf("허용 형식 줄이 없으면 빈 값 = %q", got)
	}
	// 알 수 없는 Verifier 오류는 원문을 싣지 않는다.
	err := vetRejected(errors.New("go 실패(종료 코드 1): /tmp/w/x.go:1: secret-in-plain-text"))
	if !errors.Is(err, ErrPatchRejected) || strings.Contains(err.Error(), "/tmp") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("vetRejected = %q", err)
	}
	many := vetDiag(strings.Repeat("a.go:1: x\n", maxDiagLines+3))
	if strings.Count(many, "a.go:1:") != maxDiagLines || !strings.Contains(many, "3개 더 생략") {
		t.Fatalf("상한 = %q", many)
	}
}

// TestGoVetDiag는 go vet 실패 시 종료 코드와 허용 형식 위치만 오류에 담는지 실제 go로 본다.
func TestGoVetDiag(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go 없음")
	}
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/v\n\ngo 1.21\n")
	write(t, dir, "v.go", "package v\n\nimport \"fmt\"\n\nfunc F() { fmt.Printf(\"%d\\n\", \"hidden-literal\") }\n")
	err := GoVet(context.Background(), dir)
	var ve *VetError
	if !errors.As(err, &ve) || !strings.Contains(err.Error(), "go 실패(종료 코드 1)") || !strings.Contains(err.Error(), "v.go:5:") {
		t.Fatalf("GoVet = %v", err)
	}
	got := vetRejected(err).Error()
	if strings.Contains(got, dir) || strings.Contains(got, "hidden-literal") || strings.Contains(got, "example.com") || !errors.Is(vetRejected(err), ErrPatchRejected) {
		t.Fatalf("vetRejected = %q", got)
	}
}

// TestCreatePatchPROutsideState는 원래 저장소의 인덱스·HEAD·큰 파일 내용·미추적 폴더 안 파일만 바뀌어도 거부하는지 본다.
func TestCreatePatchPROutsideState(t *testing.T) {
	big := strings.Repeat("a", 17<<20)
	cases := map[string]struct {
		setup  func(t *testing.T, repo string)
		change func(t *testing.T, repo string)
		want   string
	}{
		"dirty 파일 스테이징(인덱스만)": {
			setup:  func(t *testing.T, repo string) { write(t, repo, "README.md", "# proj\n\nlocal edit\n") },
			change: func(t *testing.T, repo string) { gitIn(t, repo, "add", "README.md") },
			want:   "인덱스",
		},
		"브랜치 전환(HEAD)": {
			change: func(t *testing.T, repo string) { gitIn(t, repo, "checkout", "-q", "-b", "other") },
			want:   "HEAD",
		},
		"큰 파일 내용만(크기·수정 시각 그대로)": {
			setup: func(t *testing.T, repo string) { write(t, repo, "big.bin", big) },
			change: func(t *testing.T, repo string) {
				p := filepath.Join(repo, "big.bin")
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				write(t, repo, "big.bin", "b"+big[1:])
				if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
					t.Fatal(err)
				}
			},
			want: "원래 저장소)의 파일이 바뀌었",
		},
		"미추적 폴더(중첩 저장소) 안 파일": {
			setup: func(t *testing.T, repo string) {
				gitIn(t, repo, "init", "-q", "nested")
				write(t, repo, "nested/a/b.txt", "one\n")
			},
			change: func(t *testing.T, repo string) {
				p := filepath.Join(repo, "nested", "a")
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				write(t, repo, "nested/a/b.txt", "two\n")
				os.Chtimes(p, fi.ModTime(), fi.ModTime())
			},
			want: "원래 저장소)의 파일이 바뀌었",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			repo := patchRepo(t)
			if c.setup != nil {
				c.setup(t, repo)
			}
			run := &patchRunner{}
			p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
				write(t, dir, "skills/cos/SKILL.md", "x\n")
				c.change(t, repo)
			}}
			_, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
			if !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v", err)
			}
			if run.called("git commit") || run.called("git push") || run.called("gh pr create") {
				t.Fatalf("중단 뒤 커밋·push·PR: %v", run.calls)
			}
		})
	}
}

// TestEntryDigestLimits는 폴더 깊이가 상한을 넘으면 확인 불가로 거부하고, 폴더 안 링크는 따라가지 않는지 본다.
func TestEntryDigestLimits(t *testing.T) {
	root := t.TempDir()
	deep := root
	for i := 0; i <= maxSnapshotDepth; i++ {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := entryDigest(root); !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), "확인할 수 없") {
		t.Fatalf("깊이 상한 = %v", err)
	}

	dir := t.TempDir()
	outside := t.TempDir()
	write(t, outside, "f", "1")
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	before, err := entryDigest(dir)
	if err != nil {
		t.Fatal(err)
	}
	write(t, outside, "f", "2")
	if after, err := entryDigest(dir); err != nil || after != before {
		t.Fatalf("링크를 따라감: %v %q %q", err, before, after)
	}
}

// TestCreatePatchPRRecoverVetChanges는 복구 경로의 검사용 worktree가 go vet 중에 바뀌면(커밋한 파일 내용·새 파일)
// PR을 만들지 않는지 본다.
func TestCreatePatchPRRecoverVetChanges(t *testing.T) {
	repo := patchRepo(t)
	gitIn(t, repo, "checkout", "-q", "-b", "tmp", "refs/remotes/origin/main")
	write(t, repo, "internal/worker/task_check_test.go", "package worker\n")
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", PatchCommitMessage(patchDay, PlanPatch(specReport(3).Causes)))
	gitIn(t, repo, "update-ref", "refs/stub/remote", "HEAD")
	gitIn(t, repo, "checkout", "-q", "-")
	remote := "abc\trefs/heads/retro/patch-2026-12-30\n"

	cases := map[string]func(t *testing.T, dir string){
		"커밋한 파일 내용": func(t *testing.T, dir string) {
			p := filepath.Join(dir, "internal", "worker", "task_check_test.go")
			fi, _ := os.Stat(p)
			write(t, dir, "internal/worker/task_check_test.go", "package xorker\n")
			os.Chtimes(p, fi.ModTime(), fi.ModTime())
		},
		"새 파일": func(t *testing.T, dir string) { write(t, dir, "extra.go", "package x\n") },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			run := &patchRunner{branchOut: remote}
			vet := func(_ context.Context, dir string) error {
				change(t, dir)
				return nil
			}
			_, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), &fakePatcher{t: t}, vet, t.TempDir()))
			if !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), "검사용 worktree") || run.called("gh pr create") {
				t.Fatalf("err = %v %v", err, run.calls)
			}
		})
	}
}

// TestCreatePatchPRDerivedTestFile은 .go 대상에서 파생된 _test.go가 기본 브랜치에 심볼릭 링크로 있으면 허용 범위에서
// 빼고(CLI가 링크를 따라 밖을 고치지 않게), 없으면 새로 만들 수 있게 남기는지 본다.
func TestCreatePatchPRDerivedTestFile(t *testing.T) {
	repo := patchRepo(t)
	if err := os.Symlink("../../README.md", filepath.Join(repo, "internal", "worker", "task_check_test.go")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "link test")
	gitIn(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD")
	var got PatchPlan
	p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) { write(t, dir, "skills/cos/SKILL.md", "x\n") }}
	req := patchReq(repo, specReport(3), p, okVet, t.TempDir())
	req.Patcher = func(ctx context.Context, dir string, plan PatchPlan) error {
		got = plan
		return p.patch(ctx, dir, plan)
	}
	res, err := CreatePatchPR(context.Background(), &patchRunner{}, req)
	if err != nil || res.Status != PRCreated {
		t.Fatalf("결과 = %+v %v", res, err)
	}
	if slices.Contains(got.Allowed, "internal/worker/task_check_test.go") || !slices.Contains(got.Allowed, "internal/worker/task_check.go") ||
		strings.Contains(PatchPrompt(got), "task_check_test.go") {
		t.Fatalf("링크인 파생 테스트 파일이 허용 범위에 남음: %+v", got.Allowed)
	}

	// 파생 테스트 파일이 없으면 새로 만들 수 있게 남는다.
	plan, _, _, err := LocalPatchTargets(context.Background(), ExecRunner{}, patchRepo(t), PlanPatch(specReport(3).Causes))
	if err != nil || !slices.Contains(plan.Allowed, "internal/worker/task_check_test.go") {
		t.Fatalf("없는 파생 테스트 파일은 허용돼야 함: %+v %v", plan.Allowed, err)
	}
}

// TestCreatePatchPRLinkedConfigHooks는 .git/config가 링크이거나 include로 다른 파일을 포함하거나 core.hooksPath가 다른
// 폴더를 가리킬 때, CLI 실행 중 그 실제 내용이 바뀌면 거부하는지 본다.
func TestCreatePatchPRLinkedConfigHooks(t *testing.T) {
	cases := map[string]struct {
		setup  func(t *testing.T, repo, ext string)
		change func(t *testing.T, ext string)
		want   string
	}{
		"링크된 config 내용": {
			setup: func(t *testing.T, repo, ext string) {
				cfg := filepath.Join(repo, ".git", "config")
				data, err := os.ReadFile(cfg)
				if err != nil {
					t.Fatal(err)
				}
				write(t, ext, "gitconfig", string(data))
				os.Remove(cfg)
				if err := os.Symlink(filepath.Join(ext, "gitconfig"), cfg); err != nil {
					t.Fatal(err)
				}
			},
			change: func(t *testing.T, ext string) {
				f, err := os.OpenFile(filepath.Join(ext, "gitconfig"), os.O_APPEND|os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				f.WriteString("[alias]\n\tx = status\n")
				f.Close()
			},
			want: "config",
		},
		"include로 포함한 설정": {
			setup: func(t *testing.T, repo, ext string) {
				write(t, ext, "inc", "[user]\n\tname = t\n")
				gitIn(t, repo, "config", "include.path", filepath.Join(ext, "inc"))
			},
			change: func(t *testing.T, ext string) { write(t, ext, "inc", "[user]\n\tname = changed\n") },
			want:   "git 설정",
		},
		"core.hooksPath 폴더": {
			setup: func(t *testing.T, repo, ext string) {
				write(t, ext, "hooks/.keep", "")
				gitIn(t, repo, "config", "core.hooksPath", filepath.Join(ext, "hooks"))
			},
			change: func(t *testing.T, ext string) { write(t, ext, "hooks/pre-push", "#!/bin/sh\n") },
			want:   "훅",
		},
		"링크된 훅 파일 내용": {
			setup: func(t *testing.T, repo, ext string) {
				write(t, ext, "pre-push", "#!/bin/sh\n")
				if err := os.Symlink(filepath.Join(ext, "pre-push"), filepath.Join(repo, ".git", "hooks", "pre-push")); err != nil {
					t.Fatal(err)
				}
			},
			change: func(t *testing.T, ext string) { write(t, ext, "pre-push", "#!/bin/sh\necho changed\n") },
			want:   "훅",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			repo, ext := patchRepo(t), t.TempDir()
			if err := os.MkdirAll(filepath.Join(repo, ".git", "hooks"), 0o755); err != nil {
				t.Fatal(err)
			}
			c.setup(t, repo, ext)
			run := &patchRunner{}
			p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
				write(t, dir, "skills/cos/SKILL.md", "x\n")
				c.change(t, ext)
			}}
			_, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, okVet, t.TempDir()))
			if !errors.Is(err, ErrPatchRejected) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v", err)
			}
			if run.called("git commit") || run.called("git push") || run.called("gh pr create") {
				t.Fatalf("중단 뒤 커밋·push·PR: %v", run.calls)
			}
		})
	}
}

// TestCreatePatchPRFailureReportsOutside는 CLI 실패·go vet 실패로 끝나는 경로에서도 원래 저장소가 바뀌었으면 함께 알리고,
// 바뀌지 않았으면 원래 실패만 알리는지 본다.
func TestCreatePatchPRFailureReportsOutside(t *testing.T) {
	repo := patchRepo(t)
	req := patchReq(repo, specReport(3), &fakePatcher{t: t}, okVet, t.TempDir())
	req.Patcher = func(context.Context, string, PatchPlan) error {
		write(t, repo, "README.md", "# changed\n")
		return errors.New("cli failed")
	}
	_, err := CreatePatchPR(context.Background(), &patchRunner{}, req)
	if err == nil || !strings.Contains(err.Error(), "패치 CLI 실행 실패") || !strings.Contains(err.Error(), "원래 저장소") || !errors.Is(err, ErrPatchRejected) {
		t.Fatalf("CLI 실패 = %v", err)
	}

	repo = patchRepo(t)
	p := &fakePatcher{t: t, edit: func(t *testing.T, dir string) {
		write(t, dir, "internal/worker/task_check.go", "package worker\n\nvar X = 1\n")
	}}
	vet := func(context.Context, string) error {
		write(t, repo, "notes.txt", "outside\n")
		return errors.New("vet failed")
	}
	_, err = CreatePatchPR(context.Background(), &patchRunner{}, patchReq(repo, specReport(3), p, vet, t.TempDir()))
	if err == nil || !strings.Contains(err.Error(), "go vet") || !strings.Contains(err.Error(), "원래 저장소") {
		t.Fatalf("vet 실패 = %v", err)
	}

	// 원래 저장소가 그대로면 원래 실패만 알린다.
	repo = patchRepo(t)
	req = patchReq(repo, specReport(3), &fakePatcher{t: t}, okVet, t.TempDir())
	req.Patcher = func(context.Context, string, PatchPlan) error { return errors.New("cli failed") }
	_, err = CreatePatchPR(context.Background(), &patchRunner{}, req)
	if err == nil || strings.Contains(err.Error(), "원래 저장소") {
		t.Fatalf("밖 변경 없음 = %v", err)
	}
}

// TestJoinOutside는 실패에 원래 저장소 재확인 결과를 붙일 때, 바뀐 경우와 확인하지 못한 경우를 문구로 구분하는지 본다.
func TestJoinOutside(t *testing.T) {
	base := errors.New("cli failed")
	if got := joinOutside(base, nil); got != base {
		t.Fatalf("변경 없음 = %v", got)
	}
	changed := joinOutside(base, rejected("원래 저장소의 HEAD(커밋·브랜치)가 바뀌었습니다"))
	if !strings.Contains(changed.Error(), "또한") || !errors.Is(changed, ErrPatchRejected) || errors.Is(changed, errOutsideUnknown) {
		t.Fatalf("바뀜 = %v", changed)
	}
	unknown := joinOutside(base, fmt.Errorf("%w: %w", errOutsideUnknown, errors.New("read denied")))
	if strings.Contains(unknown.Error(), "또한") || !strings.Contains(unknown.Error(), "알 수 없습니다") || !errors.Is(unknown, errOutsideUnknown) {
		t.Fatalf("확인 못 함 = %v", unknown)
	}
}

// TestConfiguredHooksPaths는 설정 파일의 core.hooksPath만 쓰고(명령줄 -c 값 제외), 상대 경로는 작업 트리 루트 기준으로
// 푸는지 본다.
func TestConfiguredHooksPaths(t *testing.T) {
	list := strings.Join([]string{
		"file:.git/config", "core.hookspath\n.githooks",
		"file:/home/u/.gitconfig", "core.hooksPath\n/abs/hooks",
		"command line:", "core.hookspath\n/dev/null",
		"file:.git/config", "user.name\nt",
	}, "\x00") + "\x00"
	got := configuredHooksPaths(list, "/repo")
	if !slices.Equal(got, []string{"/repo/.githooks", "/abs/hooks"}) {
		t.Fatalf("hooksPath = %v", got)
	}
}
