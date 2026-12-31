package state

import (
	"fmt"
	"path/filepath"
	"sort"
	"syscall"
)

// gateHistoryFile은 이벤트 로그 회전으로 지워질 세대에서 리뷰 게이트 판정에 필요한 이벤트만 옮겨 둔 파일이다.
// events.jsonl은 한 세대(events.jsonl.1)만 남기므로, 이 파일이 없으면 판정 뒤 로그가 두 번 돌아갈 때 열린 게이트가
// 사라진다. 회전하지 않는 대신 slug마다 마지막 판정과 그 뒤 정리 이벤트만 남겨 크기를 묶는다.
// 쓰기·읽기 모두 events.jsonl 잠금 안에서 한다(회전과 같은 잠금이라 회전 중간 상태를 읽지 않음).
const gateHistoryFile = "review-gates.json"

type gateHistoryDoc struct {
	Version int     `json:"version"`
	Events  []Event `json:"events"`
}

// KeepGateEvents는 events(오래된 순)에서 리뷰 게이트 판정(status의 reviewGates)에 영향을 주는 이벤트만 남긴다.
// slug마다 마지막 판정이 통과가 아니면 그 판정과, 그 뒤의 마지막 review_dismissed·worker_removed·done으로 바뀐
// worker_updated만 남긴다. reviewGates는 이 셋을 각각 마지막 것만 보고 새 판정이 나오면 모두 버리므로,
// KeepGateEvents(X) 뒤에 Y를 이어 읽은 결과는 X 뒤에 Y를 읽은 결과와 같다. 같은 이벤트가 두 번 들어와도 결과는 같다.
// 판정 규칙(internal/status/gate.go)을 바꾸면 여기도 함께 맞춘다.
func KeepGateEvents(events []Event) []Event {
	type kept struct {
		verdict                  *Event
		dismissed, removed, done *Event
	}
	bySlug := map[string]*kept{}
	for i := range events {
		e := &events[i]
		if e.Slug == "" {
			continue
		}
		k := bySlug[e.Slug]
		switch e.Type {
		case EventReviewPassed, EventReviewFailed, EventReviewUnknown:
			bySlug[e.Slug] = &kept{verdict: e}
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
			if k != nil && e.Status == "done" && e.Detail != "" { // worker.StatusDone(worker가 state를 가져와 상수를 못 씀)
				k.done = e
			}
		}
	}
	var groups [][]Event
	for _, k := range bySlug {
		if k.verdict.Type == EventReviewPassed {
			continue // 통과면 게이트가 없고, 뒤의 정리 이벤트도 판정 없이는 쓰이지 않는다.
		}
		g := []Event{*k.verdict}
		for _, e := range []*Event{k.dismissed, k.removed, k.done} {
			if e != nil {
				g = append(g, *e)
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

// readGateHistory는 gateHistoryFile의 이벤트를 읽는다. events.jsonl 잠금 안에서 불러야 한다.
// 파일이 없으면(이 기능 전 상태 폴더, 아직 두 번째 회전 전) 비어 있다.
func (s *Store) readGateHistory(quarantine bool) ([]Event, error) {
	var doc gateHistoryDoc
	if err := s.read(gateHistoryFile, &doc, quarantine); err != nil {
		return nil, err
	}
	out := doc.Events[:0]
	for _, e := range doc.Events {
		if e.Version == schemaVersion && e.Type != "" {
			out = append(out, e)
		}
	}
	return out, nil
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
// history 파일을 읽지 못하면 events는 그대로 돌려주고 오류를 함께 돌려준다(상태 뷰가 이벤트까지 잃지 않게).
func (s *Store) ListEventsWithGateHistory() (history, events []Event, err error) {
	var cur, old []byte
	var histErr error
	err = s.withLock(eventsFile, syscall.LOCK_SH, func() error {
		path := filepath.Join(s.dir, eventsFile)
		var err error
		if cur, err = readIfExists(path); err != nil {
			return err
		}
		if old, err = readIfExists(path + ".1"); err != nil {
			return err
		}
		history, histErr = s.readGateHistory(false)
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("이벤트 로그를 읽을 수 없습니다: %w", err)
	}
	events = append(parseEvents(old), parseEvents(cur)...)
	if histErr != nil {
		return nil, events, fmt.Errorf("리뷰 게이트 기록을 읽을 수 없습니다: %w", histErr)
	}
	return history, events, nil
}
