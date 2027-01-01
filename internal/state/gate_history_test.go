package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

// TestGateHistoryQuarantinedStaysUnknown은 Codex 리뷰(#111): 회전 때 손상된 review-gates.json을 옮기면 새 기록이 빈 채로
// 다시 시작하므로, 옮긴 파일이 남아 있는 동안은 읽기가 ErrGateHistory를 내 '판정 없음'과 구분되는지 본다.
// 손상된 파일 그대로일 때(아직 옮기기 전)도 같다.
func TestGateHistoryQuarantinedStaysUnknown(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 300
	t.Cleanup(func() { maxEventsBytes = old })
	s := Open(t.TempDir())
	path := filepath.Join(s.Dir(), gateHistoryFile)
	if err := os.WriteFile(path, []byte(`{"version":1,"events":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(Event{Type: EventReviewFailed, Slug: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, events, err := s.ListEventsWithGateHistory(); !errors.Is(err, ErrGateHistory) || !errors.Is(err, ErrCorrupt) || slugsOf(events) != "a" {
		t.Fatalf("손상된 기록: events=%v err=%v", slugsOf(events), err)
	}
	var appendErr error
	for i := 0; i < 20 && appendErr == nil; i++ {
		appendErr = s.AppendEvent(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("w%d", i), Status: "running"})
	}
	if !errors.Is(appendErr, ErrCorrupt) {
		t.Fatalf("회전 때 손상된 기록을 옮기며 한 번 실패해야 함: %v", appendErr)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("손상된 기록이 옮겨지지 않음: %v", err)
	}
	for i := 0; i < 20; i++ {
		if err := s.AppendEvent(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("x%d", i), Status: "running"}); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := s.ListEventsWithGateHistory()
	if !errors.Is(err, ErrGateHistory) || !strings.Contains(err.Error(), gateHistoryFile+".corrupt-") {
		t.Fatalf("옮긴 기록이 남아 있으면 확정할 수 없어야 함: %v", err)
	}
	matches, _ := filepath.Glob(path + ".corrupt-*")
	for _, m := range matches {
		if err := os.Remove(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.ListEventsWithGateHistory(); err != nil {
		t.Fatalf("사람이 옮긴 기록을 지운 뒤에는 오류가 없어야 함: %v", err)
	}
}

// TestGateHistoryQuarantinedInBracketDir는 Codex 리뷰(#111): 상태 폴더 경로에 [ ] 가 들어 있어도(Glob 패턴으로 읽히면
// 폴더 이름이 맞지 않아 아무것도 찾지 못함) 옮겨 둔 review-gates.json을 찾아 ErrGateHistory를 내는지 본다.
func TestGateHistoryQuarantinedInBracketDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "st[ate]")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if err := s.AppendEvent(Event{Type: EventReviewFailed, Slug: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ListEventsWithGateHistory(); err != nil {
		t.Fatalf("옮긴 기록이 없으면 오류가 없어야 함: %v", err)
	}
	moved := gateHistoryFile + ".corrupt-20261201T000000.000000000Z"
	if err := os.WriteFile(filepath.Join(dir, moved), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, events, err := s.ListEventsWithGateHistory()
	if !errors.Is(err, ErrGateHistory) || !strings.Contains(err.Error(), moved) || slugsOf(events) != "a" {
		t.Fatalf("events=%v err=%v", slugsOf(events), err)
	}
}

// TestKeepGateEventsCompacts는 판정 결과를 바꾸지 않는 범위에서 review-gates.json을 줄이는지 본다: dismiss된 판정은
// 워커 정리 이벤트를 남기지 않고, 이벤트는 판정에 쓰는 필드만 남긴다.
func TestKeepGateEventsCompacts(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ev := func(sec int, typ, status, detail string) Event {
		return Event{Version: schemaVersion, At: at.Add(time.Duration(sec) * time.Second), Type: typ, Slug: "a",
			Status: status, Detail: detail, CLI: "claude", Repo: "github.com/o/r", Tool: "x", Kind: "k", DurationSec: 3}
	}
	got := KeepGateEvents([]Event{
		ev(1, EventReviewFailed, "", ""),
		ev(2, EventWorkerUpdated, "done", "Running → Done"),
		ev(3, EventReviewDismissed, "", "사람이 직접 리뷰"),
		ev(4, EventWorkerRemoved, "", ""),
	})
	want := []Event{
		{Version: schemaVersion, At: at.Add(time.Second), Type: EventReviewFailed, Slug: "a"},
		{Version: schemaVersion, At: at.Add(3 * time.Second), Type: EventReviewDismissed, Slug: "a", Detail: "사람이 직접 리뷰"},
	}
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// TestGateHistoryDroppedEventsAreCorrupt는 파일 version은 맞지만 이벤트 단위로 version이 다르거나 type이 빈 항목이 있으면
// 조용히 버리지 않고, 읽기에서는 읽은 이벤트와 함께 ErrGateHistory·ErrCorrupt를 내고 회전 때는 손상된 파일처럼 옮기는지 본다.
func TestGateHistoryDroppedEventsAreCorrupt(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 300
	t.Cleanup(func() { maxEventsBytes = old })
	for name, bad := range map[string]string{
		"이벤트 version 다름": `{"version":99,"at":"2026-12-01T00:00:00Z","type":"review_failed","slug":"b"}`,
		"type 빔":         `{"version":1,"at":"2026-12-01T00:00:00Z","slug":"b"}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := Open(t.TempDir())
			path := filepath.Join(s.Dir(), gateHistoryFile)
			doc := `{"version":1,"events":[{"version":1,"at":"2026-12-01T00:00:00Z","type":"review_failed","slug":"a"},` + bad + `]}`
			if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			history, _, err := s.ListEventsWithGateHistory()
			if !errors.Is(err, ErrGateHistory) || !errors.Is(err, ErrCorrupt) || slugsOf(history) != "a" {
				t.Fatalf("읽기: history=%v err=%v", slugsOf(history), err)
			}
			var appendErr error
			for i := 0; i < 20 && appendErr == nil; i++ {
				appendErr = s.AppendEvent(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("w%d", i), Status: "running"})
			}
			if !errors.Is(appendErr, ErrCorrupt) {
				t.Fatalf("회전 때 손상된 기록처럼 옮기며 한 번 실패해야 함: %v", appendErr)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("기록이 옮겨지지 않음: %v", err)
			}
			if _, _, err := s.ListEventsWithGateHistory(); !errors.Is(err, ErrGateHistory) || !strings.Contains(err.Error(), gateHistoryFile+".corrupt-") {
				t.Fatalf("옮긴 기록이 남아 있으면 확정할 수 없어야 함: %v", err)
			}
		})
	}
}

