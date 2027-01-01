package retro

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/config"
)

// secretValue는 설정 값에 넣는 표식이다. 사유·오류 문구에 나오면 값이 새는 것이다.
const secretValue = "VALUE-MUST-NOT-LEAK"

// TestRemoteConfigKey는 원격 인증·전송 설정 키만 고르고 URL 하위 섹션을 <url>로 바꾸는지 본다.
func TestRemoteConfigKey(t *testing.T) {
	cases := map[string]string{
		"core.sshcommand":                        "core.sshCommand",
		"core.sshCommand":                        "core.sshCommand",
		"core.askpass":                           "core.askPass",
		"credential.helper":                      "credential.helper",
		"credential.https://u:tok@Ex.com.helper": "credential.<url>.helper",
		"http.proxy":                             "http.proxy",
		"http.https://a.b/.proxy":                "http.<url>.proxy",
		"core.x.sshcommand":                      "",
		"core.bare":                              "",
		"credential.username":                    "",
		"credential.https://ex.com.username":     "",
		"http.proxyauthmethod":                   "",
		"http.https://a.b/.noproxy":              "",
		"remote.origin.proxy":                    "remote.<name>.proxy",
		"remote.my.fork.Proxy":                   "remote.<name>.proxy",
		"remote.proxy":                           "",
		"remote.origin.proxyauthmethod":          "",
		"remote.origin.url":                      "",
		"remote.origin.vcs":                      "remote.<name>.vcs",
		"remote.my.fork.VCS":                     "remote.<name>.vcs",
		"remote.vcs":                             "",
		"core":                                   "",
	}
	for key, want := range cases {
		if got := remoteConfigKey(key); got != want {
			t.Errorf("remoteConfigKey(%q) = %q, want %q", key, got, want)
		}
	}
}

