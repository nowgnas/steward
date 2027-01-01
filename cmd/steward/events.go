package main

import (
	"context"
	"fmt"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/notify"
	"github.com/nowgnas/steward/internal/repoid"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// recordEvent는 events.jsonl에 한 줄을 더한다. 실패는 경고만 내고 본 명령의 결과를 바꾸지 않는다.
// detail에는 코드·경로·토큰을 넣지 않는다(짧은 비민감 요약만).
// Repo가 비어 있고 slug의 워커 기록이 있으면 그 저장소의 정규화 원격 식별자를 채운다(원격이 없으면 빈 값).
func (a app) recordEvent(cfg config.Config, e state.Event) {
	e = a.fillEvent(cfg, e)
	a.warnEventErr(e, state.Open(cfg.StateDir).AppendEvent(e))
}

// fillEvent는 recordEvent처럼 비어 있는 At·Repo를 채운다. Repo를 채우려고 워커 기록을 읽으므로(workers.json 공유 잠금)
// 이벤트·워커 잠금을 쥐기 전에 부른다.
func (a app) fillEvent(cfg config.Config, e state.Event) state.Event {
	if e.At.IsZero() {
		e.At = a.clock()
	}
	if e.Repo == "" && e.Slug != "" {
		e.Repo = a.workerRepo(cfg, e.Slug)
	}
	return e
}

// warnEventErr는 이벤트 기록 실패를 경고로만 알린다.
func (a app) warnEventErr(e state.Event, err error) {
	if err != nil {
		fmt.Fprintf(a.stderr, "steward: 경고: 이벤트를 기록하지 못했습니다(%s): %v\n", e.Type, err)
	}
}

// workerRepo는 slug 워커 기록의 저장소 식별자다. 기록·원격이 없거나 읽지 못하면 빈 문자열이다.
func (a app) workerRepo(cfg config.Config, slug string) string {
	workers, err := state.Open(cfg.StateDir).ListWorkers()
	if err != nil {
		return ""
	}
	for _, w := range workers {
		if w.Slug == slug {
			return a.repoIDOf(w.RepoRoot)
		}
	}
	return ""
}

// repoIDOf는 저장소 폴더의 정규화 원격 식별자다. 폴더가 비었거나 원격이 없으면 빈 문자열이다.
func (a app) repoIDOf(root string) string {
	if root == "" {
		return ""
	}
	id, err := repoid.FromRepo(context.Background(), root)
	if err != nil {
		return ""
	}
	return id
}

// notifyTransition은 워커가 완료·사람 리뷰·막힘으로 바뀌었을 때 알림을 보낸다. 정책(기본 꺼짐,
// allowedRepos)에 막히면 조용히 넘어가고, 전송 실패는 경고와 로컬 이벤트로만 남긴다.
func (a app) notifyTransition(cfg config.Config, w state.Worker) {
	if !cfg.Notify.Enabled || !notify.ShouldNotify(w.Status) {
		return
	}
	store := state.Open(cfg.StateDir)
	n := &notify.Notifier{
		Config:   cfg.Notify,
		Endpoint: a.notifyEndpoint,
		Client:   a.notifyClient,
		Claim:    func(key string) (bool, error) { return store.ClaimNotifyKey(key, a.clock()) },
		Release:  store.ReleaseNotifyKey,
	}
	res, err := n.Notify(context.Background(), notify.Message{Slug: w.Slug, Status: w.Status, RepoRoot: w.RepoRoot, At: w.UpdatedAt})
	switch {
	case err != nil:
		// notify의 오류 메시지에는 토큰이 들어가지 않는다(환경 변수 이름·HTTP 상태만).
		fmt.Fprintf(a.stderr, "steward: 경고: Slack 알림을 보내지 못했습니다: %v\n", err)
		a.recordEvent(cfg, state.Event{Type: state.EventNotifyFailed, Slug: w.Slug, Status: w.Status})
	case res.Sent:
		a.recordEvent(cfg, state.Event{Type: state.EventNotifySent, Slug: w.Slug, Status: w.Status})
	}
}

// statusEventDetail은 상태 전이 요약이다(예: "Running → Agent review").
func statusEventDetail(from, to string) string {
	if from == "" || from == to {
		return ""
	}
	return worker.StatusLabel(from) + " → " + worker.StatusLabel(to)
}

func exitDetail(code int) string {
	return fmt.Sprintf("exit code %d", code)
}

func untilDetail(until time.Time) string {
	return "cooldown until " + until.In(route.KST).Format("01-02 15:04 KST")
}
