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
	// LastRun은 steward worker run(worker start 포함)이 마지막으로 끝난 실행의 결과다. 이 기능 전에 만든
	// 기록에는 없다(없으면 결과를 모르는 것으로 보고 확인 필요로 올리지 않는다).
	LastRun *WorkerRun `json:"lastRun,omitempty"`
	// LastCheck는 steward worker doctor의 마지막 진단 요약이다(없으면 진단하지 않음).
	LastCheck *WorkerCheck `json:"lastCheck,omitempty"`
}

// WorkerCheck는 워커 실행 환경 진단 요약이다. 문제가 있는 항목만 "종류 대상: 분류"로 남긴다(최대 8개).
type WorkerCheck struct {
	At     time.Time `json:"at"`
	Issues []string  `json:"issues,omitempty"`
}

// WorkerRun은 실행 하나의 프로세스 상태(종료 코드)와 작업 결과(워커 보고)를 따로 담는다.
// 작업 결과는 워커가 스스로 보고한 값이라 워커 상태(Status)를 바꾸지 않는다. 완료는 사람이 확인해 정한다.
type WorkerRun struct {
	At       time.Time `json:"at"`
	ExitCode int       `json:"exitCode"`
	// Result는 done·partial·blocked(워커 보고), missing·invalid(결과 줄 없음·형식 오류), unchecked(대화형) 중 하나다.
	Result    string `json:"result"`
	Reason    string `json:"reason,omitempty"`
	Remaining string `json:"remaining,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
	// Checked는 실행이 끝난 뒤 steward worker update로 워커 기록을 갱신했는지다(사람·관리 세션이 결과를 보고
	// 상태를 정함). 참이면 status가 확인 필요로 올리지 않는다.
	Checked bool `json:"checked,omitempty"`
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
