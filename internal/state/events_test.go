package state

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestEventsAppendAndList(t *testing.T) {
	s := Open(t.TempDir())
	if got, err := s.ListEvents(10); err != nil || len(got) != 0 {
		t.Fatalf("빈 상태 = %v, %v", got, err)
	}
	at := time.Date(2026, 12, 21, 14, 0, 0, 123, time.FixedZone("KST", 9*3600))
	for i, typ := range []string{EventWorkerAdded, EventWorkerUpdated, EventCLILimited} {
		if err := s.AppendEvent(Event{At: at.Add(time.Duration(i) * time.Minute), Type: typ, Slug: "fix-login", CLI: "claude", Status: "running"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListEvents(0)
	if err != nil || len(got) != 3 {
		t.Fatalf("전체 = %+v, %v", got, err)
	}
	if got[0].Type != EventWorkerAdded || got[2].Type != EventCLILimited || got[0].Version != 1 {
		t.Fatalf("순서·버전 = %+v", got)
	}
	last, _ := s.ListEvents(2)
	if len(last) != 2 || last[0].Type != EventWorkerUpdated {
		t.Fatalf("마지막 2건 = %+v", last)
	}

	data, err := os.ReadFile(filepath.Join(s.Dir(), eventsFile))
	if err != nil {
		t.Fatal(err)
	}
	first := strings.SplitN(string(data), "\n", 2)[0]
	want := `{"version":1,"at":"2026-12-21T05:00:00Z","type":"worker_added","slug":"fix-login","cli":"claude","status":"running"}`
	if first != want {
		t.Fatalf("줄 형식 = %s\nwant      %s", first, want)
	}
	if fi, _ := os.Stat(filepath.Join(s.Dir(), eventsFile)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("권한 = %v", fi.Mode().Perm())
	}
}

func TestEventDetailIsOneShortLine(t *testing.T) {
	s := Open(t.TempDir())
	long := strings.Repeat("가", 300)
	if err := s.AppendEvent(Event{Type: EventWorkerRunFailed, Detail: "종료 코드 1\n두 번째 줄\x1b[31m"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(Event{Type: EventWorkerRunFailed, Detail: long}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(Event{Type: " "}); err == nil {
		t.Fatal("종류가 없으면 오류여야 함")
	}
	got, _ := s.ListEvents(0)
	if got[0].Detail != "종료 코드 1 두 번째 줄 [31m" {
		t.Fatalf("detail = %q", got[0].Detail)
	}
	if n := len([]rune(got[1].Detail)); n != maxEventDetail+1 {
		t.Fatalf("detail 길이 = %d", n)
	}
	if got[0].At.IsZero() || got[0].At.Location() != time.UTC {
		t.Fatalf("at = %v", got[0].At)
	}
}

func TestEventsSkipCorruptLines(t *testing.T) {
	s := Open(t.TempDir())
	if err := s.AppendEvent(Event{Type: EventWorkerAdded, Slug: "a"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(s.Dir(), eventsFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("{깨진 줄\n\n" + `{"version":2,"type":"future"}` + "\n" + `{"version":1}` + "\n" + `{"version":1,"type":"worker_removed","slug":"b"` + "\n")
	f.Close()
	if err := s.AppendEvent(Event{Type: EventWorkerRemoved, Slug: "c"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Slug != "a" || got[1].Slug != "c" {
		t.Fatalf("손상 줄을 건너뛰어야 함: %+v", got)
	}
}

func TestEventsConcurrentAppend(t *testing.T) {
	s := Open(t.TempDir())
	const n = 40
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Store를 따로 열어 다른 프로세스처럼 파일 잠금만으로 순서를 맞춘다.
			if err := Open(s.Dir()).AppendEvent(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("w%d", i), Detail: strings.Repeat("x", 100)}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	got, err := s.ListEvents(0)
	if err != nil || len(got) != n {
		t.Fatalf("동시 쓰기 결과 %d건, %v", len(got), err)
	}
	seen := map[string]bool{}
	for _, e := range got {
		seen[e.Slug] = true
	}
	if len(seen) != n {
		t.Fatalf("줄이 섞이거나 빠짐: %d", len(seen))
	}
}

func TestEventsRotate(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 300
	t.Cleanup(func() { maxEventsBytes = old })
	s := Open(t.TempDir())
	for i := 0; i < 10; i++ {
		if err := s.AppendEvent(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("w%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), eventsFile+".1")); err != nil {
		t.Fatalf("크기를 넘으면 .1로 돌려야 함: %v", err)
	}
	got, _ := s.ListEvents(0)
	if len(got) == 0 || got[len(got)-1].Slug != "w9" {
		t.Fatalf("최근 이벤트는 남아야 함: %+v", got)
	}
}

func slugsOf(events []Event) string {
	var out []string
	for _, e := range events {
		out = append(out, e.Slug)
	}
	return strings.Join(out, ",")
}

// TestListEventsSinceSameSecond는 표시 직전 같은 초에 남은 이벤트를 표시 뒤 이벤트로 세지 않는지 본다.
func TestListEventsSinceSameSecond(t *testing.T) {
	s := Open(t.TempDir())
	at := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	if err := s.AppendEvent(Event{Type: EventWorkerIntervened, Slug: "before", Kind: "test", At: at}); err != nil {
		t.Fatal(err)
	}
	m, err := s.MarkEvents()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(Event{Type: EventWorkerIntervened, Slug: "after", Kind: "test", At: at}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListEventsSince(m)
	if err != nil || slugsOf(got) != "after" {
		t.Fatalf("표시 뒤 이벤트 = %q, %v", slugsOf(got), err)
	}
}

// TestListEventsSinceRotation은 표시 뒤 로그가 한 번·여러 번 돌아가도 표시 전 이벤트를 섞지 않고 표시 뒤
// 이벤트(남아 있는 것)만 읽는지 본다. 표시 때 로그가 없었던 경우도 본다.
func TestListEventsSinceRotation(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 400
	t.Cleanup(func() { maxEventsBytes = old })
	for _, tc := range []struct {
		name          string
		before, after int
	}{
		{"로그_없음", 0, 2},
		{"회전_없음", 2, 1},
		{"한_번_회전", 3, 3},
		{"여러_번_회전", 3, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Open(t.TempDir())
			add := func(slug string) {
				if err := s.AppendEvent(Event{Type: EventWorkerUpdated, Slug: slug}); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < tc.before; i++ {
				add(fmt.Sprintf("b%d", i))
			}
			m, err := s.MarkEvents()
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < tc.after; i++ {
				add(fmt.Sprintf("a%d", i))
			}
			got, err := s.ListEventsSince(m)
			if err != nil {
				t.Fatal(err)
			}
			all, _ := s.ListEvents(0)
			var want []string
			for _, e := range all {
				if strings.HasPrefix(e.Slug, "a") {
					want = append(want, e.Slug)
				}
			}
			if slugsOf(got) != strings.Join(want, ",") || len(want) == 0 {
				t.Fatalf("표시 뒤 이벤트 = %q, want %q (전체 %q)", slugsOf(got), want, slugsOf(all))
			}
			if tc.after > 3 && !strings.HasSuffix(slugsOf(got), fmt.Sprintf("a%d", tc.after-1)) {
				t.Fatalf("마지막 이벤트가 빠짐: %q", slugsOf(got))
			}
		})
	}
	if got, err := Open(t.TempDir()).ListEventsSince(EventMark{}); err != nil || len(got) != 0 {
		t.Fatalf("표시하지 않은 위치 = %v, %v", got, err)
	}
}

func TestWorkerPIDModelBackwardCompatible(t *testing.T) {
	dir := t.TempDir()
	old := `{"version":1,"workers":[{"slug":"a","cli":"claude","status":"running","worktree":"/w","repoRoot":"/r","branch":"steward/a","createdAt":"2026-12-21T05:00:00Z","updatedAt":"2026-12-21T05:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(dir, workersFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	got, err := s.ListWorkers()
	if err != nil || len(got) != 1 || got[0].PID != 0 || got[0].Model != "" {
		t.Fatalf("이전 형식 = %+v, %v", got, err)
	}
	err = s.UpdateWorkers(func(cur []Worker) ([]Worker, error) {
		cur[0].PID, cur[0].Model = 4242, "opus"
		return cur, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, workersFile))
	if !strings.Contains(string(data), `"pid": 4242`) || !strings.Contains(string(data), `"model": "opus"`) {
		t.Fatalf("새 필드가 저장되지 않음: %s", data)
	}
	err = s.UpdateWorkers(func(cur []Worker) ([]Worker, error) {
		cur[0].PID, cur[0].Model = 0, ""
		return cur, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, workersFile))
	if strings.Contains(string(data), "pid") || strings.Contains(string(data), "model") {
		t.Fatalf("빈 값은 빠져야 함: %s", data)
	}
}

// TestEventsAppendAfterPartialLine은 마지막 줄이 줄바꿈 없이 끊겨 있어도 다음 이벤트를 새 줄에 써서 읽을 수 있는지 확인한다.
func TestEventsAppendAfterPartialLine(t *testing.T) {
	s := Open(t.TempDir())
	if err := s.AppendEvent(Event{Type: EventWorkerAdded, Slug: "a"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Dir(), eventsFile)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"version":1,"type":"worker_upd`)
	f.Close()
	if err := s.AppendEvent(Event{Type: EventWorkerRemoved, Slug: "b"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Slug != "a" || got[1].Slug != "b" {
		t.Fatalf("깨진 줄 뒤의 이벤트도 읽혀야 함: %+v", got)
	}
}

// TestEventsListReadsRotatedFile은 회전 직후 events.jsonl에 모자란 건수를 events.jsonl.1에서 시간순으로 채우는지 확인한다.
func TestEventsListReadsRotatedFile(t *testing.T) {
	old := maxEventsBytes
	maxEventsBytes = 300
	t.Cleanup(func() { maxEventsBytes = old })
	s := Open(t.TempDir())
	n := 0
	for {
		if err := s.AppendEvent(Event{Type: EventWorkerUpdated, Slug: fmt.Sprintf("w%d", n)}); err != nil {
			t.Fatal(err)
		}
		n++
		cur, _ := os.ReadFile(filepath.Join(s.Dir(), eventsFile))
		if _, err := os.Stat(filepath.Join(s.Dir(), eventsFile+".1")); err == nil && bytes.Count(cur, []byte("\n")) == 1 {
			break // 방금 회전해 events.jsonl에는 1건만 있다
		}
	}
	got, err := s.ListEvents(3)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("회전 파일에서 모자란 건수를 채워야 함: %+v", got)
	}
	for i, e := range got {
		if want := fmt.Sprintf("w%d", n-3+i); e.Slug != want {
			t.Fatalf("시간순이어야 함: %d번째 %s, want %s (%+v)", i, e.Slug, want, got)
		}
	}
	all, _ := s.ListEvents(0)
	if len(all) != n || all[0].Slug != "w0" {
		t.Fatalf("n=0이면 두 파일을 모두 읽어야 함: %d/%d", len(all), n)
	}
}

func TestTryAppendEventBusy(t *testing.T) {
	s := Open(t.TempDir())
	lock, err := s.lockFile(eventsFile, syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	done := make(chan error, 1)
	go func() { done <- s.TryAppendEvent(Event{Type: EventHookDenied, Tool: "Write", Detail: "write_tool"}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected busy lock")
		}
	case <-time.After(time.Second):
		t.Fatal("waited for event lock")
	}
}

func TestDurationPresence(t *testing.T) {
	events := parseEvents([]byte("{\"version\":1,\"type\":\"worker_run_completed\"}\n{\"version\":1,\"type\":\"worker_run_completed\",\"durationSec\":0}\n"))
	if len(events) != 2 || events[0].DurationKnown || !events[1].DurationKnown {
		t.Fatal(events)
	}
}

// TestEventRepoBackwardCompatible는 repo 필드가 선택 필드라 이전 이벤트 줄을 그대로 읽고, 빈 값은 줄에 쓰지 않는지 본다.
func TestEventRepoBackwardCompatible(t *testing.T) {
	s := Open(t.TempDir())
	legacy := `{"version":1,"at":"2026-12-21T05:00:00Z","type":"worker_added","slug":"old","status":"running"}` + "\n"
	if err := os.WriteFile(filepath.Join(s.Dir(), eventsFile), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)
	if err := s.AppendEvent(Event{At: at, Type: EventUserFeedback, Slug: "new", Kind: "redo", Detail: "category spec", Repo: "github.com/me/x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(Event{At: at, Type: EventWorkerUpdated, Slug: "new"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListEvents(0)
	if err != nil || len(got) != 3 {
		t.Fatalf("이벤트 = %+v %v", got, err)
	}
	if got[0].Repo != "" || got[1].Repo != "github.com/me/x" || got[1].Type != "user_feedback" {
		t.Fatalf("repo = %+v", got)
	}
	data, _ := os.ReadFile(filepath.Join(s.Dir(), eventsFile))
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if !strings.Contains(lines[1], `"repo":"github.com/me/x"`) || strings.Contains(lines[2], `"repo"`) {
		t.Fatalf("줄 = %q", lines)
	}
}
