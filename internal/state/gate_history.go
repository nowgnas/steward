package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// gateHistoryFile은 이벤트 로그 회전으로 지워질 세대에서 리뷰 게이트 판정에 필요한 이벤트만 옮겨 둔 파일이다.
// events.jsonl은 한 세대(events.jsonl.1)만 남기므로, 이 파일이 없으면 판정 뒤 로그가 두 번 돌아갈 때 열린 게이트가
// 사라진다. 회전하지 않는 대신 slug마다 마지막 판정과 그 뒤 정리 이벤트만 남기고, 다시 열리지 않게 닫힌 지
// GateHistoryRetention이 지난 판정은 지워(PruneGateEvents) 크기를 묶는다.
// 쓰기·읽기 모두 events.jsonl 잠금 안에서 한다(회전과 같은 잠금이라 회전 중간 상태를 읽지 않음).
const gateHistoryFile = "review-gates.json"

type gateHistoryDoc struct {
	Version int     `json:"version"`
	Events  []Event `json:"events"`
}

// KeepGateEvents는 events(오래된 순)에서 리뷰 게이트 판정(status의 reviewGates)에 영향을 주는 이벤트만 남긴다.
// slug마다 마지막 판정이 통과가 아니면 그 판정과, 그 뒤의 마지막 review_dismissed·worker_removed·done으로 바뀐
// worker_updated만 남긴다. dismiss가 있으면 reviewGates는 워커 정리 이벤트를 보지 않으므로 판정과 dismiss만 남긴다.
// 이벤트에서도 reviewGates가 읽는 필드(version·at·type·slug·status·detail)만 남긴다.
// reviewGates는 이 셋을 각각 마지막 것만 보고 새 판정이 나오면 모두 버리므로,
// KeepGateEvents(X) 뒤에 Y를 이어 읽은 결과는 X 뒤에 Y를 읽은 결과와 같다. 같은 이벤트가 두 번 들어와도 결과는 같다.
// 판정 규칙(internal/status/gate.go)을 바꾸면 여기도 함께 맞춘다.
func KeepGateEvents(events []Event) []Event {
	bySlug := lastGateEvents(events)
	var groups [][]Event
	for _, k := range bySlug {
		if k.verdict.Type == EventReviewPassed {
			continue // 통과면 게이트가 없고, 뒤의 정리 이벤트도 판정 없이는 쓰이지 않는다.
		}
		g := []Event{gateFields(*k.verdict)}
		after := []*Event{k.dismissed, k.removed, k.done}
		if k.dismissed != nil {
			// dismiss는 그 판정에서 가장 먼저 보는 닫힘 이유이고 새 판정 전에는 사라지지 않는다.
			after = after[:1]
		}
		for _, e := range after {
			if e != nil {
				g = append(g, gateFields(*e))
			}
		}
		sort.SliceStable(g[1:], func(i, j int) bool { return g[1+i].At.Before(g[1+j].At) })
		groups = append(groups, g)
	}
	// 판정 시각 순(같으면 slug 순)으로 두어 결과가 map 순서에 따라 바뀌지 않게 한다.
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i][0], groups[j][0]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		return a.Slug < b.Slug
	})
	var out []Event
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// gateEvents는 slug 하나의 마지막 판정과 그 뒤 reviewGates가 보는 정리 이벤트(각각 마지막 것)다.
type gateEvents struct {
	verdict                  *Event
	dismissed, removed, done *Event
}

// lastGateEvents는 events(오래된 순)를 reviewGates와 같은 규칙으로 slug별 gateEvents로 묶는다.
func lastGateEvents(events []Event) map[string]*gateEvents {
	bySlug := map[string]*gateEvents{}
	for i := range events {
		e := &events[i]
		if e.Slug == "" {
			continue
		}
		k := bySlug[e.Slug]
		switch e.Type {
		case EventReviewPassed, EventReviewFailed, EventReviewUnknown:
			bySlug[e.Slug] = &gateEvents{verdict: e}
		case EventReviewDismissed:
			if k != nil {
				k.dismissed = e
			}
		case EventWorkerRemoved:
			if k != nil {
				k.removed = e
			}
		case EventWorkerUpdated:
			// reviewGates와 같이 상태가 실제로 done으로 바뀐 갱신(Detail 있음)만 done 전환이다.
			if k != nil && e.Status == workerStatusDone && e.Detail != "" {
				k.done = e
			}
		}
	}
	return bySlug
}

