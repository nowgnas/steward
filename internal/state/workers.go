package state

import (
	"errors"
	"sort"
	"syscall"
	"time"
)

const workersFile = "workers.json"

// Worker는 워커 세션 하나의 상태 기록이다. slug가 키다.
type Worker struct {
	Slug     string `json:"slug"`
	CLI      string `json:"cli"`
	Status   string `json:"status"`
	Worktree string `json:"worktree"`
	RepoRoot string `json:"repoRoot"`
	Branch   string `json:"branch"`
	Session  string `json:"session,omitempty"`
	// Model은 워커가 쓰는 모델 이름이다(선택).
	Model string `json:"model,omitempty"`
	// PID는 steward worker run이 띄운 워커 프로세스 번호다. 실행 중일 때만 있고 끝나면 0이다.
	PID       int       `json:"pid,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type workersDoc struct {
	Version int      `json:"version"`
	Workers []Worker `json:"workers"`
}

// ListWorkers는 workers.json의 모든 기록을 slug 순으로 돌려준다.
func (s *Store) ListWorkers() ([]Worker, error) {
	var doc workersDoc
	err := s.withLock(workersFile, syscall.LOCK_SH, func() error {
		return s.read(workersFile, &doc, false)
	})
	if err != nil {
		return nil, err
	}
	sortWorkers(doc.Workers)
	return doc.Workers, nil
}

// PeekWorkers는 잠금 없이 workers.json을 읽는다. hook처럼 기다리면 안 되는 곳에서 쓴다.
// 쓰기는 rename이라 읽기가 깨지지 않지만, 쓰는 중이면 직전 기록을 볼 수 있다. 상태 폴더를 만들지 않는다.
func (s *Store) PeekWorkers() ([]Worker, error) {
	var doc workersDoc
	if err := s.read(workersFile, &doc, false); err != nil {
		return nil, err
	}
	return doc.Workers, nil
}

// UpdateWorkers는 배타 잠금 안에서 기록을 읽어 fn으로 바꾼 뒤 원자적으로 쓴다.
// 개수 확인(동시 워커 상한)과 기록이 같은 잠금 안에서 일어나므로 동시 add가 상한을 넘지 않는다.
func (s *Store) UpdateWorkers(fn func([]Worker) ([]Worker, error)) error {
	if fn == nil {
		return errors.New("UpdateWorkers: fn이 nil입니다")
	}
	return s.withLock(workersFile, syscall.LOCK_EX, func() error {
		var doc workersDoc
		if err := s.read(workersFile, &doc, true); err != nil {
			return err
		}
		next, err := fn(doc.Workers)
		if err != nil {
			return err
		}
		if next == nil {
			next = []Worker{}
		}
		sortWorkers(next)
		return s.writeAtomic(workersFile, workersDoc{Version: schemaVersion, Workers: next})
	})
}

func sortWorkers(w []Worker) {
	sort.Slice(w, func(i, j int) bool { return w[i].Slug < w[j].Slug })
}
