package worker

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

// 워커 상태.
const (
	StatusWaiting   = "waiting"   // 대기: 동시 워커 상한 때문에 아직 띄우지 않음
	StatusRunning   = "running"   // 진행
	StatusReviewing = "reviewing" // 에이전트 리뷰: 다른 계열 에이전트가 교차 리뷰 중(사람이 볼 일 없음)
	StatusReview    = "review"    // 사람 리뷰: 사람의 확인·리뷰를 기다림
	StatusBlocked   = "blocked"   // 막힘: 사람의 판단을 기다림
	StatusDone      = "done"      // 완료
)

// Statuses는 상태 목록(진행 순서)이다.
func Statuses() []string {
	return []string{StatusWaiting, StatusRunning, StatusReviewing, StatusReview, StatusBlocked, StatusDone}
}

var statusLabels = map[string]string{
	StatusWaiting: "Waiting", StatusRunning: "Running", StatusReviewing: "Agent review", StatusReview: "Human review",
	StatusBlocked: "Blocked", StatusDone: "Done",
}

// StatusLabel은 상태의 표시 이름이다.
func StatusLabel(s string) string {
	if l, ok := statusLabels[s]; ok {
		return l
	}
	return s
}

// Active는 동시 워커 상한에 들어가는 상태인지 본다. 리뷰(에이전트·사람)·막힘도 세션이 살아 있으므로 센다.
func Active(status string) bool {
	switch status {
	case StatusRunning, StatusReviewing, StatusReview, StatusBlocked:
		return true
	}
	return false
}

var (
	// ErrUnknownStatus는 정해진 상태가 아닌 값이다(사용법 오류).
	ErrUnknownStatus = errors.New("알 수 없는 상태")
	// ErrWorkerExists는 같은 slug의 진행 중 기록이 이미 있는 경우다.
	ErrWorkerExists = errors.New("같은 slug의 워커 기록이 이미 있습니다")
	// ErrWorkerNotFound는 slug의 기록이 없는 경우다.
	ErrWorkerNotFound = errors.New("워커 기록이 없습니다")
	// ErrTransition은 --force 없이 허용하지 않는 상태 전이다.
	ErrTransition = errors.New("허용하지 않는 상태 전이입니다")
	// ErrAtCapacity는 대기 워커를 올리려는데 동시 워커 상한에 닿은 경우다.
	ErrAtCapacity = errors.New("동시 워커 상한에 닿았습니다")
)

// ValidStatus는 s가 정해진 상태인지 본다.
func ValidStatus(s string) bool {
	_, ok := statusLabels[s]
	return ok
}

func activeCount(ws []state.Worker, except string) int {
	n := 0
	for _, w := range ws {
		if w.Slug != except && Active(w.Status) {
			n++
		}
	}
	return n
}

// Add는 새 워커 기록을 더한다. 활성 워커가 max보다 적으면 진행, 아니면 대기로 기록한다.
// 같은 slug가 완료 상태면 새 기록으로 바꾸고, 그 밖의 상태면 ErrWorkerExists다.
func Add(cur []state.Worker, w state.Worker, max int, now time.Time) ([]state.Worker, state.Worker, error) {
	if !config.IsKnownCLI(w.CLI) {
		return nil, state.Worker{}, fmt.Errorf("알 수 없는 CLI: %q (가능한 값: %s)", w.CLI, strings.Join(config.KnownCLIs(), ", "))
	}
	if !ValidEffort(w.Effort) {
		return nil, state.Worker{}, fmt.Errorf("%w: %q (가능한 값: %s)", ErrUnknownEffort, w.Effort, strings.Join(Efforts(), ", "))
	}
	now = now.UTC().Truncate(time.Second)
	next := make([]state.Worker, 0, len(cur)+1)
	for _, c := range cur {
		if c.Slug == w.Slug {
			if c.Status != StatusDone {
				return nil, state.Worker{}, fmt.Errorf("%w: %s(%s). 상태를 바꾸려면 steward worker update", ErrWorkerExists, c.Slug, StatusLabel(c.Status))
			}
			continue // 완료된 이전 기록은 새 기록으로 바꾼다
		}
		next = append(next, c)
	}
	w.Status = StatusRunning
	if activeCount(next, "") >= max {
		w.Status = StatusWaiting
	}
	w.CreatedAt, w.UpdatedAt = now, now
	return append(next, w), w, nil
}

// Change는 Update로 바꿀 값이다. nil이면 그대로 둔다.
type Change struct {
	Status  *string
	Session *string
	Model   *string
	// Effort는 바꿀 effort다. 빈 문자열이면 지운다(CLI 기본값).
	Effort *string
	// PID는 worker run이 띄운 프로세스 번호다(0이면 지움).
	PID *int
}

