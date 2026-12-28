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
	BaseRef    string    `json:"baseRef,omitempty"`
	BaseCommit string    `json:"baseCommit"`
	CreatedAt  time.Time `json:"createdAt"`
	// Project는 이 worktree가 속한 설정 projects의 id다(wt create --project 또는 저장소가 등록된 루트와 같을 때).
	Project string `json:"project,omitempty"`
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
		return s.read(worktreesFile, &doc, false)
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

// CheckWorktrees는 worktrees.json을 배타 잠금 안에서 읽어 쓸 수 있는 상태인지 확인한다.
// 손상됐으면 옮기고 오류를 돌려준다. `wt create`가 git worktree를 만들기 전에 불러,
// 기록할 수 없는 worktree가 남지 않게 한다.
func (s *Store) CheckWorktrees() error {
	return s.withLock(worktreesFile, syscall.LOCK_EX, func() error {
		var doc worktreeDoc
		return s.read(worktreesFile, &doc, true)
	})
}

func (s *Store) updateWorktrees(fn func(*worktreeDoc)) error {
	return s.withLock(worktreesFile, syscall.LOCK_EX, func() error {
		var doc worktreeDoc
		if err := s.read(worktreesFile, &doc, true); err != nil {
			return err
		}
		fn(&doc)
		doc.Version = schemaVersion
		return s.writeAtomic(worktreesFile, doc)
	})
}

// withLock은 `<dir>/.<name>.lock`에 flock을 잡은 채 fn을 실행한다.
// 데이터 파일은 rename으로 교체되므로 잠금은 별도 파일에 건다.
func (s *Store) withLock(name string, how int, fn func() error) error {
	lf, err := s.lockFile(name, how)
	if err != nil {
		return err
	}
	defer lf.Close()
	defer syscall.Flock(int(lf.Fd()), syscall.LOCK_UN) //nolint:errcheck // Close에서도 풀린다
	return fn()
}

// lockFile은 `<dir>/.<name>.lock`을 열고 flock(how)을 잡아 돌려준다. 닫으면 잠금도 풀린다.
// how에 LOCK_NB가 있고 다른 곳이 잡고 있으면 syscall.EWOULDBLOCK을 감싼 오류를 돌려준다.
func (s *Store) lockFile(name string, how int) (*os.File, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("상태 폴더를 만들 수 없습니다: %w", err)
	}
	lf, err := os.OpenFile(filepath.Join(s.dir, "."+name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("잠금 파일을 열 수 없습니다: %w", err)
	}
	for {
		err = syscall.Flock(int(lf.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		lf.Close()
		return nil, fmt.Errorf("상태 파일 잠금 실패: %w", err)
	}
	return lf, nil
}

// schemaVersion은 이 steward가 읽고 쓰는 상태 파일 스키마 버전이다.
const schemaVersion = 1

// ErrCorrupt는 상태 파일을 해석할 수 없는 경우다. 파일은 `<이름>.corrupt-<UTC시각>`으로 옮겨진다.
var ErrCorrupt = errors.New("상태 파일이 손상되었습니다")

// ErrUnknownVersion은 상태 파일의 version을 이 steward가 모르는 경우다.
// 새 버전 steward가 쓴 파일일 수 있으므로 옮기거나 덮어쓰지 않는다.
var ErrUnknownVersion = errors.New("모르는 상태 파일 버전")

// read는 상태 파일을 읽는다. 파일이 없으면 v를 그대로 둔다. 잠금 안에서 불러야 한다.
//
// 손상된 파일(JSON 오류·version 없음)은 quarantine이 true일 때만 옮긴다. 옮기는 것은
// 배타 잠금(LOCK_EX)을 잡은 쓰기 경로에서만 하고, 공유 잠금의 읽기 명령(route --live,
// wt list, wt clean --dry-run 등)은 파일을 건드리지 않고 오류만 낸다.
func (s *Store) read(name string, v any, quarantine bool) error {
	path := filepath.Join(s.dir, name)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("상태 파일을 읽을 수 없습니다: %w", err)
	}
	var head struct {
		Version *int `json:"version"`
	}
	cause := ""
	switch err := json.Unmarshal(data, &head); {
	case err != nil:
		cause = err.Error()
	case head.Version == nil:
		cause = "version 필드가 없습니다"
	case *head.Version != schemaVersion:
		return fmt.Errorf("%w(%s): version %d (이 steward는 %d만 읽습니다)", ErrUnknownVersion, path, *head.Version, schemaVersion)
	default:
		if err := json.Unmarshal(data, v); err != nil {
			cause = err.Error()
		}
	}
	if cause == "" {
		return nil
	}
	if !quarantine {
		return fmt.Errorf("%w(%s): %s. 이 파일을 쓰는 steward 명령이 실행되면 %s.corrupt-<UTC시각>으로 옮겨집니다", ErrCorrupt, path, cause, name)
	}
	return s.quarantine(name, cause)
}

// quarantine은 손상된 상태 파일을 같은 폴더의 `<이름>.corrupt-<UTC시각>`으로 옮기고 오류를 돌려준다.
// 원본을 남겨 두면 이후 쓰기가 계속 실패하고, 지우면 원인을 볼 수 없으므로 옮긴다.
func (s *Store) quarantine(name, cause string) error {
	src := filepath.Join(s.dir, name)
	dst := src + ".corrupt-" + time.Now().UTC().Format("20060102T150405.000000000Z")
	if err := os.Rename(src, dst); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// 잠금 밖의 무언가가 먼저 옮기거나 지웠다. 어느 쪽이든 원본은 이미 없다.
			return fmt.Errorf("%w(%s): %s. 파일이 이미 옮겨졌습니다", ErrCorrupt, src, cause)
		}
		return fmt.Errorf("%w(%s): %s. 옮기지 못했습니다: %v", ErrCorrupt, src, cause, err)
	}
	return fmt.Errorf("%w(%s): %s. %s로 옮겼습니다", ErrCorrupt, src, cause, dst)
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
