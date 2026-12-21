// Package state는 상태 폴더의 JSON 파일을 잠금과 원자적 쓰기로 다룬다.
// 상태 파일에는 작업 이름·경로·커밋 SHA 같은 메타데이터만 두고 코드 본문은 저장하지 않는다.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

const worktreesFile = "worktrees.json"

// Worktree는 `steward wt create`가 만든 worktree의 생성 시점 기록이다.
type Worktree struct {
	Slug       string    `json:"slug"`
	Branch     string    `json:"branch"`
	Path       string    `json:"path"`
	RepoRoot   string    `json:"repoRoot"`
	Base       string    `json:"base"`
	BaseCommit string    `json:"baseCommit"`
	CreatedAt  time.Time `json:"createdAt"`
}

type worktreeDoc struct {
	Version   int        `json:"version"`
	Worktrees []Worktree `json:"worktrees"`
}

// Store는 하나의 상태 폴더를 다룬다.
type Store struct {
	dir string
}

// Open은 상태 폴더 dir을 쓰는 Store를 만든다. 폴더는 처음 쓸 때 만든다.
func Open(dir string) *Store {
	return &Store{dir: dir}
}

// Dir은 상태 폴더 경로다.
func (s *Store) Dir() string { return s.dir }

// PutWorktree는 같은 저장소·브랜치의 기록을 덮어쓰거나 새로 추가한다.
func (s *Store) PutWorktree(w Worktree) error {
	if w.RepoRoot == "" || w.Branch == "" {
		return errors.New("repoRoot와 branch는 비어 있을 수 없습니다")
	}
	return s.updateWorktrees(func(doc *worktreeDoc) {
		for i, cur := range doc.Worktrees {
			if cur.RepoRoot == w.RepoRoot && cur.Branch == w.Branch {
				doc.Worktrees[i] = w
				return
			}
		}
		doc.Worktrees = append(doc.Worktrees, w)
	})
}

// GetWorktree는 저장소·브랜치의 기록을 찾는다.
func (s *Store) GetWorktree(repoRoot, branch string) (Worktree, bool, error) {
	list, err := s.ListWorktrees()
	if err != nil {
		return Worktree{}, false, err
	}
	for _, w := range list {
		if w.RepoRoot == repoRoot && w.Branch == branch {
			return w, true, nil
		}
	}
	return Worktree{}, false, nil
}

// DeleteWorktree는 저장소·브랜치의 기록을 지운다. 기록이 없으면 아무것도 하지 않는다.
func (s *Store) DeleteWorktree(repoRoot, branch string) error {
	return s.updateWorktrees(func(doc *worktreeDoc) {
		kept := doc.Worktrees[:0]
		for _, w := range doc.Worktrees {
			if w.RepoRoot == repoRoot && w.Branch == branch {
				continue
			}
			kept = append(kept, w)
		}
		doc.Worktrees = kept
	})
}

// ListWorktrees는 모든 기록을 저장소·브랜치 순으로 돌려준다.
func (s *Store) ListWorktrees() ([]Worktree, error) {
	var doc worktreeDoc
	err := s.withLock(worktreesFile, syscall.LOCK_SH, func() error {
		return s.read(worktreesFile, &doc)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(doc.Worktrees, func(i, j int) bool {
		a, b := doc.Worktrees[i], doc.Worktrees[j]
		if a.RepoRoot != b.RepoRoot {
			return a.RepoRoot < b.RepoRoot
		}
		return a.Branch < b.Branch
	})
	return doc.Worktrees, nil
}

func (s *Store) updateWorktrees(fn func(*worktreeDoc)) error {
	return s.withLock(worktreesFile, syscall.LOCK_EX, func() error {
		var doc worktreeDoc
		if err := s.read(worktreesFile, &doc); err != nil {
			return err
		}
		fn(&doc)
		doc.Version = 1
		return s.writeAtomic(worktreesFile, doc)
	})
}

// withLock은 `<dir>/.<name>.lock`에 flock을 잡은 채 fn을 실행한다.
// 데이터 파일은 rename으로 교체되므로 잠금은 별도 파일에 건다.
func (s *Store) withLock(name string, how int, fn func() error) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("상태 폴더를 만들 수 없습니다: %w", err)
	}
	lf, err := os.OpenFile(filepath.Join(s.dir, "."+name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("잠금 파일을 열 수 없습니다: %w", err)
	}
	defer lf.Close()
	for {
		err = syscall.Flock(int(lf.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("상태 파일 잠금 실패: %w", err)
	}
	defer syscall.Flock(int(lf.Fd()), syscall.LOCK_UN) //nolint:errcheck // Close에서도 풀린다
	return fn()
}

func (s *Store) read(name string, v any) error {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("상태 파일을 읽을 수 없습니다: %w", err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("상태 파일 형식이 잘못되었습니다(%s): %w", name, err)
	}
	return nil
}

// writeAtomic은 같은 폴더의 임시 파일에 쓰고 fsync한 뒤 rename으로 교체한다.
func (s *Store) writeAtomic(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(s.dir, "."+name+".tmp-*")
	if err != nil {
		return fmt.Errorf("임시 파일을 만들 수 없습니다: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // rename 성공 후에는 이미 없는 파일이다

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("상태 파일 쓰기 실패: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("상태 파일 동기화 실패: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(s.dir, name)); err != nil {
		return fmt.Errorf("상태 파일 교체 실패: %w", err)
	}
	return nil
}