// Update는 slug의 기록을 바꾸고 갱신 시각을 now로 둔다. 바꿀 값이 없으면 갱신 시각만 바꾼다(살아 있음 표시).
//   - 완료에서 다른 상태로 되돌리려면 force가 필요하다.
//   - 대기·완료에서 활성 상태(진행·에이전트 리뷰·사람 리뷰·막힘)로 올릴 때 상한에 닿았으면 force가 필요하다.
func Update(cur []state.Worker, slug string, ch Change, max int, force bool, now time.Time) ([]state.Worker, state.Worker, error) {
	if ch.Status != nil && !ValidStatus(*ch.Status) {
		return nil, state.Worker{}, fmt.Errorf("%w: %q (가능한 값: %s)", ErrUnknownStatus, *ch.Status, strings.Join(Statuses(), ", "))
	}
	idx := -1
	for i, c := range cur {
		if c.Slug == slug {
			idx = i
		}
	}
	if idx < 0 {
		return nil, state.Worker{}, fmt.Errorf("%w: %s (steward worker add로 먼저 기록하세요)", ErrWorkerNotFound, slug)
	}
	w := cur[idx]
	if ch.Status != nil && *ch.Status != w.Status {
		to := *ch.Status
		if w.Status == StatusDone && !force {
			return nil, state.Worker{}, fmt.Errorf("%w: %s는 이미 완료입니다(%s로 되돌리려면 --force)", ErrTransition, slug, StatusLabel(to))
		}
		if Active(to) && !Active(w.Status) && activeCount(cur, slug) >= max && !force {
			return nil, state.Worker{}, fmt.Errorf("%w(%d개): %s를 %s(으)로 올릴 수 없습니다. 다른 워커를 끝내거나 --force", ErrAtCapacity, max, slug, StatusLabel(to))
		}
		w.Status = to
	}
	if ch.Session != nil {
		w.Session = *ch.Session
	}
	if ch.Model != nil {
		w.Model = *ch.Model
	}
	if ch.Effort != nil {
		if !ValidEffort(*ch.Effort) {
			return nil, state.Worker{}, fmt.Errorf("%w: %q (가능한 값: %s)", ErrUnknownEffort, *ch.Effort, strings.Join(Efforts(), ", "))
		}
		w.Effort = *ch.Effort
	}
	if ch.PID != nil {
		w.PID = *ch.PID
	}
	w.UpdatedAt = now.UTC().Truncate(time.Second)
	next := append([]state.Worker(nil), cur...)
	next[idx] = w
	return next, w, nil
}

// Remove는 slug의 기록을 지운다. 완료가 아니면 force가 필요하다.
func Remove(cur []state.Worker, slug string, force bool) ([]state.Worker, error) {
	next := make([]state.Worker, 0, len(cur))
	found := false
	for _, c := range cur {
		if c.Slug != slug {
			next = append(next, c)
			continue
		}
		found = true
		if c.Status != StatusDone && !force {
			return nil, fmt.Errorf("%w: %s는 %s 상태입니다(완료가 아닌 기록을 지우려면 --force)", ErrTransition, slug, StatusLabel(c.Status))
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: %s", ErrWorkerNotFound, slug)
	}
	return next, nil
}

// StaleItem은 정리를 검토할 워커와 그 이유다.
type StaleItem struct {
	state.Worker
	Reason string        `json:"reason"`
	Idle   time.Duration `json:"-"`
}

// Stale은 완료됐거나 활성 상태인데 idle 넘게 갱신되지 않은 워커를 오래된 순으로 돌려준다.
// 대기 워커는 세션이 없으므로 넣지 않는다. 아무것도 종료하지 않는다(판단은 사람).
func Stale(cur []state.Worker, idle time.Duration, now time.Time) []StaleItem {
	var out []StaleItem
	for _, w := range cur {
		d := now.Sub(w.UpdatedAt)
		switch {
		case w.Status == StatusDone:
			out = append(out, StaleItem{Worker: w, Idle: d, Reason: "done (session and worktree can be cleaned up)"})
		case Active(w.Status) && d > idle:
			out = append(out, StaleItem{Worker: w, Idle: d, Reason: fmt.Sprintf("%s for %s without update", StatusLabel(w.Status), FormatIdle(d))})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.Before(out[j].UpdatedAt) })
	return out
}

// FormatIdle은 경과 시간을 "1h 5m" 형식으로 보여 준다.
func FormatIdle(d time.Duration) string {
	if d < time.Minute {
		return "under 1m"
	}
	d = d.Truncate(time.Minute)
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h == 0:
		return fmt.Sprintf("%dm", m)
	case m == 0:
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}
