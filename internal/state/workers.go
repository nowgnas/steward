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
	// Effort는 worker start가 넘길 추론 노력(low·medium·high·xhigh·max)이다(선택). 비면 CLI 기본값이다.
	Effort string `json:"effort,omitempty"`
	// PID는 steward worker run이 띄운 워커 프로세스 번호다. 실행 중일 때만 있고 끝나면 0이다.
	PID       int       `json:"pid,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// LastRun은 steward worker run(worker start 포함)이 마지막으로 끝난 실행의 결과다. 이 기능 전에 만든
	// 기록에는 없다(없으면 결과를 모르는 것으로 보고 확인 필요로 올리지 않는다).
	LastRun *WorkerRun `json:"lastRun,omitempty"`
	// LastCheck는 steward worker doctor의 마지막 진단 요약이다(없으면 진단하지 않음).
	LastCheck *WorkerCheck `json:"lastCheck,omitempty"`
	// Project는 워커 worktree가 속한 설정 projects의 id다(worktree 기록에서 옮김).
	Project string `json:"project,omitempty"`
	// Resources는 이 작업에만 준 worktree 밖 읽기·쓰기 경로다(worker add --read·--write). 등록된 프로젝트의
	// 승인 범위 안만 받고, 실행할 때 설정으로 다시 확인한다. 전역 설정(workerWritableDirs)으로 올리지 않는다.
	Resources []TaskResource `json:"resources,omitempty"`
}

// TaskResource는 작업 하나에 준 추가 리소스다. Access는 read 또는 write, Path는 심볼릭 링크를 푼 절대 경로다.
type TaskResource struct {
	Access  string `json:"access"`
	Path    string `json:"path"`
	Project string `json:"project"`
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
	// EvidenceCheck는 워커 보고(완료·부분 완료)의 근거를 steward가 기계적으로 대조한 결과다. 대조하지 않은
	// 실행(대화형·결과 줄 없음·막힘 보고)과 이 기능 전 기록에는 없다.
	EvidenceCheck *EvidenceCheck `json:"evidenceCheck,omitempty"`
}

// EvidenceCheck는 worktree 변경 통계와 기록된 검증 실행을 워커가 적은 근거(evidence)와 대조한 결과다.
// 파일 이름·내용은 남기지 않고 개수와 줄 수만 남긴다.
type EvidenceCheck struct {
	// ChangesKnown은 기록된 기준 커밋 대비 변경을 읽었는지다. 거짓이면 아래 개수·줄 수는 모르는 값(0)이다.
	ChangesKnown     bool `json:"changesKnown"`
	ChangedFiles     int  `json:"changedFiles"`
	TestFilesChanged int  `json:"testFilesChanged"`
	Additions        int  `json:"additions"`
	Deletions        int  `json:"deletions"`
	// Commands는 evidence에서 찾은 검증 명령 이름(go test, make test 등)이다.
	Commands []string `json:"commands,omitempty"`
	// CommandsRecorded는 Commands가 있을 때 그 모든 명령을 이 실행 중의 검증 기록(events.jsonl)에서 찾았는지다.
	CommandsRecorded bool `json:"commandsRecorded,omitempty"`
	// CommandsConfirmed는 Commands 중 이 실행 중의 검증 기록에서 찾은 명령이다(기록 메모에 같은 명령 이름이 있음).
	// 이 필드 전 기록에는 없다(그때는 CommandsRecorded가 참이면 모든 명령을 확인한 것으로 읽음).
	CommandsConfirmed []string `json:"commandsConfirmed,omitempty"`
	// VerificationUnspecified는 이 실행 중 명령 이름을 알 수 없는 검증 기록(메모 없는 worker intervene --kind test 등)이
	// 있었는지다. 어떤 명령을 확인했는지 모르므로 Commands의 확인에는 쓰지 않는다.
	VerificationUnspecified bool `json:"verificationUnspecified,omitempty"`
	// CitationsChecked는 evidence·reason에서 찾아 확인한 파일·줄·커밋 인용 수, CitationsMissing은 그중 없는 것,
	// CitationsUnverified는 확인하지 못한 것(worktree 밖 경로·심볼릭 링크 등)이다. 인용한 이름은 남기지 않는다.
	CitationsChecked    int `json:"citationsChecked,omitempty"`
	CitationsMissing    int `json:"citationsMissing,omitempty"`
	CitationsUnverified int `json:"citationsUnverified,omitempty"`
	// Findings는 불일치·확인 못 함 항목의 코드다(worker.Finding* 상수).
	Findings []string `json:"findings,omitempty"`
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
