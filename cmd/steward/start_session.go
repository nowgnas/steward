package main

import (
	"context"
	"fmt"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/session"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// codex 세션 id를 찾는 기본 간격과 terminal 탭을 연 뒤 기다리는 기본 최대 시간.
const (
	defaultSessionPoll = 500 * time.Millisecond
	defaultSessionWait = 8 * time.Second
)

func (a app) makeSessionID() (string, error) {
	if a.newSessionID != nil {
		return a.newSessionID()
	}
	return worker.NewSessionID()
}

func (a app) sessionPollInterval() time.Duration {
	if a.sessionPoll > 0 {
		return a.sessionPoll
	}
	return defaultSessionPoll
}

func (a app) sessionWaitTimeout() time.Duration {
	if a.sessionWait > 0 {
		return a.sessionWait
	}
	return defaultSessionWait
}

// recordWorkerSession은 워커 기록 w(slug·worktree·생성 시각이 같은 기록)의 세션 id와 갱신 시각만 바꾼다.
// 그 사이 기록이 지워졌거나 다시 만들어졌거나(생성 시각이 다름) 다른 worktree로 바뀌었거나 이미 완료됐으면
// 늦게 찾은 id로 덮어쓰지 않고 false를 돌려준다. 상태·PID 등은 그대로 둔다.
func (a app) recordWorkerSession(cfg config.Config, w state.Worker, id string) (bool, error) {
	recorded := false
	err := state.Open(cfg.StateDir).UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
		recorded = false
		for i := range cur {
			if cur[i].Slug == w.Slug && samePath(cur[i].Worktree, w.Worktree) && cur[i].CreatedAt.Equal(w.CreatedAt) &&
				cur[i].Status != worker.StatusDone {
				cur[i].Session = id
				cur[i].UpdatedAt = a.clock().UTC().Truncate(time.Second)
				recorded = true
			}
		}
		return cur, nil
	})
	return recorded, err
}

// reportWorkerSession은 세션 id를 기록하고 결과를 한 줄로 알린다. 실패는 경고만 내고 워커 실행에 영향을 주지 않는다.
func (a app) reportWorkerSession(cfg config.Config, w state.Worker, id string) {
	ok, err := a.recordWorkerSession(cfg, w, id)
	a.reportSessionResult(w, id, ok, err)
}

func (a app) reportSessionResult(w state.Worker, id string, ok bool, err error) {
	switch {
	case err != nil:
		fmt.Fprintf(a.stderr, "steward: 경고: 워커 %s의 세션 id를 기록하지 못했습니다: %v\n", w.Slug, err)
	case !ok:
		fmt.Fprintf(a.stderr, "steward: 경고: 워커 %s 기록이 없어졌거나 바뀌어(완료·재생성 등) 세션 id(%s)를 기록하지 않았습니다\n", w.Slug, id)
	default:
		fmt.Fprintf(a.stdout, "워커 %s 세션 id %s를 기록했습니다\n", w.Slug, id)
	}
}

// codexWatch는 codex 워커를 띄우기 직전에 찍은 rollout 스냅샷으로 새 세션 id를 찾는다.
type codexWatch struct {
	snap     session.CodexSnapshot
	worktree string
}

// newCodexWatch는 실행 직전에 부른다. 실행 전에 있던 rollout은 고르지 않는다.
func newCodexWatch(cfg config.Config, w state.Worker) codexWatch {
	return codexWatch{snap: session.SnapshotCodex(cfg.SessionLogRoot(config.CLICodex), time.Now()), worktree: w.Worktree}
}

func (cw codexWatch) find() string { return cw.snap.FindNew(cw.worktree, time.Now()) }

// pollSession은 ctx가 끝날 때까지 interval마다 find를 불러 빈 값이 아니면 돌려준다. 끝날 때까지 못 찾으면 빈 값이다.
func pollSession(ctx context.Context, interval time.Duration, find func() string) string {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if id := find(); id != "" {
			return id
		}
		select {
		case <-ctx.Done():
			return ""
		case <-t.C:
		}
	}
}

// sessionResult는 백그라운드에서 찾아 기록한 세션 id와 그 결과다.
type sessionResult struct {
	id  string
	ok  bool
	err error
}

// watchCodexSession은 워커 프로세스가 시작된 뒤에 부른다. 워커가 도는 동안 백그라운드에서 실행 직전 스냅샷(cw) 뒤에
// 생긴 rollout을 찾아 바로 기록한다. 돌려준 stop을 부르면
// 폴링을 멈추고 결과를 돌려준다. 그때까지 못 찾았으면 한 번 더 찾아 기록한다(워커가 끝난 직후 최종 확인).
// 기록 결과 출력은 stop을 부른 쪽(주 고루틴)이 한다.
func (a app) watchCodexSession(cfg config.Config, w state.Worker, cw codexWatch) (stop func() sessionResult) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan sessionResult, 1)
	go func() {
		var res sessionResult
		if res.id = pollSession(ctx, a.sessionPollInterval(), cw.find); res.id != "" {
			res.ok, res.err = a.recordWorkerSession(cfg, w, res.id)
		}
		done <- res
	}()
	return func() sessionResult {
		cancel()
		res := <-done
		if res.id == "" {
			if res.id = cw.find(); res.id != "" {
				res.ok, res.err = a.recordWorkerSession(cfg, w, res.id)
			}
		}
		return res
	}
}

// reportCodexSession은 codex 세션 id를 찾은 결과를 알린다. 못 찾은 것은 실패가 아니다(status는 worktree 기준으로 추정).
func (a app) reportCodexSession(w state.Worker, res sessionResult) {
	if res.id == "" {
		fmt.Fprintf(a.stdout, "워커 %s의 codex 세션 id를 찾지 못했습니다(status는 worktree 기준으로 세션 기록을 추정합니다)\n", w.Slug)
		return
	}
	a.reportSessionResult(w, res.id, res.ok, res.err)
}
