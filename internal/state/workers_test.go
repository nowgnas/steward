package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkersRoundTrip(t *testing.T) {
	s := Open(t.TempDir())
	if got, err := s.ListWorkers(); err != nil || len(got) != 0 {
		t.Fatalf("빈 상태 = %v, %v", got, err)
	}
	err := s.UpdateWorkers(func(cur []Worker) ([]Worker, error) {
		return append(cur, Worker{Slug: "b", Status: "running"}, Worker{Slug: "a", Status: "waiting"}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ListWorkers()
	if err != nil || len(got) != 2 || got[0].Slug != "a" {
		t.Fatalf("기록 = %+v, %v", got, err)
	}
	if err := s.UpdateWorkers(func([]Worker) ([]Worker, error) { return nil, errors.New("중단") }); err == nil {
		t.Fatal("fn 오류를 돌려줘야 함")
	}
	if got, _ := s.ListWorkers(); len(got) != 2 {
		t.Fatalf("fn 오류 시 파일이 바뀌면 안 됨: %+v", got)
	}
}

func TestCorruptWorkersReadDoesNotMove(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, workersFile)
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if _, err := s.ListWorkers(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("읽기는 파일을 옮기면 안 됨: %v", err)
	}
	if err := s.UpdateWorkers(func(w []Worker) ([]Worker, error) { return w, nil }); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v", err)
	}
	if moved, _ := filepath.Glob(p + ".corrupt-*"); len(moved) != 1 {
		t.Fatalf("쓰기에서 옮겨야 함: %v", moved)
	}
}
