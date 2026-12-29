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
)

// Runner는 git·gh 실행을 주입할 수 있게 한 인터페이스다(테스트는 기록하는 가짜를 쓴다).
// 오류에는 명령 이름과 종료 상태만 담고 stderr 원문(경로·토큰이 들어갈 수 있음)은 담지 않는다.
type Runner interface {
	Run(ctx context.Context, dir, name string, args ...string) (string, error)
}

// ExecRunner는 PATH의 git·gh를 실행한다. 대화형 프롬프트(자격 증명 입력 등)는 끈다.
type ExecRunner struct{}

// Run은 명령을 실행하고 stdout을 돌려준다. 실패하면 "<명령> <하위 명령> 실패(종료 코드 N)"만 돌려준다.
func (ExecRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1", "GIT_PAGER=cat", "GH_PAGER=cat", "NO_COLOR=1")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = nil // 원문은 버린다(요약 상태만 보고)
	err := cmd.Run()
	if err == nil {
		return stdout.String(), nil
	}
	sub := ""
	if len(args) > 0 {
		sub = " " + args[0]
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

// ErrNotRepo는 --repo 경로가 git 저장소가 아님을 뜻한다(실행 오류).
var ErrNotRepo = errors.New("git 저장소가 아니거나 경로를 찾을 수 없습니다")

// ResolveRepo는 경로의 심볼릭 링크를 푼 실제 git toplevel과 그 origin의 정규화 식별자를 돌려준다.
// toplevel을 찾지 못하면 ErrNotRepo, origin이 없거나 host/owner/repo로 바꿀 수 없으면 repoid.ErrNoOrigin이다.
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
	url, err := run.Run(ctx, top, "git", "config", "--get", "remote.origin.url")
	if err != nil {
		return top, "", repoid.ErrNoOrigin
	}
	if id = repoid.NormalizeRemoteURL(url); id == "" {
		return top, "", repoid.ErrNoOrigin
	}
	return top, id, nil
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
// repoPath의 실제 toplevel origin을 정규화한 값이 allowedRepos의 한 항목과 정확히 같아야 한다(glob·경로 일치 없음).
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
	case err != nil:
		p.Reasons = append(p.Reasons, "대상 저장소의 origin이 없거나 host/owner/repo 형식이 아닙니다")
		return p, nil
	}
	p.Toplevel, p.Repo = top, id
	if !slices.Contains(cfg.AllowedRepos, id) {
		p.Reasons = append(p.Reasons, fmt.Sprintf("대상 저장소 %s가 retro.allowedRepos에 없습니다(정확히 일치해야 함)", id))
	}
	p.Allowed = len(p.Reasons) == 0
	return p, nil
}