// remoteConfigRepo는 전역 설정(격리된 임시 파일)에 대상 키를 모두 둔 저장소를 만든다. 전역 범위는 막지 않아야 한다.
func remoteConfigRepo(t *testing.T) string {
	t.Helper()
	repo := gitRepo(t, "git@github.com:me/proj.git")
	global := filepath.Join(t.TempDir(), "gitconfig")
	body := "[core]\n\tsshCommand = ssh-" + secretValue + "\n\taskPass = ask-" + secretValue + "\n" +
		"[credential]\n\thelper = store-" + secretValue + "\n" +
		"[credential \"https://github.com\"]\n\thelper = gh-" + secretValue + "\n" +
		"[http]\n\tproxy = http://" + secretValue + "\n" +
		"[http \"https://github.com/\"]\n\tproxy = http://" + secretValue + "\n" +
		"[remote \"origin\"]\n\tproxy = http://" + secretValue + "\n"
	if err := os.WriteFile(global, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	return repo
}

// TestRepoRemoteConfig는 격리된 임시 저장소에서 local(include 포함)·worktree 범위의 원격 인증·전송 설정만 찾고,
// 전역 범위의 같은 설정과 관계없는 키는 무시하며, 정책 사유에 키 이름·범위만 넣고 값·URL은 넣지 않는지 본다.
func TestRepoRemoteConfig(t *testing.T) {
	ctx := context.Background()
	ok := config.RetroConfig{Enabled: true, AllowedRepos: []string{"github.com/me/proj"}, MinCount: 3}

	repo := remoteConfigRepo(t)
	gitIn(t, repo, "config", "http.proxyAuthMethod", "basic")
	gitIn(t, repo, "config", "credential.username", "me")
	if found, err := RepoRemoteConfig(ctx, ExecRunner{}, repo); err != nil || len(found) != 0 {
		t.Fatalf("전역 설정만 있을 때 = %v %v", found, err)
	}
	if p, err := CheckPolicy(ctx, ExecRunner{}, ok, repo); err != nil || !p.Allowed {
		t.Fatalf("전역 설정만 있으면 통과해야 함: %+v %v", p, err)
	}

	cases := []struct {
		name  string
		setup func(t *testing.T, repo string)
		want  []string
	}{
		{"core.sshCommand", func(t *testing.T, r string) { gitIn(t, r, "config", "core.sshCommand", "ssh-"+secretValue) },
			[]string{"local core.sshCommand"}},
		{"core.askPass", func(t *testing.T, r string) { gitIn(t, r, "config", "core.askPass", "ask-"+secretValue) },
			[]string{"local core.askPass"}},
		{"credential.helper", func(t *testing.T, r string) { gitIn(t, r, "config", "credential.helper", "store-"+secretValue) },
			[]string{"local credential.helper"}},
		{"빈 credential.helper도 막음", func(t *testing.T, r string) { gitIn(t, r, "config", "credential.helper", "") },
			[]string{"local credential.helper"}},
		{"URL별 credential helper", func(t *testing.T, r string) {
			gitIn(t, r, "config", "credential.https://u:"+secretValue+"@github.com.helper", "x-"+secretValue)
		}, []string{"local credential.<url>.helper"}},
		{"http.proxy", func(t *testing.T, r string) { gitIn(t, r, "config", "http.proxy", "http://"+secretValue) },
			[]string{"local http.proxy"}},
		{"URL별 http proxy", func(t *testing.T, r string) {
			gitIn(t, r, "config", "http.https://"+secretValue+".example/.proxy", "http://"+secretValue)
		}, []string{"local http.<url>.proxy"}},
		{"원격별 remote.origin.proxy", func(t *testing.T, r string) {
			gitIn(t, r, "config", "remote.origin.proxy", "http://"+secretValue)
		}, []string{"local remote.<name>.proxy"}},
		{"worktree 범위 remote proxy", func(t *testing.T, r string) {
			gitIn(t, r, "config", "extensions.worktreeConfig", "true")
			gitIn(t, r, "config", "--worktree", "remote.origin.proxy", "http://"+secretValue)
		}, []string{"worktree remote.<name>.proxy"}},
		{"include한 파일은 local", func(t *testing.T, r string) {
			inc := filepath.Join(t.TempDir(), "inc")
			if err := os.WriteFile(inc, []byte("[core]\n\tsshCommand = ssh-"+secretValue+"\n[http]\n\tproxy = p\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			gitIn(t, r, "config", "include.path", inc)
		}, []string{"local core.sshCommand", "local http.proxy"}},
		{"worktree 범위", func(t *testing.T, r string) {
			gitIn(t, r, "config", "extensions.worktreeConfig", "true")
			gitIn(t, r, "config", "--worktree", "core.sshCommand", "ssh-"+secretValue)
		}, []string{"worktree core.sshCommand"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo := remoteConfigRepo(t)
			c.setup(t, repo)
			found, err := RepoRemoteConfig(ctx, ExecRunner{}, repo)
			if err != nil || !slices.Equal(found, c.want) {
				t.Fatalf("찾은 설정 = %v %v, want %v", found, err, c.want)
			}
			err = checkRepoRemoteConfig(ctx, ExecRunner{}, repo)
			if !errors.Is(err, ErrRepoRemoteConfig) || strings.Contains(err.Error(), secretValue) {
				t.Fatalf("재확인 오류 = %v", err)
			}
			p, err := CheckPolicy(ctx, ExecRunner{}, ok, repo)
			if err != nil || p.Allowed || len(p.Reasons) != 1 {
				t.Fatalf("막혀야 함: %+v %v", p, err)
			}
			for _, w := range c.want {
				if !strings.Contains(p.Reasons[0], w) {
					t.Errorf("사유에 %q 없음: %s", w, p.Reasons[0])
				}
			}
			for _, bad := range []string{secretValue, "github.com.helper", "example/", repo} {
				if strings.Contains(p.Reasons[0], bad) {
					t.Errorf("사유에 %q: %s", bad, p.Reasons[0])
				}
			}
		})
	}
}

// TestRepoRemoteConfigReadFailure는 설정 목록을 읽지 못하거나 해석하지 못하면 막는지(fail-closed) 본다.
func TestRepoRemoteConfigReadFailure(t *testing.T) {
	ctx := context.Background()
	for name, f := range map[string]*fakeRunner{
		"실행 실패":    {fail: map[string]error{"git config --list": errors.New("git config 실패(종료 코드 128)")}},
		"짝이 안 맞음":  {repoConfig: "local\x00"},
		"끝 NUL 없음": {repoConfig: "local\x00core.bare"},
	} {
		if _, err := RepoRemoteConfig(ctx, f, "/x"); err == nil {
			t.Errorf("%s: 오류여야 함", name)
		}
		if err := checkRepoRemoteConfig(ctx, f, "/x"); !errors.Is(err, ErrRepoRemoteConfigUnreadable) || errors.Is(err, ErrRepoRemoteConfig) ||
			!RemoteConfigBlocked(err) {
			t.Errorf("%s: 읽기 실패는 설정 발견과 구분되는 정책 차단이어야 함: %v", name, err)
		}
	}
	repo := gitRepo(t, "git@github.com:me/proj.git")
	run := &failConfigRunner{}
	p, err := CheckPolicy(ctx, run, config.RetroConfig{Enabled: true, AllowedRepos: []string{"github.com/me/proj"}}, repo)
	if err != nil || p.Allowed || len(p.Reasons) != 1 || !strings.Contains(p.Reasons[0], "확인하지 못했습니다") {
		t.Fatalf("설정 읽기 실패 = %+v %v", p, err)
	}
}

// TestRepoRemoteConfigCommandScope는 명령줄(command) 범위 설정(GIT_CONFIG_COUNT·-c)은 사용자가 정한 것이라 막지 않는지 본다.
func TestRepoRemoteConfigCommandScope(t *testing.T) {
	repo := gitRepo(t, "git@github.com:me/proj.git")
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "core.sshCommand")
	t.Setenv("GIT_CONFIG_VALUE_0", "ssh-"+secretValue)
	t.Setenv("GIT_CONFIG_KEY_1", "remote.origin.vcs")
	t.Setenv("GIT_CONFIG_VALUE_1", secretValue)
	found, err := RepoRemoteConfig(context.Background(), ExecRunner{}, repo)
	if err != nil || len(found) != 0 {
		t.Fatalf("명령줄 범위는 막지 않아야 함: %v %v", found, err)
	}
	gitIn(t, repo, "config", "remote.origin.vcs", "x")
	if found, err := RepoRemoteConfig(context.Background(), ExecRunner{}, repo); err != nil || !slices.Contains(found, "local remote.<name>.vcs") {
		t.Fatalf("저장소 범위 remote.<name>.vcs는 찾아야 함: %v %v", found, err)
	}
}

// TestVerifyOriginBrokenConfig는 재확인 시점에 저장소 설정 파일 자체가 깨졌을 때 origin 불일치(종료 1)가 아니라
// 설정 읽기 실패 정책 차단(종료 5)으로 끝나는지 본다.
func TestVerifyOriginBrokenConfig(t *testing.T) {
	ctx := context.Background()
	repo := gitRepo(t, "git@github.com:me/proj.git")
	if err := verifyOrigin(ctx, ExecRunner{}, repo, "github.com/me/proj"); err != nil {
		t.Fatalf("정상 설정은 통과해야 함: %v", err)
	}
	cfg := filepath.Join(repo, ".git", "config")
	f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("[broken\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	err = verifyOrigin(ctx, ExecRunner{}, repo, "github.com/me/proj")
	if !errors.Is(err, ErrRepoRemoteConfigUnreadable) || !RemoteConfigBlocked(err) {
		t.Fatalf("깨진 설정은 읽기 실패 정책 차단이어야 함: %v", err)
	}
}

// failConfigRunner는 config --list만 실패시키고 나머지는 실제 git으로 실행한다.
type failConfigRunner struct{}

func (failConfigRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	if name == "git" && len(args) > 1 && args[0] == "config" && args[1] == "--list" {
		return "", errors.New("git config 실패(종료 코드 128)")
	}
	return ExecRunner{}.Run(ctx, dir, name, args...)
}

// TestCreatePRRepoRemoteConfig는 개선안 PR 경로가 시작할 때 저장소 범위 원격 설정을 보면 원격에 닿지 않고,
// 임시 worktree에서 push 직전에 보면 push하지 않는지 본다.
func TestCreatePRRepoRemoteConfig(t *testing.T) {
	ctx := context.Background()
	f := &fakeRunner{origin: "git@github.com:me/proj.git", prList: "[]", repoConfig: "local\x00core.sshcommand\x00"}
	_, err := CreatePR(ctx, f, prRequest(t))
	if !errors.Is(err, ErrRepoRemoteConfig) || !strings.Contains(err.Error(), "local core.sshCommand") {
		t.Fatalf("시작 검사 = %v", err)
	}
	for _, c := range []string{"gh ", "git ls-remote --heads", "git ls-remote --symref", "git fetch", "git push"} {
		if f.has(c) {
			t.Fatalf("차단 뒤 원격 호출 %q: %v", c, f.calls)
		}
	}

	f = &fakeRunner{origin: "git@github.com:me/proj.git", prList: "[]"}
	f.beforeWrite = func(string) { f.repoConfig = "worktree\x00http.https://x/.proxy\x00" }
	_, err = CreatePR(ctx, f, prRequest(t))
	if !errors.Is(err, ErrRepoRemoteConfig) || !strings.Contains(err.Error(), "worktree http.<url>.proxy") {
		t.Fatalf("push 직전 재확인 = %v", err)
	}
	if !f.committed || f.has("git push") || f.has("gh pr create") {
		t.Fatalf("push 직전 재확인 뒤 push·PR 호출: %v", f.calls)
	}
}

// wtConfigRunner는 toplevel이 아닌 폴더(임시 worktree)에서 config --list를 부를 때만 저장소 범위 원격 설정을 보인다.
type wtConfigRunner struct {
	Runner
	toplevel string
}

func (w wtConfigRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	if name == "git" && len(args) > 1 && args[0] == "config" && args[1] == "--list" && dir != w.toplevel {
		return "worktree\x00core.sshcommand\x00", nil
	}
	return w.Runner.Run(ctx, dir, name, args...)
}

// TestCreatePatchPRRepoRemoteConfig는 자동 패치 PR 경로도 시작 검사와 push 직전 재확인에서 막는지 본다(실제 git).
func TestCreatePatchPRRepoRemoteConfig(t *testing.T) {
	ctx := context.Background()
	edit := func(t *testing.T, dir string) {
		write(t, dir, "skills/cos/SKILL.md", "# cos\n\n지시문 예시를 추가함\n")
	}
	noVet := func(context.Context, string) error { return nil }

	repo := patchRepo(t)
	gitIn(t, repo, "config", "credential.helper", "store")
	run := &patchRunner{}
	p := &fakePatcher{t: t, edit: edit}
	_, err := CreatePatchPR(ctx, run, patchReq(repo, specReport(3), p, noVet, t.TempDir()))
	if !errors.Is(err, ErrRepoRemoteConfig) || !strings.Contains(err.Error(), "local credential.helper") {
		t.Fatalf("시작 검사 = %v", err)
	}
	if p.called || run.called("gh ") || run.called("git ls-remote --heads") || run.called("git fetch") || run.called("git push") {
		t.Fatalf("차단 뒤 CLI·원격 호출: patcher=%v %v", p.called, run.calls)
	}

	repo = patchRepo(t)
	run = &patchRunner{}
	p = &fakePatcher{t: t, edit: edit}
	_, err = CreatePatchPR(ctx, wtConfigRunner{Runner: run, toplevel: repo}, patchReq(repo, specReport(3), p, noVet, t.TempDir()))
	if !errors.Is(err, ErrRepoRemoteConfig) || !strings.Contains(err.Error(), "worktree core.sshCommand") {
		t.Fatalf("push 직전 재확인 = %v", err)
	}
	if !p.called || !run.called("git commit") || run.called("git push") || run.called("gh pr create") {
		t.Fatalf("push 직전 재확인 뒤 push·PR 호출: %v", run.calls)
	}
}

// flipConfigRunner는 key가 after로 시작하는 호출이 끝난 뒤부터 config --list가 저장소 범위 원격 설정을 보이거나
// (readErr이면) 실패하게 한다. 첫 검사 뒤 원격 호출 사이에 저장소 설정이 바뀌는 경우를 흉내 낸다.
type flipConfigRunner struct {
	Runner
	after   string
	readErr bool
	flipped bool
	calls   []string
}

func (f *flipConfigRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	key := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, key)
	if f.flipped && name == "git" && len(args) > 1 && args[0] == "config" && args[1] == "--list" {
		if f.readErr {
			return "", errors.New("git config 실패(종료 코드 128)")
		}
		return "local\x00core.sshcommand\x00", nil
	}
	out, err := f.Runner.Run(ctx, dir, name, args...)
	if strings.HasPrefix(key, f.after) {
		f.flipped = true
	}
	return out, err
}

func (f *flipConfigRunner) count(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// remoteFlipCases는 바뀌는 시점(after)과 그 뒤 불리면 안 되는 원격 git 호출(next, 그 접두사의 호출 수 상한 max)이다.
var remoteFlipCases = []struct {
	name, after, next string
	branch            bool
	max               int
}{
	{"gh 조회 뒤 ls-remote 전", "gh pr list", "git ls-remote --heads", false, 0},
	{"ls-remote --heads 뒤 기본 브랜치 조회 전", "git ls-remote --heads", "git ls-remote --symref", false, 0},
	{"기본 브랜치 조회 뒤 fetch 전", "git ls-remote --symref", "git fetch", false, 0},
	{"복구 경로: 기본 브랜치 fetch 뒤 원격 브랜치 fetch 전", "git fetch", "git fetch", true, 1},
}

// TestCreatePRRemoteConfigFlip은 개선안 PR 경로가 첫 검사 뒤 바뀐 저장소 설정을 각 원격 git 호출 직전에 잡아, 그 호출을
// 하지 않고 정책 차단(설정 발견·읽기 실패 모두)으로 끝나는지 본다.
func TestCreatePRRemoteConfigFlip(t *testing.T) {
	for _, c := range remoteFlipCases {
		for _, readErr := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/readErr=%v", c.name, readErr), func(t *testing.T) {
				f := &fakeRunner{origin: "git@github.com:me/proj.git", prList: "[]"}
				if c.branch {
					f.branchOut = "abc\trefs/heads/retro/2026-12-30\n"
				}
				run := &flipConfigRunner{Runner: f, after: c.after, readErr: readErr}
				_, err := CreatePR(context.Background(), run, prRequest(t))
				checkFlipBlocked(t, run, err, readErr, c.next, c.max)
			})
		}
	}
}

