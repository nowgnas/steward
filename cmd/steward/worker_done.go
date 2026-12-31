package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/status"
	"github.com/nowgnas/steward/internal/worker"
)

// errOpenReviewGate는 통과하지 못한 리뷰 게이트가 열린 채로 done으로 바꾸려 했다는 뜻이다(실행 오류 1).
var errOpenReviewGate = errors.New("통과하지 못한 리뷰 게이트가 열려 있어 완료로 바꾸지 않았습니다")

// doneGate는 worker update --status done 전환 전에 본 리뷰 게이트·근거 대조 결과다. 막는 것은 열린 게이트뿐이고
// 나머지는 stderr 경고로만 알린다.
type doneGate struct {
	events    []state.Event // 회전으로 옮겨 둔 판정 + events.jsonl(오래된 순)
	eventsErr error         // 판정을 다 읽지 못함(게이트가 빠졌을 수 있음)

	transition bool              // 실제로 done으로 바뀜(이미 done이면 false)
	gate       status.ReviewGate // Open()이면 열린 불통과·판단 불가 판정
	hasGate    bool
	forced     bool     // 열린 게이트를 --force로 넘김
	mismatch   []string // 확인하지 않은 근거 대조 불일치 항목
	noVerdict  bool     // 이 slug의 review check 판정 기록이 없음
}

// loadDoneGate는 게이트 판정에 쓸 이벤트를 읽는다. 워커 잠금 밖에서 부른다(이벤트 잠금과 겹쳐 잡지 않음).
func loadDoneGate(store *state.Store) *doneGate {
	history, events, err := store.ListEventsWithGateHistory()
	return &doneGate{events: append(history, events...), eventsErr: err}
}

// check는 UpdateWorkers 잠금 안에서 바뀌기 전 기록(cur)으로 done 전환을 판단한다. 이미 done인 워커를 다시 done으로
// 정하는 것은 전환이 아니므로(게이트를 닫지 않음) 보지 않는다. 열린 게이트가 있고 force가 아니면 오류를 돌려준다.
func (d *doneGate) check(cur []state.Worker, slug string, force bool, now time.Time) error {
	var prev state.Worker
	for _, w := range cur {
		if w.Slug == slug {
			prev = w
		}
	}
	if prev.Status == worker.StatusDone {
		return nil
	}
	d.transition = true
	d.gate, d.hasGate = status.GateFor(d.events, cur, slug, now)
	if d.hasGate && d.gate.Open() {
		if !force {
			return fmt.Errorf("%w: %s의 마지막 review check 판정이 %s입니다. 재리뷰해 통과하거나, 재리뷰하지 않기로 했으면 steward review dismiss --slug %s --reason <사유>를 먼저 하세요. 그래도 완료로 바꾸려면 --force",
				errOpenReviewGate, slug, gateResultLabel(d.gate.Result), slug)
		}
		d.forced = true
	}
	if r := prev.LastRun; r != nil && !r.Checked && worker.EvidenceMismatch(r.EvidenceCheck) {
		for _, f := range r.EvidenceCheck.Findings {
			if !worker.FindingIsUnknown(f) {
				d.mismatch = append(d.mismatch, f)
			}
		}
	}
	d.noVerdict = true
	for _, e := range d.events {
		if e.Slug == slug && (e.Type == state.EventReviewPassed || e.Type == state.EventReviewFailed || e.Type == state.EventReviewUnknown) {
			d.noVerdict = false
			break
		}
	}
	return nil
}

// eventDetail은 worker_updated 이벤트 detail이다. --force로 열린 게이트를 넘겼으면 그 사실을 붙인다.
func (d *doneGate) eventDetail(base string) string {
	if d == nil || !d.forced || base == "" {
		return base
	}
	return base + " · forced past open review gate (" + d.gate.Result + ")"
}

// warn은 done 전환의 경고를 stderr에 쓴다. 경고만 있으면 종료 코드는 바뀌지 않는다.
func (d *doneGate) warn(a app, slug string) {
	if d == nil || !d.transition {
		return
	}
	if d.eventsErr != nil {
		fmt.Fprintf(a.stderr, "steward: 경고: 리뷰 게이트 판정을 다 읽지 못해 열린 게이트가 없다고 확인하지 못했습니다: %v\n", d.eventsErr)
	}
	if d.forced {
		fmt.Fprintf(a.stderr, "steward: 경고: %s의 리뷰 게이트 %s 판정이 열린 채로 --force로 완료했습니다(이벤트에 기록, 판정은 통과로 바뀌지 않음)\n", slug, gateResultLabel(d.gate.Result))
	}
	if len(d.mismatch) > 0 {
		fmt.Fprintf(a.stderr, "steward: 경고: %s의 마지막 실행 근거 대조에 확인하지 않은 불일치가 있습니다(%s). worktree 변경·검증을 확인했는지 보세요\n", slug, strings.Join(d.mismatch, ", "))
	}
	if d.noVerdict && (d.eventsErr == nil || len(d.events) > 0) {
		fmt.Fprintf(a.stderr, "steward: 경고: %s의 리뷰 기록(review check 판정)이 없습니다. 리뷰 없이 완료했습니다\n", slug)
	}
}

func gateResultLabel(result string) string {
	if result == status.GateUnknown {
		return "판단 불가"
	}
	return "불통과"
}
