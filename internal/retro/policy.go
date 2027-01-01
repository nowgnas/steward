package retro

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/repoid"
	"github.com/nowgnas/steward/internal/safegit"
)

// Runner는 git·gh 실행을 주입할 수 있게 한 인터페이스다(테스트는 기록하는 가짜를 쓴다).
// 오류에는 명령 이름과 종료 상태만 담고 stderr 원문(경로·토큰이 들어갈 수 있음)은 담지 않는다.
type Runner interface {
	Run(ctx context.Context, dir, name string, args ...string) (string, error)
}

// ExecRunner는 PATH의 git·gh를 실행한다. 대화형 프롬프트(자격 증명 입력 등)는 끈다.
// git은 대상 저장소 설정(워커가 바꿀 수 있음)이 정한 외부 프로그램(훅·fsmonitor·외부 diff·filter·서명 프로그램)을
// 실행하지 않도록 safegit의 전역 옵션과 원격 환경으로 실행한다.
type ExecRunner struct{}

// retroGitConfig는 safegit 고정 설정에 더해 커밋·push 서명 프로그램을 끄는 명령줄 설정이다.
var retroGitConfig = []string{"commit.gpgSign=false", "tag.gpgSign=false", "push.gpgSign=false"}

// gitArgs는 dir에서 git args를 실행할 때 붙일 전체 인자(safegit 전역 옵션 + retroGitConfig + args)다.
func gitArgs(ctx context.Context, dir string, env []string, args ...string) ([]string, error) {
	global, err := safegit.GlobalArgs(ctx, "git", []string{dir}, env)
	if err != nil {
		return nil, err
	}
	for _, c := range retroGitConfig {
		global = append(global, "-c", c)
	}
	return append(global, args...), nil
}

// Run은 명령을 실행하고 stdout을 돌려준다. 실패하면 "<명령> <하위 명령> 실패(종료 코드 N)"만 돌려준다.
func (ExecRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	sub := ""
	if len(args) > 0 {
		sub = " " + args[0]
	}
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1", "GH_PAGER=cat", "NO_COLOR=1")
	argv := args
	if name == "gh" {
		env = ghEnv(env)
	}
	if name == "git" {
		env = safegit.RemoteEnv(env)
		var err error
		if argv, err = gitArgs(ctx, dir, env, args...); err != nil {
			return "", fmt.Errorf("git%s 설정을 읽지 못해 실행하지 않았습니다", sub)
		}
	}
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = nil // 원문은 버린다(요약 상태만 보고)
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.String(), fmt.Errorf("%s%s 실패(종료 코드 %d)", name, sub, exit.ExitCode())
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s%s 시간 초과", name, sub)
	}
	return "", fmt.Errorf("%s%s 실행 실패(실행 파일을 찾을 수 없음 등)", name, sub)
}

// ghEnv는 gh가 사용자 환경의 GH_HOST(다른 host)를 보지 않도록 GH_HOST를 github.com으로 고정한 환경이다.
func ghEnv(base []string) []string {
	env := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if key, _, _ := strings.Cut(kv, "="); key != "GH_HOST" {
			env = append(env, kv)
		}
	}
	return append(env, "GH_HOST="+repoid.GitHubHost)
}

// ErrNotRepo는 --repo 경로가 git 저장소가 아님을 뜻한다(실행 오류).
var ErrNotRepo = errors.New("git 저장소가 아니거나 경로를 찾을 수 없습니다")

// ResolveRepo는 경로의 심볼릭 링크를 푼 실제 git toplevel과 그 origin의 정규화 식별자를 돌려준다.
// toplevel을 찾지 못하면 ErrNotRepo, origin 오류는 OriginID와 같다.
func ResolveRepo(ctx context.Context, run Runner, path string) (toplevel, id string, err error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", ErrNotRepo
	}
	out, err := run.Run(ctx, real, "git", "rev-parse", "--show-toplevel")
	top := strings.TrimSpace(out)
	if err != nil || top == "" {
		return "", "", ErrNotRepo
	}
	if top, err = filepath.EvalSymlinks(top); err != nil {
		return "", "", ErrNotRepo
	}
	if id, err = OriginID(ctx, run, top); err != nil {
		return top, "", err
	}
	return top, id, nil
}

// ErrOriginMismatch는 origin의 설정 URL·실제 fetch URL·실제 push URL을 정규화한 값이 서로 다르다는 뜻이다
// (remote.origin.pushurl, url.*.insteadOf·pushInsteadOf로 다른 곳에 올리게 바꾼 경우).
var ErrOriginMismatch = errors.New("origin의 설정 URL과 실제 fetch·push 대상이 서로 다릅니다")

