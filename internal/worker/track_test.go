package worker

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

var t0 = time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)

func ws(pairs ...string) []state.Worker {
	var out []state.Worker
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, state.Worker{Slug: pairs[i], Status: pairs[i+1], CLI: "claude", UpdatedAt: t0})
	}
	return out
}

func ptr(s string) *string { return &s }

func TestAddRespectsCapacity(t *testing.T) {
	cur := ws("a", StatusRunning, "b", StatusReview, "c", StatusWaiting, "d", StatusDone)
	_, w, err := Add(cur, state.Worker{Slug: "e", CLI: "codex"}, 3, t0)
	if err != nil || w.Status != StatusRunning {
		t.Fatalf("활성 2개 < 상한 3이면 진행: %+v, %v", w, err)
	}
	cur = append(cur, state.Worker{Slug: "x", Status: StatusBlocked})
	_, w, err = Add(cur, state.Worker{Slug: "e", CLI: "codex"}, 3, t0)
	if err != nil || w.Status != StatusWaiting {
		t.Fatalf("막힘도 세어 상한이면 대기: %+v, %v", w, err)
	}
	if !w.CreatedAt.Equal(t0) || w.UpdatedAt.Location() != time.UTC {
		t.Fatalf("시각 = %+v", w)
	}
}

func TestStatusesAndActive(t *testing.T) {
	got := strings.Join(Statuses(), ",")
	if got != "waiting,running,reviewing,review,blocked,done" {
		t.Fatalf("Statuses = %s", got)
	}
	active := map[string]bool{StatusRunning: true, StatusReviewing: true, StatusReview: true, StatusBlocked: true}
	for _, s := range Statuses() {
		if !ValidStatus(s) {
			t.Fatalf("%s는 정해진 상태여야 함", s)
		}
		if Active(s) != active[s] {
			t.Fatalf("Active(%s) = %v", s, Active(s))
		}
	}
	if StatusLabel(StatusReviewing) != "Agent review" || StatusLabel(StatusReview) != "Human review" {
		t.Fatalf("라벨 = %s / %s", StatusLabel(StatusReviewing), StatusLabel(StatusReview))
	}
}

func TestAddCountsReviewing(t *testing.T) {
	cur := ws("a", StatusRunning, "b", StatusReviewing, "c", StatusReview)
	if _, w, err := Add(cur, state.Worker{Slug: "e", CLI: "codex"}, 3, t0); err != nil || w.Status != StatusWaiting {
		t.Fatalf("에이전트 리뷰도 세어 상한이면 대기: %+v, %v", w, err)
	}
}

func TestStaleIncludesReviewing(t *testing.T) {
	items := Stale(ws("a", StatusReviewing), time.Hour, t0.Add(2*time.Hour))
	if len(items) != 1 || !strings.Contains(items[0].Reason, "Agent review") {
		t.Fatalf("에이전트 리뷰도 유휴 대상: %+v", items)
	}
}

func TestAddExistingSlug(t *testing.T) {
	cur := ws("a", StatusRunning, "d", StatusDone)
	if _, _, err := Add(cur, state.Worker{Slug: "a", CLI: "claude"}, 3, t0); !errors.Is(err, ErrWorkerExists) {
		t.Fatalf("진행 중 slug는 거부: %v", err)
	}
	next, w, err := Add(cur, state.Worker{Slug: "d", CLI: "claude"}, 3, t0)
	if err != nil || w.Status != StatusRunning || len(next) != 2 {
		t.Fatalf("완료된 slug는 새 기록으로: %+v %v", next, err)
	}
	if _, _, err := Add(cur, state.Worker{Slug: "z", CLI: "gemini"}, 3, t0); err == nil {
		t.Fatal("모르는 CLI는 거부")
	}
}