// TestGateHistoryPrunesOldClosed는 회전 때 review-gates.json에서 다시 열리지 않게 닫힌(dismissed·worker_removed·
// superseded) 지 GateHistoryRetention이 지난 판정만 지우는지 본다. 열린 판정과, 워커 상태가 바뀌면 다시 열리는
// worker_done·expired는 아무리 오래돼도 남긴다. 워커 기록을 읽지 못하면 워커와 상관없는 dismissed만 지운다.
func TestGateHistoryPrunesOldClosed(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 300
	t.Cleanup(func() { maxEventsBytes = old })
	longAgo := time.Now().UTC().Truncate(time.Second).Add(-GateHistoryRetention - 48*time.Hour)
	recent := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	ev := func(at time.Time, typ, slug, status, detail string) Event {
		return Event{Version: schemaVersion, At: at, Type: typ, Slug: slug, Status: status, Detail: detail}
	}
	doc := gateHistoryDoc{Version: schemaVersion, Events: []Event{
		ev(longAgo, EventReviewFailed, "old-dismissed", "", ""),
		ev(longAgo, EventReviewDismissed, "old-dismissed", "", "사람이 직접 리뷰"),
		ev(longAgo, EventReviewFailed, "old-open", "", ""),
		ev(longAgo, EventReviewUnknown, "old-done", "", ""),
		ev(longAgo, EventWorkerUpdated, "old-done", "done", "Running → Done"),
		ev(longAgo, EventReviewFailed, "old-expired", "", ""),
		ev(longAgo, EventReviewFailed, "old-removed", "", ""),
		ev(longAgo, EventWorkerRemoved, "old-removed", "", ""),
		ev(longAgo, EventReviewFailed, "old-superseded", "", ""),
		ev(longAgo, EventWorkerRemoved, "old-superseded", "", ""),
		ev(longAgo, EventReviewFailed, "removed-older-worker", "", ""),
		ev(longAgo, EventWorkerRemoved, "removed-older-worker", "", ""),
		ev(longAgo, EventReviewFailed, "recent-dismissed", "", ""),
		ev(recent, EventReviewDismissed, "recent-dismissed", "", "보류"),
	}}
	rotateTwice := func(t *testing.T, s *Store) {
		t.Helper()
		for i := 0; i < 20; i++ {
			if err := s.AppendEvent(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("w%d", i), Status: "running"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	historyOf := func(t *testing.T, s *Store) string {
		t.Helper()
		history, _, err := s.ListEventsWithGateHistory()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range history {
			got = append(got, e.Type+":"+e.Slug)
		}
		slices.Sort(got)
		return strings.Join(got, ",")
	}
	keptExcept := func(dropped ...string) string {
		var got []string
		for _, e := range doc.Events {
			if !slices.Contains(dropped, e.Slug) {
				got = append(got, e.Type+":"+e.Slug)
			}
		}
		slices.Sort(got)
		return strings.Join(got, ",")
	}

	t.Run("다시 열리지 않게 닫힌 지 오래된 판정만 지움", func(t *testing.T) {
		s := Open(t.TempDir())
		if err := s.writeAtomic(gateHistoryFile, doc); err != nil {
			t.Fatal(err)
		}
		err := s.UpdateWorkers(func([]Worker) ([]Worker, error) {
			return []Worker{
				{Slug: "old-open", Status: "running", CreatedAt: longAgo, UpdatedAt: longAgo},
				{Slug: "old-done", Status: "done", CreatedAt: longAgo, UpdatedAt: longAgo},
				// remove 뒤 같은 slug로 새로 만든 기록(superseded). 닫힌 시각은 이 생성 시각이다.
				{Slug: "old-superseded", Status: "running", CreatedAt: longAgo.Add(time.Hour), UpdatedAt: recent},
				// remove 이벤트보다 먼저 만든 기록이 남아 있으면 reviewGates는 열린 것으로 본다.
				{Slug: "removed-older-worker", Status: "running", CreatedAt: longAgo.Add(-time.Hour), UpdatedAt: longAgo},
			}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		rotateTwice(t, s)
		if got, want := historyOf(t, s), keptExcept("old-dismissed", "old-removed", "old-superseded"); got != want {
			t.Fatalf("history = %s, want %s", got, want)
		}
	})

	t.Run("워커 기록을 읽지 못하면 dismissed만 지움", func(t *testing.T) {
		s := Open(t.TempDir())
		if err := s.writeAtomic(gateHistoryFile, doc); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.Dir(), workersFile), []byte(`{"version":99,"workers":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		rotateTwice(t, s)
		if got, want := historyOf(t, s), keptExcept("old-dismissed"); got != want {
			t.Fatalf("history = %s, want %s", got, want)
		}
	})
}

// TestPruneGateEventsKeepsReopenable는 회전이 잠금 없이 읽은 워커 기록이 done이어도(동시에 worker update가 done을
// 되돌리는 중일 수 있음) worker_done 판정을 지우지 않는지 본다. 지우면 되돌린 뒤 다시 열려야 할 게이트를 잃는다.
func TestPruneGateEventsKeepsReopenable(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	longAgo := now.Add(-GateHistoryRetention - 48*time.Hour)
	events := []Event{
		{Version: schemaVersion, At: longAgo, Type: EventReviewFailed, Slug: "a"},
		{Version: schemaVersion, At: longAgo, Type: EventWorkerUpdated, Slug: "a", Status: "done", Detail: "Running → Done"},
		{Version: schemaVersion, At: longAgo, Type: EventReviewUnknown, Slug: "b"},
	}
	stale := []Worker{{Slug: "a", Status: "done", CreatedAt: longAgo, UpdatedAt: longAgo}}
	for _, ws := range [][]Worker{stale, nil} {
		if got := PruneGateEvents(events, ws, true, now); len(got) != len(events) {
			t.Fatalf("workers %v: %d → %d건, 모두 남아야 함", ws, len(events), len(got))
		}
	}
}

// TestWithEventLog는 WithEventLog 안에서 읽기·쓰기(회전 포함)가 잠금 밖 메서드와 같은 결과를 내고, 잠금을 쥔 동안
// 다른 이벤트 쓰기가 끼지 못하는지 본다(#109 done 전환의 판정 확인과 기록 사이).
func TestWithEventLog(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 300
	t.Cleanup(func() { maxEventsBytes = old })
	s := Open(t.TempDir())
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := s.AppendEvent(Event{Type: EventReviewFailed, Slug: "job", At: at}); err != nil {
		t.Fatal(err)
	}
	err := s.WithEventLog(func(l *EventLog) error {
		if err := s.TryAppendEvent(Event{Type: EventReviewPassed, Slug: "job", At: at}); err == nil {
			t.Error("잠금 중 다른 쓰기가 끼어듦")
		}
		_, evs, err := l.ListWithGateHistory()
		if err != nil || len(evs) != 1 || evs[0].Type != EventReviewFailed {
			t.Errorf("잠금 안 읽기: %v %+v", err, evs)
		}
		for i := range 6 {
			if err := l.Append(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("w%d", i), Detail: strings.Repeat("x", 40), At: at}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	history, evs, err := s.ListEventsWithGateHistory()
	if err != nil {
		t.Fatal(err)
	}
	all := append(history, evs...)
	if all[0].Type != EventReviewFailed || all[len(all)-1].Slug != "w5" {
		t.Fatalf("회전 뒤 판정·마지막 이벤트: %+v", all)
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), gateHistoryFile)); err != nil {
		t.Fatalf("잠금 안 쓰기도 회전 때 판정을 옮겨야 함: %v", err)
	}
}
