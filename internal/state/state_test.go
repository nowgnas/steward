package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestWorktreeCRUD(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "state")
	s := Open(dir)

	if list, err := s.ListWorktrees(); err != nil || len(list) != 0 {
		t.Fatalf("빈 상태 = %v, %v", list, err)
	}

	w := Worktree{
		Slug: "a", Branch: "steward/a", Path: "/tmp/wt/a", RepoRoot: "/tmp/repo",
		Base: "main", BaseCommit: "abc", CreatedAt: time.Unix(1700000000, 0).UTC(),
	}
	if err := s.PutWorktree(w); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetWorktree("/tmp/repo", "steward/a")
	if err != nil || !ok || got != w {
		t.Fatalf("Get = %+v %v %v", got, ok, err)
	}

	w.BaseCommit = "def"
	if err := s.PutWorktree(w); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListWorktrees()
	if len(list) != 1 || list[0].BaseCommit != "def" {
		t.Fatalf("덮어쓰기 실패: %+v", list)
	}

	other := w
	other.RepoRoot = "/tmp/other"
	if err := s.PutWorktree(other); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWorktree("/tmp/repo", "steward/a"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.GetWorktree("/tmp/repo", "steward/a"); ok {
		t.Fatal("삭제되지 않음")
	}
	if _, ok, _ := s.GetWorktree("/tmp/other", "steward/a"); !ok {
		t.Fatal("다른 저장소 기록까지 지워짐")
	}

	info, err := os.Stat(filepath.Join(dir, worktreesFile))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("파일 권한 = %o", perm)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" && e.Name() != "."+worktreesFile+".lock" {
			t.Errorf("임시 파일이 남음: %s", e.Name())
		}
	}
}

func TestPutWorktreeRequiresKey(t *testing.T) {
	if err := Open(t.TempDir()).PutWorktree(Worktree{Slug: "x"}); err == nil {
		t.Fatal("키 없는 기록은 거부해야 함")
	}
}

// TestCorruptFileIsQuarantined는 손상된 상태 파일을 읽기(공유 잠금)에서는 건드리지 않고 오류만 내며,
// 쓰기·CheckWorktrees(배타 잠금)에서 .corrupt-<UTC시각>으로 옮기고 오류를 내는지 확인한다.
func TestCorruptFileIsQuarantined(t *testing.T) {
	writes := map[string]func(*Store) error{
		"PutWorktree":    func(s *Store) error { return s.PutWorktree(Worktree{RepoRoot: "/r", Branch: "b"}) },
		"DeleteWorktree": func(s *Store) error { return s.DeleteWorktree("/r", "b") },
		"CheckWorktrees": func(s *Store) error { return s.CheckWorktrees() },
	}
	for _, body := range []string{"{", `{"worktrees":[]}`, `[]`} {
		for wname, write := range writes {
			t.Run(wname+" "+body, func(t *testing.T) {
				dir := t.TempDir()
				p := filepath.Join(dir, worktreesFile)
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				s := Open(dir)
				if _, err := s.ListWorktrees(); !errors.Is(err, ErrCorrupt) {
					t.Fatalf("읽기는 손상 오류여야 함: %v", err)
				}
				if got, _ := os.ReadFile(p); string(got) != body {
					t.Fatalf("읽기는 파일을 건드리면 안 됨: %q", got)
				}

				if err := write(s); !errors.Is(err, ErrCorrupt) {
					t.Fatalf("쓰기는 손상 오류여야 함: %v", err)
				}
				moved, _ := filepath.Glob(p + ".corrupt-*")
				if len(moved) != 1 {
					t.Fatalf("격리 파일 = %v, want 1개", moved)
				}
				if got, _ := os.ReadFile(moved[0]); string(got) != body {
					t.Fatalf("격리 파일 내용이 바뀜: %q", got)
				}
				if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("원본은 옮겨져야 함: %v", err)
				}
				// 옮긴 뒤에는 빈 상태에서 다시 시작한다.
				if err := write(s); err != nil {
					t.Fatalf("격리 후 쓰기: %v", err)
				}
			})
		}
	}
}

func TestCheckWorktreesOK(t *testing.T) {
	s := Open(t.TempDir())
	if err := s.CheckWorktrees(); err != nil {
		t.Fatalf("파일이 없으면 통과: %v", err)
	}
	if err := s.PutWorktree(Worktree{RepoRoot: "/r", Branch: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckWorktrees(); err != nil {
		t.Fatalf("정상 파일은 통과: %v", err)
	}
}

// TestUnknownVersionIsError는 모르는 version을 손상으로 보지 않고(새 steward가 쓴 파일일 수 있음)
// 옮기지도 덮어쓰지도 않는지 확인한다.
func TestUnknownVersionIsError(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, worktreesFile)
	body := `{"version":2,"worktrees":[]}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if _, err := s.ListWorktrees(); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("모르는 버전 오류여야 함: %v", err)
	}
	if err := s.PutWorktree(Worktree{RepoRoot: "/r", Branch: "b"}); !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("모르는 버전 파일은 덮어쓰면 안 됨: %v", err)
	}
	if got, _ := os.ReadFile(p); string(got) != body {
		t.Fatalf("원본이 바뀜: %q", got)
	}
}

func TestConcurrentPut(t *testing.T) {
	s := Open(t.TempDir())
	const n = 30
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- Open(s.Dir()).PutWorktree(Worktree{RepoRoot: "/r", Branch: fmt.Sprintf("steward/w%d", i)})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.ListWorktrees()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != n {
		t.Fatalf("동시 쓰기 유실: %d개 기록, want %d", len(list), n)
	}
}

func TestReadWorktreeWithoutBaseRef(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":1,"worktrees":[{"slug":"old","branch":"steward/old","path":"/tmp/wt/old","repoRoot":"/tmp/repo","base":"main","baseCommit":"abc","createdAt":"2026-01-01T00:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(dir, "worktrees.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	rec, ok, err := Open(dir).GetWorktree("/tmp/repo", "steward/old")
	if err != nil || !ok || rec.BaseCommit != "abc" || rec.BaseRef != "" {
		t.Fatalf("기존 기록: %+v %v", rec, err)
	}
}
