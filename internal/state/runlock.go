package state

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrRunLocked는 같은 worktree에서 다른 워커 실행이 이미 실행 잠금을 잡고 있는 경우다.
var ErrRunLocked = errors.New("이 worktree에서 다른 워커가 이미 실행 중입니다")

// RunLock은 worktree 하나의 워커 실행 잠금이다. Release하거나 잡은 프로세스가 끝나면 풀린다.
type RunLock struct {
	f *os.File
}

// runLockName은 worktree 경로로 잠금 이름을 만든다. 심볼릭 링크를 풀어 같은 폴더가 같은 이름이 되게 한다.
func runLockName(worktree string) string {
	p := filepath.Clean(worktree)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	sum := sha256.Sum256([]byte(p))
	return "run-" + hex.EncodeToString(sum[:8])
}

// TryRunLock은 worktree의 실행 잠금(`<dir>/.run-<해시>.lock`의 LOCK_EX|LOCK_NB)을 기다리지 않고 잡는다.
// 다른 실행이 잡고 있으면 ErrRunLocked를 돌려준다. 잠금 파일은 지우지 않는다(지우면 flock 경쟁이 생김).
// 파일은 O_CLOEXEC로 열리므로 워커 자식 프로세스에는 넘어가지 않는다.
func (s *Store) TryRunLock(worktree string) (*RunLock, error) {
	f, err := s.lockFile(runLockName(worktree), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %s", ErrRunLocked, worktree)
		}
		return nil, err
	}
	return &RunLock{f: f}, nil
}

// Release는 실행 잠금을 푼다. 여러 번 불러도 된다.
func (l *RunLock) Release() {
	if l == nil || l.f == nil {
		return
	}
	syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN) //nolint:errcheck // Close에서도 풀린다
	l.f.Close()
	l.f = nil
}