// workerStatusDone은 worker.StatusDone이다(worker가 state를 가져와 상수를 못 씀).
const workerStatusDone = "done"

// GateHistoryRetention은 review-gates.json에 다시 열리지 않는 닫힌 판정을 남기는 기간이다. 닫힌 지(reviewGates의
// closedAt) 이 기간이 지난 판정은 회전 때 지운다(PruneGateEvents).
const GateHistoryRetention = 90 * 24 * time.Hour

// PruneGateEvents는 KeepGateEvents의 결과에서 다시 열릴 수 없게 닫힌 판정 중 닫힌 지 GateHistoryRetention이 지난
// 판정의 이벤트를 뺀다. 판정 규칙은 reviewGates(internal/status/gate.go)와 같다(바꾸면 여기도 맞춘다).
//
// 지우는 것은 이벤트만으로 닫힘이 정해져 워커 기록이 나중에 어떻게 바뀌어도 닫힌 채인 경우뿐이다.
//   - review dismiss 뒤(dismissed): 워커 기록과 상관없이 닫힘.
//   - worker remove 뒤 워커 기록이 없거나 그 뒤에 새로 만든 기록만 있음(worker_removed·superseded): 기록을 새로
//     만들면 생성 시각이 remove 뒤라 superseded가 된다.
//
// worker_done은 워커를 done에서 되돌리면, expired는 같은 slug로 워커를 등록하면 다시 열리므로 지우지 않는다.
// 회전은 workers.json 잠금 없이 워커 기록을 읽으므로(workers가 직전 기록일 수 있음) 워커 상태에 기대는 닫힘을
// 지우면 동시에 되돌린 워커의 게이트를 잃는다. workers로는 remove보다 먼저 만든 같은 slug 기록이 남아 있는지(그런
// 기록은 remove 전부터 있었으므로 직전 기록에도 있다)와 superseded의 닫힌 시각만 본다. 직전 기록이라 새로 만든
// 기록을 못 보면 remove 시각으로 정할 뿐 닫힌 것은 같다. workersKnown이 거짓이면(읽지 못함) dismissed만 지운다.
func PruneGateEvents(events []Event, workers []Worker, workersKnown bool, now time.Time) []Event {
	cutoff := now.Add(-GateHistoryRetention)
	byWorker := make(map[string]Worker, len(workers))
	for _, w := range workers {
		byWorker[w.Slug] = w
	}
	drop := map[string]bool{}
	for slug, k := range lastGateEvents(events) {
		if k.verdict.Type == EventReviewPassed {
			continue
		}
		switch {
		case k.dismissed != nil:
			drop[slug] = k.dismissed.At.Before(cutoff)
		case k.removed != nil && workersKnown:
			closedAt := k.removed.At // worker_removed
			if w, ok := byWorker[slug]; ok {
				if w.CreatedAt.Before(k.removed.At) {
					continue // remove 전부터 있던 기록: reviewGates는 워커 상태로 정함
				}
				closedAt = w.CreatedAt // superseded
			}
			drop[slug] = closedAt.Before(cutoff)
		}
	}
	out := make([]Event, 0, len(events))
	for _, e := range events {
		if !drop[e.Slug] {
			out = append(out, e)
		}
	}
	if len(out) == len(events) {
		return events
	}
	return out
}

// gateFields는 reviewGates가 읽는 필드만 남긴다(review-gates.json 크기를 줄임).
func gateFields(e Event) Event {
	return Event{Version: e.Version, At: e.At, Type: e.Type, Slug: e.Slug, Status: e.Status, Detail: e.Detail}
}