// TestCreatePatchPRRemoteConfigFlip은 자동 패치 PR 경로도 같은지 본다(실제 git).
func TestCreatePatchPRRemoteConfigFlip(t *testing.T) {
	edit := func(t *testing.T, dir string) {
		write(t, dir, "skills/cos/SKILL.md", "# cos\n\n지시문 예시를 추가함\n")
	}
	noVet := func(context.Context, string) error { return nil }
	for _, c := range remoteFlipCases {
		for _, readErr := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/readErr=%v", c.name, readErr), func(t *testing.T) {
				repo := patchRepo(t)
				pr := &patchRunner{}
				if c.branch {
					pr.branchOut = "abc\trefs/heads/" + PatchBranch(patchDay) + "\n"
				}
				run := &flipConfigRunner{Runner: pr, after: c.after, readErr: readErr}
				p := &fakePatcher{t: t, edit: edit}
				_, err := CreatePatchPR(context.Background(), run, patchReq(repo, specReport(3), p, noVet, t.TempDir()))
				checkFlipBlocked(t, run, err, readErr, c.next, c.max)
				if p.called {
					t.Fatal("차단 뒤 패치 CLI 실행")
				}
			})
		}
	}
}

func checkFlipBlocked(t *testing.T, run *flipConfigRunner, err error, readErr bool, next string, max int) {
	t.Helper()
	if !RemoteConfigBlocked(err) {
		t.Fatalf("정책 차단이어야 함: %v", err)
	}
	if readErr != errors.Is(err, ErrRepoRemoteConfigUnreadable) || readErr == errors.Is(err, ErrRepoRemoteConfig) {
		t.Fatalf("설정 발견과 읽기 실패가 구분돼야 함(readErr=%v): %v", readErr, err)
	}
	if !run.flipped {
		t.Fatalf("바뀌는 시점에 닿지 않음: %v", run.calls)
	}
	if n := run.count(next); n > max {
		t.Fatalf("바뀐 설정으로 %q 호출 %d번(상한 %d): %v", next, n, max, run.calls)
	}
	for _, c := range []string{"git push", "gh pr create"} {
		if run.count(c) > 0 {
			t.Fatalf("차단 뒤 %q 호출: %v", c, run.calls)
		}
	}
}
