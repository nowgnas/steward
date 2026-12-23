package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestTouchSession(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	t0 := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	in := Session{ID: "s1", Role: SessionRoleManager, CLI: "claude", TranscriptPath: "/logs/s1.jsonl", Cwd: "/work"}

	wrote, err := s.TouchSession(in, t0)
	if err != nil || !wrote {
		t.Fatalf("첫 기록: %v %v", wrote, err)
	}
	info, _ := os.Stat(filepath.Join(dir, sessionsFile))

	// 60초 안에는 다시 쓰지 않는다.
	if wrote, err := s.TouchSession(in, t0.Add(59*time.Second)); err != nil || wrote {
		t.Fatalf("60초 안 재기록: %v %v", wrote, err)
	}
	if after, _ := os.Stat(filepath.Join(dir, sessionsFile)); !after.ModTime().Equal(info.ModTime()) || after.Size() != info.Size() {
		t.Fatal("60초 안에는 파일을 바꾸지 않아야 함")
	}
	if wrote, err := s.TouchSession(in, t0.Add(61*time.Second)); err != nil || !wrote {
		t.Fatalf("60초 뒤 재기록: %v %v", wrote, err)
	}
	// 경로가 바뀌면 60초 안이어도 쓴다.
	moved := in
	moved.Cwd = "/work2"
	if wrote, _ := s.TouchSession(moved, t0.Add(62*time.Second)); !wrote {
		t.Fatal("값이 바뀌면 다시 써야 함")
	}
	if _, err := s.TouchSession(Session{ID: "s2", Role: SessionRoleManager, CLI: "claude"}, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	list, err := s.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "s2" || list[1].ID != "s1" {
		t.Fatalf("최근 순 목록 = %+v", list)
	}
	if !list[1].FirstSeen.Equal(t0) || !list[1].LastSeen.Equal(t0.Add(62*time.Second)) || list[1].Cwd != "/work2" {
		t.Fatalf("firstSeen 유지·lastSeen 갱신 = %+v", list[1])
	}

	// 7일 넘게 안 보인 세션은 다음 쓰기 때 지운다.
	if _, err := s.TouchSession(Session{ID: "s3", Role: SessionRoleManager, CLI: "claude"}, t0.Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListSessions(); len(list) != 1 || list[0].ID != "s3" {
		t.Fatalf("오래된 세션 정리 = %+v", list)
	}

	if _, err := s.TouchSession(Session{ID: "", Role: "manager", CLI: "claude"}, t0); err == nil {
		t.Fatal("빈 id는 오류")
	}
}

func TestTouchSessionDoesNotWaitForLock(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	lf, err := s.lockFile(sessionsFile, syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	done := make(chan error, 1)
	go func() {
		_, err := s.TouchSession(Session{ID: "s1", Role: SessionRoleManager, CLI: "claude"}, time.Now())
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrSessionBusy) {
			t.Fatalf("잠금 중이면 ErrSessionBusy: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("잠금을 기다리면 안 됨")
	}
}

func TestTouchSessionUnwritableStateDir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(file).TouchSession(Session{ID: "s1", Role: SessionRoleManager, CLI: "claude"}, time.Now()); err == nil {
		t.Fatal("상태 폴더가 파일이면 오류")
	}
}

// TestTouchSessionEnforcedCarry는 pre-tool-use가 최근(EnforcedCarry 안)에 enforced로 기록한 세션을
// 등록만 하는 경로(enforced=false)가 덮지 않고, 그보다 오래된 enforced 기록(예: hook 없이 claude --resume으로
// 이어 연 세션)은 false로 바꾸는지 본다.
func TestTouchSessionEnforcedCarry(t *testing.T) {
	s := Open(t.TempDir())
	t0 := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	enforced := Session{ID: "s1", Role: SessionRoleManager, CLI: "claude", TranscriptPath: "/logs/s1.jsonl", Cwd: "/work", Enforced: true}
	touchOnly := enforced
	touchOnly.Enforced = false

	if _, err := s.TouchSession(enforced, t0); err != nil {
		t.Fatal(err)
	}
	// 최근 enforced 기록이 있으면(60초 안이든 넘었든 EnforcedCarry 안이면) 등록 전용 기록은 쓰지 않는다.
	// 같은 세션에서 두 hook이 함께 돌 때 표시가 깜빡이지 않고, session-touch가 lastSeen을 늘려 enforced를 이어 가지도 않는다.
	for _, d := range []time.Duration{10 * time.Second, 90 * time.Second, EnforcedCarry} {
		if wrote, err := s.TouchSession(touchOnly, t0.Add(d)); err != nil || wrote {
			t.Fatalf("%v: 최근 enforced 세션에 등록 전용 기록을 쓰면 안 됨: %v %v", d, wrote, err)
		}
	}
	list, err := s.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Enforced || !list[0].LastSeen.Equal(t0) {
		t.Fatalf("enforced·lastSeen이 그대로여야 함 = %+v", list)
	}

	// resume: 마지막 enforced 기록이 EnforcedCarry보다 오래됐으면 hook 없는 세션으로 바꾼다.
	resumed := t0.Add(EnforcedCarry + time.Second)
	if wrote, err := s.TouchSession(touchOnly, resumed); err != nil || !wrote {
		t.Fatalf("오래된 enforced 기록은 false로 바꿔야 함: %v %v", wrote, err)
	}
	list, _ = s.ListSessions()
	if len(list) != 1 || list[0].Enforced || !list[0].LastSeen.Equal(resumed) || !list[0].FirstSeen.Equal(t0) {
		t.Fatalf("resume 뒤 기록 = %+v", list)
	}
	// 다시 hook으로 열면 바로 enforced로 올린다(60초 안이어도).
	if wrote, err := s.TouchSession(enforced, resumed.Add(5*time.Second)); err != nil || !wrote {
		t.Fatalf("enforced로 올리는 기록은 60초 안이어도 써야 함: %v %v", wrote, err)
	}
	list, _ = s.ListSessions()
	if len(list) != 1 || !list[0].Enforced {
		t.Fatalf("다시 enforced = %+v", list)
	}
}

// TestSessionsEnforcedJSON은 enforced 필드가 없는 예전 sessions.json을 enforced로 읽고,
// 쓸 때는 enforced 세션은 필드를 생략하고 등록 전용 세션만 false를 남기는지 본다.
func TestSessionsEnforcedJSON(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"version":1,"sessions":[` +
		`{"id":"old","role":"manager","cli":"claude","transcriptPath":"/l/old.jsonl","cwd":"/w","firstSeen":"2026-12-21T05:00:00Z","lastSeen":"2026-12-21T05:00:00Z"},` +
		`{"id":"touch","role":"manager","cli":"claude","transcriptPath":"/l/t.jsonl","cwd":"/t","firstSeen":"2026-12-21T04:00:00Z","lastSeen":"2026-12-21T04:00:00Z","enforced":false}]}`
	if err := os.WriteFile(filepath.Join(dir, sessionsFile), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	list, err := s.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "old" || !list[0].Enforced || list[1].ID != "touch" || list[1].Enforced {
		t.Fatalf("예전 기록 읽기 = %+v", list)
	}

	// 다른 세션을 기록해 파일을 다시 쓰게 한다. 기존 두 기록의 enforced 값이 유지되어야 한다.
	if _, err := s.TouchSession(Session{ID: "new", Role: SessionRoleManager, CLI: "claude", Enforced: true}, time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, sessionsFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, item := range doc.Sessions {
		var id string
		_ = json.Unmarshal(item["id"], &id)
		got[id] = string(item["enforced"])
	}
	if got["new"] != "" || got["old"] != "" || got["touch"] != "false" {
		t.Fatalf("enforced 필드 쓰기 = %v (%s)", got, raw)
	}
	list, _ = s.ListSessions()
	for _, v := range list {
		if v.Enforced != (v.ID != "touch") {
			t.Fatalf("다시 읽은 enforced = %+v", list)
		}
	}
}