// readGateHistory는 gateHistoryFile의 이벤트를 읽는다. events.jsonl 잠금 안에서 불러야 한다.
// 파일이 없으면(이 기능 전 상태 폴더, 아직 두 번째 회전 전) 비어 있다.
// 파일 version은 맞는데 이벤트 단위로 version이 다르거나 type이 빈 항목이 있으면, 그 항목의 판정이 빠졌을 수 있으므로
// 손상된 파일과 같게 다룬다: quarantine이 아니면 읽을 수 있는 이벤트와 함께 ErrCorrupt를 돌려주고(상태 뷰는
// ErrGateHistory로 알림), quarantine이면 파일을 옮기고 ErrCorrupt를 돌려준다(그 뒤로는 옮긴 파일이 남은 동안 알림).
func (s *Store) readGateHistory(quarantine bool) ([]Event, error) {
	var doc gateHistoryDoc
	if err := s.read(gateHistoryFile, &doc, quarantine); err != nil {
		return nil, err
	}
	out := doc.Events[:0]
	dropped := 0
	for _, e := range doc.Events {
		if e.Version == schemaVersion && e.Type != "" {
			out = append(out, e)
		} else {
			dropped++
		}
	}
	if dropped == 0 {
		return out, nil
	}
	cause := fmt.Sprintf("이벤트 %d건의 version이 다르거나 type이 비어 있습니다", dropped)
	if quarantine {
		return nil, s.quarantine(gateHistoryFile, cause)
	}
	return out, fmt.Errorf("%w(%s): %s. 이 파일을 쓰는 steward 명령이 실행되면 %s.corrupt-<UTC시각>으로 옮겨집니다",
		ErrCorrupt, filepath.Join(s.dir, gateHistoryFile), cause, gateHistoryFile)
}

// carryGateHistory는 곧 지워질 events.jsonl.1의 게이트 이벤트를 gateHistoryFile에 합친다. 회전 직전
// events.jsonl 배타 잠금 안에서 부른다. 실패하면 회전하지 않아야 한다(돌리면 그 판정이 사라짐).
// 합친 뒤 회전 전에 멈춰도 다음 회전에서 같은 이벤트를 다시 합칠 뿐 결과는 같다(KeepGateEvents).
func (s *Store) carryGateHistory() error {
	old, err := readIfExists(filepath.Join(s.dir, eventsFile+".1"))
	if err != nil {
		return err
	}
	dropping := parseEvents(old)
	if len(dropping) == 0 {
		return nil
	}
	prev, err := s.readGateHistory(true)
	if err != nil {
		return err
	}
	next := KeepGateEvents(append(prev, dropping...))
	// 닫힌 판정의 보관 상한. 워커 기록은 잠금 없이 읽는다(events 잠금 안에서 workers 잠금을 기다리면 워커 갱신과
	// 잠금 순서가 엇갈릴 수 있음). 그래서 PruneGateEvents는 워커 상태에 기대는 닫힘을 지우지 않는다.
	workers, err := s.PeekWorkers()
	next = PruneGateEvents(next, workers, err == nil, time.Now())
	if next == nil {
		next = []Event{}
	}
	if err := s.writeAtomic(gateHistoryFile, gateHistoryDoc{Version: schemaVersion, Events: next}); err != nil {
		return fmt.Errorf("리뷰 게이트 기록을 옮기지 못했습니다: %w", err)
	}
	return nil
}