// OriginID는 dir 저장소 origin의 정규화 식별자다. remote.origin.url 전부, `git remote get-url --push --all origin`
// (pushurl·pushInsteadOf 반영), `git ls-remote --get-url origin`(insteadOf 반영)을 모두 정규화해 하나로 같아야 한다.
// 어느 하나라도 없거나 host/owner/repo가 아니면 repoid.ErrNoOrigin, 서로 다르면 ErrOriginMismatch다.
func OriginID(ctx context.Context, run Runner, dir string) (string, error) {
	queries := [][]string{
		{"config", "--get-all", "remote.origin.url"},
		{"remote", "get-url", "--push", "--all", "origin"},
		{"ls-remote", "--get-url", "origin"},
	}
	id := ""
	for _, q := range queries {
		out, err := run.Run(ctx, dir, "git", q...)
		if err != nil {
			return "", repoid.ErrNoOrigin
		}
		n := 0
		for _, line := range strings.Split(out, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			n++
			got := repoid.NormalizeRemoteURL(line)
			switch {
			case got == "":
				return "", repoid.ErrNoOrigin
			case id == "":
				id = got
			case got != id:
				return "", ErrOriginMismatch
			}
		}
		if n == 0 {
			return "", repoid.ErrNoOrigin
		}
	}
	return id, nil
}

// Policy는 개선안 PR 정책 검사 결과다.
type Policy struct {
	Allowed bool `json:"allowed"`
	// Repo는 --repo의 origin을 정규화한 식별자다(확인하지 못했으면 빈 값).
	Repo    string   `json:"repo,omitempty"`
	Reasons []string `json:"reasons"`
	// Toplevel은 심볼릭 링크를 푼 저장소 루트다. 출력하지 않는다(로컬 경로).
	Toplevel string `json:"-"`
}

// CheckPolicy는 fail-closed로 PR 정책을 본다: retro.enabled가 참이고, retro.allowedRepos가 비어 있지 않고,
// repoPath의 실제 toplevel origin을 정규화한 값이 github.com 저장소이며 allowedRepos의 한 항목과 정확히 같아야 한다
// (glob·경로 일치 없음). 저장소 범위 설정에 원격 인증·전송 설정(RepoRemoteConfig)이 있거나 그 설정을 읽지 못해도 막는다.
// 경로가 git 저장소가 아니면 오류(ErrNotRepo)를 돌려준다. repoPath가 비면 저장소 검사는 막힌 것으로 본다.
func CheckPolicy(ctx context.Context, run Runner, cfg config.RetroConfig, repoPath string) (Policy, error) {
	p := Policy{Reasons: []string{}}
	if !cfg.Enabled {
		p.Reasons = append(p.Reasons, "설정 retro.enabled가 true가 아닙니다")
	}
	if len(cfg.AllowedRepos) == 0 {
		p.Reasons = append(p.Reasons, "설정 retro.allowedRepos가 비어 있습니다")
	}
	if repoPath == "" {
		p.Reasons = append(p.Reasons, "--repo로 대상 저장소를 지정하지 않았습니다")
		return p, nil
	}
	top, id, err := ResolveRepo(ctx, run, repoPath)
	switch {
	case errors.Is(err, ErrNotRepo):
		return p, err
	case errors.Is(err, ErrOriginMismatch):
		p.Reasons = append(p.Reasons, "대상 저장소 origin의 push·fetch URL이 설정 URL과 다릅니다(pushurl·insteadOf 확인)")
		return p, nil
	case err != nil:
		p.Reasons = append(p.Reasons, "대상 저장소의 origin이 없거나 host/owner/repo 형식이 아닙니다")
		return p, nil
	}
	p.Toplevel, p.Repo = top, id
	if found, err := RepoRemoteConfig(ctx, run, top); err != nil {
		p.Reasons = append(p.Reasons, "대상 저장소 설정을 읽지 못해 원격 인증·전송 설정을 확인하지 못했습니다")
	} else if len(found) > 0 {
		p.Reasons = append(p.Reasons, repoRemoteConfigReason(found))
	}
	if !repoid.IsGitHub(id) {
		p.Reasons = append(p.Reasons, fmt.Sprintf("대상 저장소 %s가 github.com 저장소가 아닙니다(개선안 PR은 github.com에만 엶)", id))
	} else if !slices.Contains(cfg.AllowedRepos, id) {
		p.Reasons = append(p.Reasons, fmt.Sprintf("대상 저장소 %s가 retro.allowedRepos에 없습니다(정확히 일치해야 함)", id))
	}
	p.Allowed = len(p.Reasons) == 0
	return p, nil
}

// ErrRepoRemoteConfig는 대상 저장소 설정(local·worktree 범위)이 원격 인증·전송 프로그램이나 프록시를 정해 원격 호출을
// 막았다는 정책 차단이다. RemoteConfigBlocked로 구분해 종료 코드 5로 알린다.
var ErrRepoRemoteConfig = errors.New("대상 저장소 설정이 원격 인증·전송 설정을 바꿔 원격 호출을 막았습니다")

// ErrRepoRemoteConfigUnreadable은 원격 호출 직전 재확인에서 대상 저장소 설정을 읽지 못해 원격 호출을 막았다는
// fail-closed 정책 차단이다. 설정을 발견한 경우(ErrRepoRemoteConfig)와 구분하되 같은 종료 코드 5로 알린다.
var ErrRepoRemoteConfigUnreadable = errors.New("대상 저장소 설정을 읽지 못해 원격 인증·전송 설정을 확인하지 못했으므로 원격 호출을 막았습니다")

