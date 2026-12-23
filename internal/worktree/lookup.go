package worktree

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/nowgnas/steward/internal/state"
)

// ErrNotWorker는 경로가 `steward wt create`로 만들어 기록한 worktree 안이 아닌 경우다.
var ErrNotWorker = errors.New("steward가 만든 worktree 안이 아닙니다")

// LookupWorker는 dir이 `steward wt create`로 만들어 상태 파일에 기록된 worktree 안인지 확인하고
// 그 기록을 돌려준다. 메인 체크아웃, 기록 없는 worktree, detached HEAD, git 저장소가 아닌 곳은
// ErrNotWorker다. 상태 파일을 읽을 수 없으면 그 오류를 그대로 돌려준다(판단 보류 = 실행 안 함).
func LookupWorker(ctx context.Context, dir, stateDir string) (state.Worktree, error) {
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return state.Worktree{}, fmt.Errorf("%w: git 저장소가 아닙니다(%s)", ErrNotWorker, dir)
	}
	if real, err := filepath.EvalSymlinks(top); err == nil {
		top = real
	}
	mainRoot, err := mainWorktreeRoot(ctx, dir)
	if err != nil {
		return state.Worktree{}, fmt.Errorf("%w: %v", ErrNotWorker, err)
	}
	if top == mainRoot {
		return state.Worktree{}, fmt.Errorf("%w: 메인 체크아웃입니다(%s). steward wt create로 만든 worktree에서 실행하세요", ErrNotWorker, top)
	}
	branch, err := git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return state.Worktree{}, fmt.Errorf("%w: 브랜치가 없는 HEAD입니다(%s)", ErrNotWorker, top)
	}
	rec, ok, err := state.Open(stateDir).GetWorktree(mainRoot, branch)
	if err != nil {
		return state.Worktree{}, err
	}
	if !ok {
		return state.Worktree{}, fmt.Errorf("%w: %s(브랜치 %s)는 steward 기록에 없습니다", ErrNotWorker, top, branch)
	}
	recPath := rec.Path
	if real, err := filepath.EvalSymlinks(recPath); err == nil {
		recPath = real
	}
	if recPath != top {
		return state.Worktree{}, fmt.Errorf("%w: 기록된 경로(%s)와 실제 worktree(%s)가 다릅니다", ErrNotWorker, rec.Path, top)
	}
	return rec, nil
}

// RecordForSlug는 slug의 변경을 읽을 worktree 기록을 고른다. 워커 기록(workers)에 이 slug의 worktree 경로가
// 있으면 그 경로의 기록을, 없으면 slug가 같은 기록이 하나뿐일 때 그것을 쓴다(status와 review 명령이 같은 기준).
func RecordForSlug(slug string, workers []state.Worker, records []state.Worktree) (state.Worktree, error) {
	path := ""
	for _, w := range workers {
		if w.Slug == slug && w.Worktree != "" {
			path = w.Worktree
			break
		}
	}
	var matches []state.Worktree
	for _, r := range records {
		if path != "" {
			if samePath(r.Path, path) {
				matches = append(matches, r)
			}
			continue
		}
		if r.Slug == slug {
			matches = append(matches, r)
		}
	}
	switch {
	case len(matches) == 1:
		return matches[0], nil
	case path != "" && len(matches) == 0:
		return state.Worktree{}, fmt.Errorf("%s 워커의 worktree(%s)가 steward worktree 기록에 없습니다", slug, path)
	case len(matches) == 0:
		return state.Worktree{}, fmt.Errorf("slug %s의 worktree 기록이 없습니다. steward wt create %s로 먼저 만드세요", slug, slug)
	}
	return state.Worktree{}, fmt.Errorf("같은 slug(%s)의 worktree 기록이 여러 개(%d개)라 변경을 읽을 worktree를 정할 수 없습니다", slug, len(matches))
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