// ListEventsWithGateHistory는 ListEvents(0)과 같은 이벤트와, 그보다 앞서 회전으로 지워진 세대에서 옮겨 둔
// 리뷰 게이트 이벤트(history)를 한 잠금 안에서 함께 읽는다. 게이트 판정에는 append(history, events...)를 쓴다.
// history를 다 읽지 못하면 읽은 만큼(events는 그대로)과 함께 ErrGateHistory를 감싼 오류를 돌려준다(상태 뷰가 이벤트까지
// 잃지 않게). 이때 게이트 판정은 빠진 것이 있을 수 있어 확정할 수 없다. 손상돼 옮겨 둔(quarantine) 기록이 남아
// 있는 경우도 같다: 그 안의 판정은 다시 읽지 않으므로, 사람이 확인하고 그 파일을 지울 때까지 오류로 둔다.
func (s *Store) ListEventsWithGateHistory() (history, events []Event, err error) {
	if err := s.withLock(eventsFile, syscall.LOCK_SH, func() error {
		history, events, err = s.listWithGateHistoryLocked()
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("이벤트 로그를 읽을 수 없습니다: %w", err)
	}
	return history, events, err
}

// listWithGateHistoryLocked는 ListEventsWithGateHistory의 본체다. events.jsonl 잠금 안에서 부른다.
func (s *Store) listWithGateHistoryLocked() (history, events []Event, err error) {
	path := filepath.Join(s.dir, eventsFile)
	cur, err := readIfExists(path)
	if err != nil {
		return nil, nil, fmt.Errorf("이벤트 로그를 읽을 수 없습니다: %w", err)
	}
	old, err := readIfExists(path + ".1")
	if err != nil {
		return nil, nil, fmt.Errorf("이벤트 로그를 읽을 수 없습니다: %w", err)
	}
	history, histErr := s.readGateHistory(false)
	if histErr == nil {
		histErr = s.quarantinedGateHistory()
	}
	events = append(parseEvents(old), parseEvents(cur)...)
	if histErr != nil {
		return history, events, fmt.Errorf("%w: %w", ErrGateHistory, histErr)
	}
	return history, events, nil
}

// EventLog는 WithEventLog가 쥔 events.jsonl 배타 잠금 안에서만 쓰는 핸들이다. 잠금을 다시 잡지 않으므로
// fn 밖으로 꺼내 쓰지 않는다.
type EventLog struct{ s *Store }

// WithEventLog는 events.jsonl 배타 잠금을 쥔 채 fn을 실행한다. 이벤트를 읽고 판단한 뒤 그 결과를 이벤트로 남기는
// 사이에 다른 이벤트(예: review check 판정)가 끼지 않아야 할 때 쓴다.
// 잠금 순서: fn 안에서는 workers.json 잠금(UpdateWorkers)을 잡아도 된다. 반대로 workers.json 등 다른 상태 잠금을
// 쥔 채 events.jsonl 잠금을 잡는 경로는 만들지 않는다(교착). fn 안에서 AppendEvent·ListEvents처럼 events.jsonl
// 잠금을 다시 잡는 메서드를 부르면 같은 프로세스 안에서도 막힌다. 대신 EventLog의 메서드를 쓴다.
func (s *Store) WithEventLog(fn func(*EventLog) error) error {
	return s.withLock(eventsFile, syscall.LOCK_EX, func() error { return fn(&EventLog{s: s}) })
}

// ListWithGateHistory는 잠금 안에서 ListEventsWithGateHistory와 같은 결과를 돌려준다.
func (l *EventLog) ListWithGateHistory() (history, events []Event, err error) {
	return l.s.listWithGateHistoryLocked()
}

// Append는 잠금 안에서 AppendEvent와 같이 이벤트 한 줄을 더한다.
func (l *EventLog) Append(e Event) error {
	line, err := eventLine(e)
	if err != nil {
		return err
	}
	return l.s.appendLineLocked(line)
}

// ErrGateHistory는 review-gates.json을 다 읽지 못해 리뷰 게이트 판정을 확정할 수 없다는 뜻이다.
var ErrGateHistory = errors.New("리뷰 게이트 기록을 읽을 수 없습니다")

// quarantinedGateHistory는 손상돼 옮겨 둔 review-gates.json이 있으면 오류를 돌려준다. 회전 때 손상된 기록을 옮긴 뒤에는
// 새 기록이 빈 채로 다시 시작하므로, 그 파일이 남아 있는 동안은 예전 판정이 빠졌을 수 있다.
func (s *Store) quarantinedGateHistory() error {
	// filepath.Glob은 폴더 경로의 [ ] * ? 도 패턴으로 읽어, 그런 글자가 든 상태 폴더에서는 옮긴 파일을 놓친다.
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), gateHistoryFile+".corrupt-") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil
	}
	return fmt.Errorf("손상돼 옮긴 기록(%s)의 판정은 반영되지 않습니다. 내용을 확인한 뒤 그 파일을 지우세요", strings.Join(names, ", "))
}
