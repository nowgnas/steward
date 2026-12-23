package status

import (
	"time"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// 리뷰 게이트 결과(review check의 마지막 판정).
const (
	GatePassed  = "passed"
	GateFailed  = "failed"
	GateUnknown = "unknown"
)

// 통과하지 않은 리뷰 게이트가 더는 확인 필요(Attention)가 아닌 이유. 통과로 바꾸지 않고 이유만 남긴다.
const (
	GateOpen          = ""               // 아직 조치가 필요함(Attention에 올림)
	GateDismissed     = "dismissed"      // 사람이 review dismiss로 재리뷰하지 않기로 정함(사유는 Reason)
	GateWorkerDone    = "worker_done"    // 판정 뒤 워커를 done으로 바꿈
	GateWorkerRemoved = "worker_removed" // 판정 뒤 워커 기록을 지움
	GateSuperseded    = "superseded"     // 판정 뒤 워커 기록을 지우고 같은 slug로 새 워커를 만듦(이전 작업의 판정)
	GateExpired       = "expired"        // 워커 기록도 정리 이벤트도 없고 recentGateWindow가 지남
)

// ReviewGate는 slug별 마지막 리뷰 게이트 판정과 그 판정이 지금 조치가 필요한지다. 통과하지 못한 판정만 담는다.
// 이벤트 이력(events.jsonl)은 그대로 두고, 여기서는 현재 상태로 읽은 결과만 보인다.
type ReviewGate struct {
	Slug   string    `json:"slug"`
	Result string    `json:"result"` // failed | unknown
	At     time.Time `json:"at"`
	// Closed는 GateOpen이 아니면 더는 Attention이 아닌 이유다. 통과로 바뀐 것은 아니다.
	Closed string `json:"closed,omitempty"`
	// ClosedAt은 닫은 근거(워커 갱신·이벤트)의 시각이다. expired면 비어 있다.
	ClosedAt *time.Time `json:"closedAt,omitempty"`
	// Reason은 review dismiss에 사람이 남긴 사유다.
	Reason string `json:"reason,omitempty"`
}

// Open은 이 판정이 지금 조치가 필요한지다.
func (g ReviewGate) Open() bool { return g.Closed == GateOpen }

// reviewGates는 이벤트와 워커 기록으로 slug별 마지막 게이트 판정의 현재 상태를 정한다.
//
// 마지막 판정이 통과면 담지 않는다. 불통과·판단 불가는 그 판정 뒤에 다음 중 하나가 있으면 닫힌 것으로 본다.
//   - review dismiss(사람의 명시적 결정): dismissed
//   - 판정 뒤 worker remove 이벤트가 있고, 지금 같은 slug 워커 기록이 그 뒤에 새로 만들어짐(slug 재사용): superseded
//   - 판정 뒤 worker remove 이벤트가 있고 지금 워커 기록이 없음: worker_removed
//   - 워커가 판정 뒤 done이 됨(판정 뒤 worker update로 done으로 바뀐 이벤트가 있고 지금도 done): worker_done.
//     done인 채 메모 등으로 갱신 시각만 바뀐 것은 done 전환으로 보지 않는다.
//
// 그 밖에 워커 기록이 있으면(활성 작업) 시간이 지나도 열린 채로 둔다. 기록 생성 시각만으로 slug 재사용을
// 판단하지 않는다(review check를 워커 등록 전에 했을 수 있어 활성 경고를 숨길 수 있음). 워커 기록도 정리
// 이벤트도 없으면(등록하지 않고 review check만 쓴 경우나 이벤트 로그가 돌아간 예전 데이터) 예전처럼
// recentGateWindow 동안만 연다.
func reviewGates(events []state.Event, workers []Worker, now time.Time) []ReviewGate {
	type slugEvents struct {
		verdict   *state.Event
		dismissed *state.Event
		removed   *state.Event
		done      *state.Event // 판정 뒤 done으로 바뀐 worker_updated 이벤트
	}
	bySlug := map[string]*slugEvents{}
	var order []string
	get := func(slug string) *slugEvents {
		se, ok := bySlug[slug]
		if !ok {
			se = &slugEvents{}
			bySlug[slug] = se
			order = append(order, slug)
		}
		return se
	}
	for i := range events {
		e := &events[i]
		if e.Slug == "" {
			continue
		}
		switch e.Type {
		case state.EventReviewPassed, state.EventReviewFailed, state.EventReviewUnknown:
			se := get(e.Slug)
			// 새 판정이 나오면 그 전의 결정·정리는 이 판정과 상관없다.
			se.verdict, se.dismissed, se.removed, se.done = e, nil, nil, nil
		case state.EventReviewDismissed:
			if se, ok := bySlug[e.Slug]; ok && se.verdict != nil {
				se.dismissed = e
			}
		case state.EventWorkerUpdated:
			// Detail은 상태가 실제로 바뀐 경우에만 채워진다("Running → Done"). 같은 상태로의 갱신은 전환이 아니다.
			if se, ok := bySlug[e.Slug]; ok && se.verdict != nil && e.Status == worker.StatusDone && e.Detail != "" {
				se.done = e
			}
		case state.EventWorkerRemoved:
			if se, ok := bySlug[e.Slug]; ok && se.verdict != nil {
				se.removed = e
			}
		}
	}
	bySlugWorker := map[string]Worker{}
	for _, w := range workers {
		bySlugWorker[w.Slug] = w
	}
	var out []ReviewGate
	for _, slug := range order {
		se := bySlug[slug]
		v := se.verdict
		if v.Type == state.EventReviewPassed {
			continue
		}
		g := ReviewGate{Slug: slug, Result: GateFailed, At: v.At}
		if v.Type == state.EventReviewUnknown {
			g.Result = GateUnknown
		}
		closeAt := func(kind string, at time.Time) {
			g.Closed = kind
			t := at
			g.ClosedAt = &t
		}
		w, hasWorker := bySlugWorker[slug]
		switch {
		case se.dismissed != nil:
			closeAt(GateDismissed, se.dismissed.At)
			g.Reason = se.dismissed.Detail
		case hasWorker && se.removed != nil && !w.CreatedAt.Before(se.removed.At):
			closeAt(GateSuperseded, w.CreatedAt)
		case hasWorker && w.Status == worker.StatusDone && se.done != nil:
			closeAt(GateWorkerDone, se.done.At)
		case hasWorker:
			// 활성 작업(또는 판정 뒤 done이 아닌 워커): 열린 채로 둔다.
		case se.removed != nil:
			closeAt(GateWorkerRemoved, se.removed.At)
		case now.Sub(v.At) > recentGateWindow:
			g.Closed = GateExpired
		}
		out = append(out, g)
	}
	return out
}

// GateFor는 slug 하나의 리뷰 게이트 현재 상태를 status와 같은 규칙으로 돌려준다(review dismiss가 쓴다).
// 마지막 판정이 통과이거나 판정이 없으면 ok=false다.
func GateFor(events []state.Event, workers []state.Worker, slug string, now time.Time) (ReviewGate, bool) {
	ws := make([]Worker, 0, len(workers))
	for _, w := range workers {
		ws = append(ws, Worker{Slug: w.Slug, Status: w.Status, CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt})
	}
	for _, g := range reviewGates(events, ws, now) {
		if g.Slug == slug {
			return g, true
		}
	}
	return ReviewGate{}, false
}
