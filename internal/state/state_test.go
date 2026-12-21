package state

import (
	"fmt"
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

func TestCorruptFileIsError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, worktreesFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(dir)
	if _, err := s.ListWorktrees(); err == nil {
		t.Fatal("깨진 파일은 오류여야 함")
	}
	if err := s.PutWorktree(Worktree{RepoRoot: "/r", Branch: "b"}); err == nil {
		t.Fatal("깨진 파일을 덮어쓰면 안 됨")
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
