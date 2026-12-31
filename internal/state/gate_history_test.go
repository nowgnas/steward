package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestGateHistorySurvivesRotation은 이슈 #111: 판정 뒤 이벤트 로그가 여러 번 돌아가도(한 세대만 남음) 통과하지 않은
// 판정과 그 뒤 dismiss는 review-gates.json에 남고, 통과한 slug와 게이트와 무관한 이벤트는 남지 않는지 본다.
func TestGateHistorySurvivesRotation(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 400
	t.Cleanup(func() { maxEventsBytes = old })
	s := Open(t.TempDir())
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	add := func(e Event) {
		t.Helper()
		at = at.Add(time.Second)
		e.At = at
		if err := s.AppendEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	add(Event{Type: EventReviewFailed, Slug: "open"})
	add(Event{Type: EventReviewUnknown, Slug: "closed"})
	add(Event{Type: EventReviewDismissed, Slug: "closed", Detail: "사람이 직접 리뷰"})
	add(Event{Type: EventReviewFailed, Slug: "passed"})
	add(Event{Type: EventReviewPassed, Slug: "passed"})
	for i := 0; i < 30; i++ {
		add(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("w%d", i), Status: "running"})
	}
	all, err := s.ListEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if e.Type == EventReviewFailed {
			t.Fatalf("테스트 전제: 판정이 events.jsonl·.1에서 이미 지워졌어야 함: %+v", all)
		}
	}
	history, events, err := s.ListEventsWithGateHistory()
	if err != nil {
		t.Fatal(err)
	}
	if slugsOf(events) != slugsOf(all) {
		t.Fatalf("events는 ListEvents(0)과 같아야 함: %s / %s", slugsOf(events), slugsOf(all))
	}
	var got []string
	for _, e := range history {
		got = append(got, e.Type+":"+e.Slug+":"+e.Detail)
	}
	want := "review_failed:open:,review_unknown:closed:,review_dismissed:closed:사람이 직접 리뷰"
	if strings.Join(got, ",") != want {
		t.Fatalf("history = %v, want %s", got, want)
	}
	if fi, err := os.Stat(filepath.Join(s.Dir(), gateHistoryFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("review-gates.json: %v %v", fi, err)
	}
}

// TestGateHistoryMissingFile은 이 기능 전 상태 폴더(review-gates.json 없음)를 그대로 읽는지 본다.
func TestGateHistoryMissingFile(t *testing.T) {
	s := Open(t.TempDir())
	if err := s.AppendEvent(Event{Type: EventReviewFailed, Slug: "a"}); err != nil {
		t.Fatal(err)
	}
	history, events, err := s.ListEventsWithGateHistory()
	if err != nil || len(history) != 0 || slugsOf(events) != "a" {
		t.Fatalf("history=%v events=%v err=%v", history, events, err)
	}
}

// TestGateHistoryUnknownVersionBlocksRotation은 새 버전 steward가 쓴 review-gates.json을 덮어쓰지 않고, 그 대신
// 돌리지도 않아 지울 세대의 판정을 잃지 않는지 본다. 읽기는 이벤트를 그대로 돌려주고 오류를 함께 낸다.
func TestGateHistoryUnknownVersionBlocksRotation(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 300
	t.Cleanup(func() { maxEventsBytes = old })
	s := Open(t.TempDir())
	future := []byte(`{"version":99,"events":[]}` + "\n")
	if err := os.WriteFile(filepath.Join(s.Dir(), gateHistoryFile), future, 0o600); err != nil {
		t.Fatal(err)
	}
	var appendErr error
	for i := 0; i < 20 && appendErr == nil; i++ {
		appendErr = s.AppendEvent(Event{Type: EventReviewFailed, Slug: fmt.Sprintf("s%d", i)})
	}
	if !errors.Is(appendErr, ErrUnknownVersion) {
		t.Fatalf("두 번째 회전은 막혀야 함: %v", appendErr)
	}
	if data, _ := os.ReadFile(filepath.Join(s.Dir(), gateHistoryFile)); string(data) != string(future) {
		t.Fatalf("모르는 버전 파일을 덮어씀: %s", data)
	}
	_, events, err := s.ListEventsWithGateHistory()
	if !errors.Is(err, ErrUnknownVersion) || len(events) == 0 || events[0].Slug != "s0" {
		t.Fatalf("events=%v err=%v", slugsOf(events), err)
	}
}
