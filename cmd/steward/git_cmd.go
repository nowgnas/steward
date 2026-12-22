package main

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/safegit"
	"github.com/nowgnas/steward/internal/worker"
)

// runGit은 `steward git [-C <dir>]... <status|diff|log|show|ls-files|rev-parse> [인자...]`다.
// 저장소 설정이 정한 외부 프로그램(fsmonitor·외부 diff·textconv·filter·gpg.program·pager·훅·원격 helper)을
// 끈 채로 git 조회를 실행하고 git의 종료 코드를 그대로 돌려준다.
func (a app) runGit(args []string) int {
	req, err := safegit.Parse(args)
	if err != nil {
		if errors.Is(err, safegit.ErrUsage) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	cfg, err := config.Load()
	if err != nil {
		return a.fail(err)
	}
	// 관리 세션(상태 폴더·allowedWritePaths)이나 워커(worktree 폴더)가 쓸 수 있는 곳의 git은 쓰지 않는다.
	untrusted := append([]string{cfg.StateDir, cfg.WorktreeDir}, cfg.AllowedWritePaths...)
	for _, d := range req.Dirs {
		if filepath.IsAbs(d) {
			untrusted = append(untrusted, d)
		}
	}
	exe, err := worker.ResolveCommand("git", untrusted, nil)
	if err != nil {
		if errors.Is(err, worker.ErrCommandNotAllowed) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	code, err := safegit.Run(context.Background(), exe, req, a.stdout, a.stderr)
	if err != nil {
		return a.fail(err)
	}
	return code
}