// RemoteConfigBlocked는 err가 원격 호출 직전 재확인의 정책 차단(설정 발견·읽기 실패)인지 본다.
func RemoteConfigBlocked(err error) bool {
	return errors.Is(err, ErrRepoRemoteConfig) || errors.Is(err, ErrRepoRemoteConfigUnreadable)
}

// RepoRemoteConfig는 dir에서 git이 읽는 설정 중 저장소 범위(local: .git/config와 그 include, worktree: config.worktree)에
// 있는 원격 인증·전송 설정을 "범위 키" 형식으로 돌려준다(중복 없이 정렬). 대상 키는 core.sshCommand, core.askPass,
// credential.helper·credential.<url>.helper, http.proxy·http.<url>.proxy, remote.<name>.proxy·remote.<name>.vcs다(git은 원격별
// remote.<name>.proxy를 http.proxy보다 먼저 쓰므로 함께 본다). 워커가 저장소 설정을 바꿔 retro의
// ls-remote·fetch·push가 임의 프로그램을 실행하거나 자격 증명을 다른 곳에 보내게 할 수 있어서 본다.
// 전역(global)·시스템(system)·명령줄(command) 범위는 사용자가 정한 것이라 보지 않는다. 값은 읽지 않고(--name-only),
// URL 하위 섹션은 자격 증명이 들어 있을 수 있어 <url>로, 원격 이름은 <name>으로 바꿔 적는다. 설정을 읽지 못하면 오류다(fail-closed).
func RepoRemoteConfig(ctx context.Context, run Runner, dir string) ([]string, error) {
	out, err := run.Run(ctx, dir, "git", "config", "--list", "--show-scope", "--name-only", "-z")
	if err != nil {
		return nil, fmt.Errorf("대상 저장소 설정을 읽지 못했습니다: %w", err)
	}
	fields := strings.Split(out, "\x00")
	if n := len(fields); n == 0 || fields[n-1] != "" || n%2 != 1 {
		return nil, errors.New("대상 저장소 설정 목록을 해석하지 못했습니다")
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(fields); i += 2 {
		scope, key := fields[i], fields[i+1]
		if scope != "local" && scope != "worktree" {
			continue
		}
		if name := remoteConfigKey(key); name != "" {
			seen[scope+" "+name] = true
		}
	}
	found := make([]string, 0, len(seen))
	for k := range seen {
		found = append(found, k)
	}
	slices.Sort(found)
	return found, nil
}

// remoteConfigKey는 key가 원격 인증·전송 설정이면 보고용 이름(URL 하위 섹션은 <url>)을, 아니면 빈 값을 돌려준다.
// git은 섹션·변수 이름을 소문자로 내보내지만 include 등으로 들어온 경우를 위해 대소문자를 가리지 않는다.
func remoteConfigKey(key string) string {
	section, rest, ok := strings.Cut(key, ".")
	if !ok {
		return ""
	}
	sub, variable := "", rest
	if dot := strings.LastIndexByte(rest, '.'); dot >= 0 {
		sub, variable = rest[:dot], rest[dot+1:]
	}
	section, variable = strings.ToLower(section), strings.ToLower(variable)
	switch {
	case section == "core" && sub == "" && variable == "sshcommand":
		return "core.sshCommand"
	case section == "core" && sub == "" && variable == "askpass":
		return "core.askPass"
	case section == "credential" && variable == "helper" && sub == "":
		return "credential.helper"
	case section == "credential" && variable == "helper":
		return "credential.<url>.helper"
	case section == "http" && variable == "proxy" && sub == "":
		return "http.proxy"
	case section == "http" && variable == "proxy":
		return "http.<url>.proxy"
	case section == "remote" && variable == "proxy" && sub != "":
		return "remote.<name>.proxy"
	case section == "remote" && variable == "vcs" && sub != "":
		// vcs가 있으면 git은 git-remote-<값> helper로 원격과 통신하므로 전송 프로그램이 바뀐다.
		return "remote.<name>.vcs"
	}
	return ""
}

// checkRepoRemoteConfig는 원격 호출 직전 재확인이다. 저장소 범위 설정이 있으면 ErrRepoRemoteConfig로 감싼 오류
// (키 이름과 범위만 담음), 설정을 읽지 못하면 ErrRepoRemoteConfigUnreadable로 감싼 오류를 돌려준다.
func checkRepoRemoteConfig(ctx context.Context, run Runner, dir string) error {
	found, err := RepoRemoteConfig(ctx, run, dir)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRepoRemoteConfigUnreadable, err)
	}
	if len(found) > 0 {
		return fmt.Errorf("%w: %s", ErrRepoRemoteConfig, strings.Join(found, ", "))
	}
	return nil
}

// repoRemoteConfigReason은 정책 사유 문구다(키 이름과 범위만, 값·경로는 넣지 않음).
func repoRemoteConfigReason(found []string) string {
	return fmt.Sprintf("대상 저장소 설정(local·worktree 범위)에 원격 인증·전송 설정이 있습니다: %s (전역 설정으로 옮기거나 지운 뒤 다시 실행)",
		strings.Join(found, ", "))
}
