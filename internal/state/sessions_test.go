package state

import (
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