func TestUpdateTransitions(t *testing.T) {
	later := t0.Add(time.Hour)
	cases := []struct {
		name    string
		cur     []state.Worker
		slug    string
		to      string
		force   bool
		want    string
		wantErr error
	}{
		{name: "진행→사람 리뷰", cur: ws("a", StatusRunning), slug: "a", to: StatusReview, want: StatusReview},
		{name: "사람 리뷰→완료", cur: ws("a", StatusReview), slug: "a", to: StatusDone, want: StatusDone},
		{name: "진행→에이전트 리뷰", cur: ws("a", StatusRunning), slug: "a", to: StatusReviewing, want: StatusReviewing},
		{name: "에이전트 리뷰→사람 리뷰", cur: ws("a", StatusReviewing), slug: "a", to: StatusReview, want: StatusReview},
		{name: "에이전트 리뷰→진행(재작업)", cur: ws("a", StatusReviewing), slug: "a", to: StatusRunning, want: StatusRunning},
		{name: "에이전트 리뷰도 상한에 셈", cur: ws("a", StatusWaiting, "b", StatusRunning, "c", StatusReviewing), slug: "a", to: StatusRunning, wantErr: ErrAtCapacity},
		{name: "대기→에이전트 리뷰(상한)", cur: ws("a", StatusWaiting, "b", StatusRunning, "c", StatusBlocked), slug: "a", to: StatusReviewing, wantErr: ErrAtCapacity},
		{name: "진행→막힘", cur: ws("a", StatusRunning), slug: "a", to: StatusBlocked, want: StatusBlocked},
		{name: "완료→진행 거부", cur: ws("a", StatusDone), slug: "a", to: StatusRunning, wantErr: ErrTransition},
		{name: "완료→진행 --force", cur: ws("a", StatusDone), slug: "a", to: StatusRunning, force: true, want: StatusRunning},
		{name: "대기→진행(여유)", cur: ws("a", StatusWaiting, "b", StatusRunning), slug: "a", to: StatusRunning, want: StatusRunning},
		{name: "대기→진행(상한)", cur: ws("a", StatusWaiting, "b", StatusRunning, "c", StatusBlocked), slug: "a", to: StatusRunning, wantErr: ErrAtCapacity},
		{name: "대기→진행(상한, --force)", cur: ws("a", StatusWaiting, "b", StatusRunning, "c", StatusBlocked), slug: "a", to: StatusRunning, force: true, want: StatusRunning},
		{name: "활성 간 이동은 상한과 무관", cur: ws("a", StatusRunning, "b", StatusRunning), slug: "a", to: StatusReview, want: StatusReview},
		{name: "진행→대기(내리기)", cur: ws("a", StatusRunning), slug: "a", to: StatusWaiting, want: StatusWaiting},
		{name: "없는 slug", cur: ws("a", StatusRunning), slug: "zz", to: StatusDone, wantErr: ErrWorkerNotFound},
		{name: "모르는 상태", cur: ws("a", StatusRunning), slug: "a", to: "paused", wantErr: ErrUnknownStatus},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, w, err := Update(tc.cur, tc.slug, Change{Status: ptr(tc.to)}, 2, tc.force, later)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil || w.Status != tc.want || !w.UpdatedAt.Equal(later) {
				t.Fatalf("결과 = %+v, %v", w, err)
			}
		})
	}
}

func TestUpdateTouchAndSession(t *testing.T) {
	cur := ws("a", StatusDone)
	later := t0.Add(time.Hour)
	next, w, err := Update(cur, "a", Change{}, 1, false, later)
	if err != nil || !w.UpdatedAt.Equal(later) || w.Status != StatusDone {
		t.Fatalf("바꿀 값이 없으면 갱신 시각만: %+v %v", w, err)
	}
	if !cur[0].UpdatedAt.Equal(t0) {
		t.Fatal("입력 목록을 바꾸면 안 됨")
	}
	_, w, err = Update(next, "a", Change{Session: ptr("sess-1")}, 1, false, later)
	if err != nil || w.Session != "sess-1" {
		t.Fatalf("세션 = %+v %v", w, err)
	}
}

