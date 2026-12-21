package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestLimitsRoundTrip(t *testing.T) {
	s := Open(t.TempDir())
	if got, err := s.ListLimits(); err != nil || len(got) != 0 {
		t.Fatalf("빈 상태 = %v, %v", got, err)
	}
	until := time.Date(2026, 12, 21, 5, 10, 0, 0, time.UTC)
	err := s.UpdateLimits(func(cur []Limit) ([]Limit, error) {
		return append(cur, Limit{CLI: "codex", Until: until}, Limit{CLI: "claude", Until: until}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ListLimits()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].CLI != "claude" || !got[1].Until.Equal(until) {
		t.Fatalf("기록 = %+v", got)
	}
}

// TestConcurrentUpdateLimits는 여러 세션이 동시에 기록해도 잠금 덕분에 유실이 없는지 확인한다.
func TestConcurrentUpdateLimits(t *testing.T) {
	dir := t.TempDir()
	const n = 30
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- Open(dir).UpdateLimits(func(cur []Limit) ([]Limit, error) {
				return append(cur, Limit{CLI: fmt.Sprintf("cli%02d", i)}), nil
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
	got, err := Open(dir).ListLimits()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n {
		t.Fatalf("동시 쓰기 유실: %d개, want %d", len(got), n)
	}
}

func TestUpdateLimitsErrorKeepsFile(t *testing.T) {
	s := Open(t.TempDir())
	if err := s.UpdateLimits(func([]Limit) ([]Limit, error) { return []Limit{{CLI: "agy"}}, nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateLimits(func([]Limit) ([]Limit, error) { return nil, fmt.Errorf("중단") }); err == nil {
		t.Fatal("fn 오류를 돌려줘야 함")
	}
	if got, _ := s.ListLimits(); len(got) != 1 {
		t.Fatalf("fn 오류 시 파일이 바뀌면 안 됨: %+v", got)
	}
}

func TestCorruptLimitsReadDoesNotMove(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, limitsFile)
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if _, err := s.ListLimits(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("읽기는 파일을 옮기면 안 됨: %v", err)
	}
	if err := s.UpdateLimits(func(l []Limit) ([]Limit, error) { return l, nil }); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v", err)
	}
	if moved, _ := filepath.Glob(p + ".corrupt-*"); len(moved) != 1 {
		t.Fatalf("쓰기에서 옮겨야 함: %v", moved)
	}
}
