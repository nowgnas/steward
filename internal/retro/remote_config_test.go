package retro

import (
	"context"
	"errors"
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
		"remote.origin.url":                      "",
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
		"[http \"https://github.com/\"]\n\tproxy = http://" + secretValue + "\n"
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
		if err := checkRepoRemoteConfig(ctx, f, "/x"); err == nil || errors.Is(err, ErrRepoRemoteConfig) {
			t.Errorf("%s: 읽기 실패는 설정 발견과 구분돼야 함: %v", name, err)
		}
	}
	repo := gitRepo(t, "git@github.com:me/proj.git")
	run := &failConfigRunner{}
	p, err := CheckPolicy(ctx, run, config.RetroConfig{Enabled: true, AllowedRepos: []string{"github.com/me/proj"}}, repo)
	if err != nil || p.Allowed || len(p.Reasons) != 1 || !strings.Contains(p.Reasons[0], "확인하지 못했습니다") {
		t.Fatalf("설정 읽기 실패 = %+v %v", p, err)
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
