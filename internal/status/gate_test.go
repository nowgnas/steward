package status

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

// gateCase는 slug 하나의 이벤트와 지금의 워커 기록(없으면 nil)이다.
type gateCase struct {
	name    string
	events  []state.Event
	worker  *Worker
	closed  string // 기대하는 ReviewGate.Closed (GateOpen이면 Attention)
	result  string
	reason  string
	noEntry bool // reviewGates에 없어야 함(마지막 판정이 통과)
}

func ago(d time.Duration) time.Time { return now.Add(-d) }

func TestReviewGates(t *testing.T) {
	const slug = "job"
	ev := func(d time.Duration, typ string) state.Event { return state.Event{At: ago(d), Type: typ, Slug: slug} }
	toDone := func(d time.Duration) state.Event {
		return state.Event{At: ago(d), Type: state.EventWorkerUpdated, Slug: slug, Status: "done", Detail: "Human review → Done"}
	}
	cases := []gateCase{
		{
			name:   "활성 워커의 불통과는 하루가 지나도 열림",
			events: []state.Event{ev(50*time.Hour, state.EventWorkerAdded), ev(30*time.Hour, state.EventReviewFailed)},
			worker: &Worker{Slug: slug, Status: "running", CreatedAt: ago(50 * time.Hour), UpdatedAt: ago(40 * time.Hour)},
			closed: GateOpen, result: GateFailed,
		},
		{
			name:   "활성 워커의 판단 불가",
			events: []state.Event{ev(time.Hour, state.EventReviewUnknown)},
			worker: &Worker{Slug: slug, Status: "review", CreatedAt: ago(2 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateOpen, result: GateUnknown,
		},
		{
			name:   "워커 등록 전에 한 review check도 활성 워커면 열림(생성 시각만으로 재사용 판단 안 함)",
			events: []state.Event{ev(3*time.Hour, state.EventReviewFailed), ev(2*time.Hour, state.EventWorkerAdded)},
			worker: &Worker{Slug: slug, Status: "running", CreatedAt: ago(2 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateOpen, result: GateFailed,
		},
		{
			name:   "판정 뒤 done이 된 워커는 닫힘(통과로 바뀌지 않음)",
			events: []state.Event{ev(3*time.Hour, state.EventReviewFailed), toDone(time.Hour)},
			worker: &Worker{Slug: slug, Status: "done", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateWorkerDone, result: GateFailed,
		},
		{
			name: "done 전환 뒤 done인 채 다시 갱신해도 worker_done",
			events: []state.Event{ev(3*time.Hour, state.EventReviewFailed), toDone(2 * time.Hour),
				{At: ago(time.Hour), Type: state.EventWorkerUpdated, Slug: slug, Status: "done"}},
			worker: &Worker{Slug: slug, Status: "done", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateWorkerDone, result: GateFailed,
		},
		{
			name:   "done 뒤에 다시 한 review check가 불통과면 열림",
			events: []state.Event{toDone(3 * time.Hour), ev(time.Hour, state.EventReviewFailed)},
			worker: &Worker{Slug: slug, Status: "done", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(3 * time.Hour)},
			closed: GateOpen, result: GateFailed,
		},
		{
			name: "done인 채 판정 뒤 갱신 시각만 바뀌면(같은 상태 update) done 전환이 아니라 열림",
			events: []state.Event{toDone(3 * time.Hour), ev(2*time.Hour, state.EventReviewFailed),
				{At: ago(time.Hour), Type: state.EventWorkerUpdated, Slug: slug, Status: "done"}},
			worker: &Worker{Slug: slug, Status: "done", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateOpen, result: GateFailed,
		},
		{
			name: "판정 뒤 done이 됐다가 다시 진행으로 돌리면 열림",
			events: []state.Event{ev(3*time.Hour, state.EventReviewFailed), toDone(2 * time.Hour),
				{At: ago(time.Hour), Type: state.EventWorkerUpdated, Slug: slug, Status: "running", Detail: "Done → Running"}},
			worker: &Worker{Slug: slug, Status: "running", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateOpen, result: GateFailed,
		},
		{
			name: "submodule-filter: 불통과 → done → 기록 삭제",
			events: []state.Event{ev(6*time.Hour, state.EventWorkerAdded), ev(5*time.Hour, state.EventReviewFailed),
				toDone(4 * time.Hour), ev(time.Hour, state.EventWorkerRemoved)},
			closed: GateWorkerRemoved, result: GateFailed,
		},
		{
			name: "같은 slug 재사용: 지우고 새로 만든 워커에는 이전 판정을 붙이지 않음",
			events: []state.Event{ev(5*time.Hour, state.EventReviewFailed), ev(4*time.Hour, state.EventWorkerRemoved),
				ev(3*time.Hour, state.EventWorkerAdded)},
			worker: &Worker{Slug: slug, Status: "running", CreatedAt: ago(3 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateSuperseded, result: GateFailed,
		},
		{
			name: "재사용한 slug의 새 판정은 다시 열림",
			events: []state.Event{ev(5*time.Hour, state.EventReviewFailed), ev(4*time.Hour, state.EventWorkerRemoved),
				ev(3*time.Hour, state.EventWorkerAdded), ev(time.Hour, state.EventReviewUnknown)},
			worker: &Worker{Slug: slug, Status: "running", CreatedAt: ago(3 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateOpen, result: GateUnknown,
		},
		{
			name: "사람이 재리뷰하지 않기로 정함",
			events: []state.Event{ev(3*time.Hour, state.EventReviewFailed),
				{At: ago(2 * time.Hour), Type: state.EventReviewDismissed, Slug: slug, Detail: "커밋 보류, 리뷰는 사람이 함"}},
			worker: &Worker{Slug: slug, Status: "review", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateDismissed, result: GateFailed, reason: "커밋 보류, 리뷰는 사람이 함",
		},
		{
			name: "dismiss 뒤 새 불통과는 다시 열림",
			events: []state.Event{ev(3*time.Hour, state.EventReviewFailed),
				{At: ago(2 * time.Hour), Type: state.EventReviewDismissed, Slug: slug, Detail: "x"}, ev(time.Hour, state.EventReviewFailed)},
			worker: &Worker{Slug: slug, Status: "review", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour)},
			closed: GateOpen, result: GateFailed,
		},
		{
			name:   "판정 전에 한 dismiss·remove는 상관없음",
			events: []state.Event{ev(3*time.Hour, state.EventWorkerRemoved), ev(2*time.Hour, state.EventReviewDismissed), ev(time.Hour, state.EventReviewFailed)},
			closed: GateOpen, result: GateFailed,
		},
		{
			name:    "나중에 통과하면 없음",
			events:  []state.Event{ev(3*time.Hour, state.EventReviewFailed), ev(time.Hour, state.EventReviewPassed)},
			worker:  &Worker{Slug: slug, Status: "running", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour)},
			noEntry: true,
		},
		{
			name:   "워커 기록도 정리 이벤트도 없으면 하루 동안만 열림",
			events: []state.Event{ev(23*time.Hour, state.EventReviewFailed)},
			closed: GateOpen, result: GateFailed,
		},
		{
			name:   "워커 기록도 정리 이벤트도 없고 하루가 지나면 expired",
			events: []state.Event{ev(25*time.Hour, state.EventReviewFailed)},
			closed: GateExpired, result: GateFailed,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ws []Worker
			if c.worker != nil {
				ws = []Worker{*c.worker}
			}
			gates := reviewGates(c.events, ws, now)
			if c.noEntry {
				if len(gates) != 0 {
					t.Fatalf("gates = %+v", gates)
				}
				return
			}
			if len(gates) != 1 {
				t.Fatalf("gates = %+v", gates)
			}
			g := gates[0]
			if g.Closed != c.closed || g.Result != c.result || g.Reason != c.reason {
				t.Fatalf("gate = %+v, want closed=%q result=%q reason=%q", g, c.closed, c.result, c.reason)
			}
			if (g.Closed == GateOpen || g.Closed == GateExpired) != (g.ClosedAt == nil) {
				t.Fatalf("closedAt = %v (closed %q)", g.ClosedAt, g.Closed)
			}
		})
		// 이슈 #111: 로그 회전으로 앞부분이 review-gates.json으로 옮겨져도(state.KeepGateEvents) 판정이 같아야 한다.
		// 앞부분을 다시 합친 경우(옮긴 뒤 회전 전에 멈춤)도 본다.
		t.Run(c.name+"/회전 뒤", func(t *testing.T) {
			var ws []Worker
			if c.worker != nil {
				ws = []Worker{*c.worker}
			}
			want := gateKey(reviewGates(c.events, ws, now))
			for cut := 0; cut <= len(c.events); cut++ {
				head, tail := c.events[:cut], c.events[cut:]
				kept := state.KeepGateEvents(append([]state.Event(nil), head...))
				for _, in := range [][]state.Event{
					append(append([]state.Event(nil), kept...), tail...),
					append(state.KeepGateEvents(append(append([]state.Event(nil), kept...), head...)), tail...),
				} {
					if got := gateKey(reviewGates(in, ws, now)); got != want {
						t.Fatalf("cut %d: %s, want %s", cut, got, want)
					}
				}
			}
		})
		// 닫힌 판정 보관 상한: state.PruneGateEvents는 reviewGates가 닫힌 것으로 보고 닫힌 지(closedAt, expired면 판정 시각)
		// GateHistoryRetention이 지난 판정만 지우고, 열린 판정은 언제든 남겨야 한다.
		t.Run(c.name+"/보관 상한", func(t *testing.T) {
			var ws []Worker
			var sws []state.Worker
			if c.worker != nil {
				ws = []Worker{*c.worker}
				sws = []state.Worker{{Slug: c.worker.Slug, Status: c.worker.Status, CreatedAt: c.worker.CreatedAt, UpdatedAt: c.worker.UpdatedAt}}
			}
			kept := state.KeepGateEvents(append([]state.Event(nil), c.events...))
			for _, at := range []time.Time{now, now.Add(state.GateHistoryRetention - 6*time.Hour), now.Add(state.GateHistoryRetention + 48*time.Hour)} {
				wantDrop := false
				for _, g := range reviewGates(kept, ws, at) {
					closedAt := g.At
					if g.ClosedAt != nil {
						closedAt = *g.ClosedAt
					}
					wantDrop = !g.Open() && closedAt.Before(at.Add(-state.GateHistoryRetention))
				}
				got := state.PruneGateEvents(kept, sws, at)
				if dropped := len(got) == 0 && len(kept) > 0; dropped != wantDrop || (!dropped && len(got) != len(kept)) {
					t.Fatalf("at %v: kept %d → %d, want drop=%v", at, len(kept), len(got), wantDrop)
				}
			}
		})
	}
}

// TestGateHistoryRetentionOutlastsWindow는 PruneGateEvents가 워커·정리 이벤트 없는 판정을 expired인지 따로 보지 않고
// 지우므로, 보관 기간이 expired가 되는 기간보다 길어야 함을 고정한다.
func TestGateHistoryRetentionOutlastsWindow(t *testing.T) {
	if state.GateHistoryRetention <= recentGateWindow {
		t.Fatalf("GateHistoryRetention(%v)는 recentGateWindow(%v)보다 길어야 함", state.GateHistoryRetention, recentGateWindow)
	}
}

func gateKey(gates []ReviewGate) string {
	b, _ := json.Marshal(gates)
	return string(b)
}

// TestReviewGateAttentionViews는 Attention·compact·JSON·화면이 같은 판정을 쓰는지 본다. 닫힌 판정은 Attention
// 수에 들지 않고 화면에 "closed without passing" 한 줄과 JSON reviewGates로 남는다.
func TestReviewGateAttentionViews(t *testing.T) {
	dir := t.TempDir()
	st := state.Open(dir)
	err := st.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{
			{Slug: "active", CLI: "claude", Status: "review", CreatedAt: ago(3 * time.Hour), UpdatedAt: ago(time.Minute)},
			{Slug: "shipped", CLI: "claude", Status: "done", CreatedAt: ago(5 * time.Hour), UpdatedAt: ago(time.Hour)},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []state.Event{
		{At: ago(30 * time.Hour), Type: state.EventReviewFailed, Slug: "active"},
		{At: ago(2 * time.Hour), Type: state.EventReviewFailed, Slug: "shipped"},
		{At: ago(time.Hour), Type: state.EventWorkerUpdated, Slug: "shipped", Status: "done", Detail: "Running → Done"},
		{At: ago(3 * time.Hour), Type: state.EventReviewUnknown, Slug: "gone"},
		{At: ago(2 * time.Hour), Type: state.EventWorkerRemoved, Slug: "gone"},
	} {
		if err := st.AppendEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	in := baseInput(dir, t.TempDir())
	s := Collect(context.Background(), in)

	var gateAttention []string
	for _, a := range s.Attention {
		if a.Kind == AttentionReviewGate {
			gateAttention = append(gateAttention, a.Slug)
			if !strings.Contains(a.Next, "steward review dismiss --slug active --reason") {
				t.Errorf("다음 할 일에 dismiss 안내가 없음: %q", a.Next)
			}
		}
	}
	if strings.Join(gateAttention, ",") != "active" {
		t.Fatalf("review gate attention = %v", gateAttention)
	}
	// active(review gate·사람 리뷰) 2건만 센다.
	if got := Compact(s, false); !strings.Contains(got, "attention 2 |") {
		t.Fatalf("compact = %q", got)
	}

	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back struct {
		Attention   []Attention  `json:"attention"`
		ReviewGates []ReviewGate `json:"reviewGates"`
	}
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	closed := map[string]string{}
	for _, g := range back.ReviewGates {
		closed[g.Slug] = g.Closed
	}
	want := map[string]string{"active": GateOpen, "shipped": GateWorkerDone, "gone": GateWorkerRemoved}
	for k, v := range want {
		if c, ok := closed[k]; !ok || c != v {
			t.Errorf("reviewGates[%s] = %q(%v), want %q", k, c, ok, v)
		}
	}
	if len(back.Attention) != len(s.Attention) {
		t.Fatalf("JSON attention %d, snapshot %d", len(back.Attention), len(s.Attention))
	}

	var b strings.Builder
	if err := Render(&b, s, RenderOptions{Width: 200}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"Attention (2)", "Review gates closed without passing: shipped (failed, worker done) · gone (unknown, worker removed)"} {
		if !strings.Contains(out, want) {
			t.Errorf("화면에 %q 없음:\n%s", want, out)
		}
	}
}

// TestReviewGatesUnknownWhenHistoryUnreadable은 Codex 리뷰(#111): review-gates.json을 읽지 못하면 최근 이벤트에 판정이
// 없어도 "열린 게이트 없음"으로 보이지 않고, Attention·--json·화면에 게이트 상태를 확인할 수 없다고 드러나는지 본다.
func TestReviewGatesUnknownWhenHistoryUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "review-gates.json"), []byte(`{"version":1,"events":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := state.Open(dir).AppendEvent(state.Event{At: ago(time.Hour), Type: state.EventWorkerUpdated, Slug: "x", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	s := Collect(context.Background(), baseInput(dir, t.TempDir()))
	if !s.ReviewGatesUnknown || len(s.Events) == 0 {
		t.Fatalf("unknown=%v events=%v errors=%v", s.ReviewGatesUnknown, s.Events, s.Errors)
	}
	var kinds []string
	for _, a := range s.Attention {
		kinds = append(kinds, a.Kind)
	}
	if strings.Join(kinds, ",") != AttentionStateError+","+AttentionGateUnknown {
		t.Fatalf("attention = %v", kinds)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"reviewGatesUnknown":true`) || !strings.Contains(string(data), `"kind":"review_gate_unknown"`) {
		t.Fatalf("JSON에 게이트 확인 불가 표시가 없음: %s", data)
	}
	var b strings.Builder
	if err := Render(&b, s, RenderOptions{Width: 200}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "review gate unknown") || !strings.Contains(b.String(), "open gates may be missing") {
		t.Fatalf("화면에 게이트 확인 불가 표시가 없음:\n%s", b.String())
	}

	ok := Collect(context.Background(), baseInput(t.TempDir(), t.TempDir()))
	if ok.ReviewGatesUnknown {
		t.Fatal("읽기에 문제가 없으면 표시하지 않아야 함")
	}
	if data, _ := json.Marshal(ok); strings.Contains(string(data), "reviewGatesUnknown") {
		t.Fatalf("정상이면 필드를 생략해야 함(기존 출력 유지): %s", data)
	}
}