func TestRemove(t *testing.T) {
	cur := ws("a", StatusDone, "b", StatusRunning)
	next, err := Remove(cur, "a", false)
	if err != nil || len(next) != 1 || next[0].Slug != "b" {
		t.Fatalf("완료 기록 삭제: %+v %v", next, err)
	}
	if _, err := Remove(cur, "b", false); !errors.Is(err, ErrTransition) {
		t.Fatalf("진행 중은 --force 필요: %v", err)
	}
	if next, err := Remove(cur, "b", true); err != nil || len(next) != 1 {
		t.Fatalf("--force: %+v %v", next, err)
	}
	if _, err := Remove(cur, "zz", true); !errors.Is(err, ErrWorkerNotFound) {
		t.Fatalf("없는 slug: %v", err)
	}
}

func TestStale(t *testing.T) {
	now := t0.Add(3 * time.Hour)
	cur := []state.Worker{
		{Slug: "fresh", Status: StatusRunning, UpdatedAt: now.Add(-30 * time.Minute)},
		{Slug: "old-run", Status: StatusRunning, UpdatedAt: now.Add(-150 * time.Minute)},
		{Slug: "old-block", Status: StatusBlocked, UpdatedAt: now.Add(-3 * time.Hour)},
		{Slug: "old-wait", Status: StatusWaiting, UpdatedAt: now.Add(-5 * time.Hour)},
		{Slug: "done", Status: StatusDone, UpdatedAt: now.Add(-10 * time.Minute)},
	}
	got := Stale(cur, 2*time.Hour, now)
	var slugs []string
	for _, s := range got {
		slugs = append(slugs, s.Slug)
	}
	if strings.Join(slugs, ",") != "old-block,old-run,done" {
		t.Fatalf("stale = %v", slugs)
	}
	if !strings.Contains(got[1].Reason, "2h 30m") {
		t.Fatalf("이유 = %q", got[1].Reason)
	}
}

func TestFormatIdle(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Second: "under 1m", 5 * time.Minute: "5m", 2 * time.Hour: "2h", 125 * time.Minute: "2h 5m",
	} {
		if got := FormatIdle(d); got != want {
			t.Errorf("FormatIdle(%v) = %q, want %q", d, got, want)
		}
	}
}

// TestConcurrentAddRespectsCapacity는 여러 세션이 동시에 add해도 같은 잠금 안에서 개수를
// 확인하므로 진행 상태가 상한을 넘지 않는지 확인한다.
func TestConcurrentAddRespectsCapacity(t *testing.T) {
	dir := t.TempDir()
	const n, max = 12, 3
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- state.Open(dir).UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
				next, _, err := Add(cur, state.Worker{Slug: fmt.Sprintf("w%02d", i), CLI: "claude"}, max, t0)
				return next, err
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := state.Open(dir).ListWorkers()
	if err != nil {
		t.Fatal(err)
	}
	running := 0
	for _, w := range got {
		if w.Status == StatusRunning {
			running++
		}
	}
	if len(got) != n || running != max {
		t.Fatalf("기록 %d개 중 진행 %d개, want %d개 중 %d개", len(got), running, n, max)
	}
}

func TestUpdateModelAndPID(t *testing.T) {
	pid := 4242
	_, w, err := Update(ws("a", StatusRunning), "a", Change{Model: ptr("opus"), PID: &pid}, 3, false, t0)
	if err != nil || w.Model != "opus" || w.PID != 4242 {
		t.Fatalf("모델·PID = %+v %v", w, err)
	}
	zero := 0
	next, _, _ := Update([]state.Worker{w}, "a", Change{PID: &zero}, 3, false, t0)
	if next[0].PID != 0 || next[0].Model != "opus" {
		t.Fatalf("PID만 지워야 함: %+v", next[0])
	}
}
