package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const eventsFile = "events.jsonl"

// maxEventsBytes를 넘으면 events.jsonl을 events.jsonl.1로 돌린다(한 세대만 남김). 지워지는 세대의 리뷰 게이트
// 판정은 review-gates.json으로 옮긴다(gate_history.go).
// 상태 뷰가 갱신마다 파일 전체를 읽으므로 크기를 묶어 둔다(변수: 테스트에서 줄임).
var maxEventsBytes int64 = 1 << 20

// maxEventDetail은 이벤트 요약(detail)의 최대 글자 수다.
const maxEventDetail = 120

// 이벤트 종류.
const (
	EventHookDenied         = "hook_denied"
	EventWorkerIntervened   = "worker_intervened"
	EventWorktreeCleaned    = "worktree_cleaned"
	EventWorkerAdded        = "worker_added"
	EventWorkerUpdated      = "worker_updated"
	EventWorkerRemoved      = "worker_removed"
	EventWorkerRunStarted   = "worker_run_started"
	EventWorkerRunCompleted = "worker_run_completed"
	EventWorkerRunFailed    = "worker_run_failed"
	EventCLILimited         = "cli_limited"
	EventCLIRecovered       = "cli_recovered"
	EventReviewRecorded     = "review_recorded"
	EventReviewPassed       = "review_passed"
	EventReviewFailed       = "review_failed"
	EventReviewUnknown      = "review_unknown"
	EventReviewDismissed    = "review_dismissed" // 사람이 통과하지 못한 리뷰 게이트를 재리뷰하지 않기로 정함(detail: 사유)
	EventReviewSaved        = "review_saved"
	EventNotifySent         = "notify_sent"
	EventNotifyFailed       = "notify_failed"
	// EventUserFeedback은 사용자가 재지시·불수용·오작업을 명시적으로 지적한 기록이다(kind: redo|reject|wrong,
	// detail: "category <spec|verify|scope|style|other>"). 자유 텍스트는 넣지 않는다.
	EventUserFeedback = "user_feedback"
)

// Event는 events.jsonl의 한 줄이다. 소스 코드·토큰·로컬 경로는 넣지 않는다(Detail은 짧은 비민감 요약).
type Event struct {
	Version       int       `json:"version"`
	DurationKnown bool      `json:"-"`
	Tool          string    `json:"tool,omitempty"`
	Kind          string    `json:"kind,omitempty"`
	DurationSec   float64   `json:"durationSec,omitempty"`
	At            time.Time `json:"at"`
	Type          string    `json:"type"`
	Slug          string    `json:"slug,omitempty"`
	CLI           string    `json:"cli,omitempty"`
	Status        string    `json:"status,omitempty"`
	Detail        string    `json:"detail,omitempty"`
	// Repo는 이벤트가 속한 저장소의 정규화 원격 식별자(`host/owner/repo`)다. 로컬 경로는 넣지 않는다.
	// 원격을 모르거나 이 필드 전 이벤트면 비어 있다.
	Repo string `json:"repo,omitempty"`
}

// AppendEvent는 이벤트 한 줄을 events.jsonl 끝에 더한다. At이 비면 지금(UTC, 초 단위)을 쓴다.
// 호출하는 쪽은 실패를 경고로만 다뤄야 한다(이벤트 기록이 본 작업을 실패로 만들지 않음).
func (s *Store) AppendEvent(e Event) error {
	return s.appendEvent(e, syscall.LOCK_EX)
}

// TryAppendEvent never waits for another event writer.
func (s *Store) TryAppendEvent(e Event) error {
	return s.appendEvent(e, syscall.LOCK_EX|syscall.LOCK_NB)
}

func (s *Store) appendEvent(e Event, how int) error {
	line, err := eventLine(e)
	if err != nil {
		return err
	}
	return s.withLock(eventsFile, how, func() error { return s.appendLineLocked(line) })
}

// eventLine은 e를 events.jsonl 한 줄(줄바꿈 포함)로 만든다. At이 비면 지금(UTC, 초 단위)을 쓴다.
func eventLine(e Event) ([]byte, error) {
	if strings.TrimSpace(e.Type) == "" {
		return nil, errors.New("이벤트 종류가 비어 있습니다")
	}
	e.Version = schemaVersion
	if e.At.IsZero() {
		e.At = time.Now()
	}
	e.At = e.At.UTC().Truncate(time.Second)
	e.Detail = oneLine(e.Detail, maxEventDetail)
	line, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}

// appendLineLocked는 events.jsonl 배타 잠금 안에서 한 줄을 더한다(필요하면 먼저 회전).
func (s *Store) appendLineLocked(line []byte) error {
	path := filepath.Join(s.dir, eventsFile)
	if fi, err := os.Stat(path); err == nil && fi.Size()+int64(len(line)) > maxEventsBytes {
		// 지워질 events.jsonl.1의 리뷰 게이트 판정을 먼저 옮긴다. 옮기지 못하면 돌리지 않는다(열린 게이트가 사라짐).
		if err := s.carryGateHistory(); err != nil {
			return fmt.Errorf("이벤트 로그를 돌리지 못했습니다: %w", err)
		}
		if err := os.Rename(path, path+".1"); err != nil {
			return fmt.Errorf("이벤트 로그를 돌리지 못했습니다: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("이벤트 로그를 열 수 없습니다: %w", err)
	}
	// 이전 쓰기가 줄 중간에서 끊겼으면 줄을 바꾼 뒤 쓴다. 깨진 줄에 이어 붙어 이 이벤트까지 못 읽게 되지 않게 한다.
	if unterminated, err := lastByteNotNewline(f); err != nil {
		f.Close()
		return fmt.Errorf("이벤트 로그를 읽을 수 없습니다: %w", err)
	} else if unterminated {
		line = append([]byte{'\n'}, line...)
	}
	if _, err := f.Write(line); err != nil {
		f.Close()
		return fmt.Errorf("이벤트 로그 쓰기 실패: %w", err)
	}
	return f.Close()
}

// lastByteNotNewline은 파일이 비어 있지 않고 마지막 바이트가 줄바꿈이 아닌지 본다.
func lastByteNotNewline(f *os.File) (bool, error) {
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return false, err
	}
	var b [1]byte
	if _, err := f.ReadAt(b[:], fi.Size()-1); err != nil {
		return false, err
	}
	return b[0] != '\n', nil
}

// ListEvents는 이벤트를 오래된 순으로 돌려준다. n > 0이면 마지막 n건만 돌려준다.
// events.jsonl에서 모자라면(n <= 0이면 항상) 회전된 events.jsonl.1을 앞에 붙여 읽는다.
// 회전 직후에도 최근 이벤트·리뷰 게이트 경고가 사라지지 않게 한다.
// 해석할 수 없는 줄(손상·모르는 버전·종류 없음)은 건너뛴다. 상태 뷰가 한 줄 때문에 멈추지 않게 한다.
func (s *Store) ListEvents(n int) ([]Event, error) {
	var cur, old []byte
	err := s.withLock(eventsFile, syscall.LOCK_SH, func() error {
		path := filepath.Join(s.dir, eventsFile)
		var err error
		if cur, err = readIfExists(path); err != nil {
			return err
		}
		if n > 0 && len(parseEvents(cur)) >= n {
			return nil
		}
		old, err = readIfExists(path + ".1")
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("이벤트 로그를 읽을 수 없습니다: %w", err)
	}
	out := append(parseEvents(old), parseEvents(cur)...)
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}

// EventMark는 어느 시점의 이벤트 로그 위치다(MarkEvents). 이벤트 시각은 초 단위라 같은 초의 앞뒤를 가르지
// 못하므로, "이 시점 뒤에 더해진 이벤트"는 시각 대신 파일과 그 크기로 가른다.
type EventMark struct {
	ok  bool
	cur eventFileMark // 표시 시점의 events.jsonl
	old eventFileMark // 표시 시점의 events.jsonl.1
}

// eventFileMark는 표시 시점의 로그 파일 하나다. 회전이 여러 번 일어나면 지워진 파일의 inode 번호를 새 파일이
// 다시 받을 수 있으므로, 같은 파일인지는 inode와 함께 표시 시점 크기·끝부분 내용으로 확인한다(로그는 덧붙이기만 함).
type eventFileMark struct {
	fi   os.FileInfo // 없으면 nil
	size int64
	tail []byte
}

// eventMarkTail은 같은 파일인지 확인할 때 대조하는 끝부분 길이다(마지막 이벤트 줄의 시각·종류를 담을 만큼).
const eventMarkTail = 512

// MarkEvents는 지금의 이벤트 로그 위치를 기억한다. 뒤에 ListEventsSince로 이 위치 뒤에 더해진 이벤트만 읽는다.
func (s *Store) MarkEvents() (EventMark, error) {
	m := EventMark{}
	err := s.withLock(eventsFile, syscall.LOCK_SH, func() error {
		path := filepath.Join(s.dir, eventsFile)
		var err error
		if m.cur, err = markEventFile(path); err != nil {
			return err
		}
		m.old, err = markEventFile(path + ".1")
		return err
	})
	if err != nil {
		return EventMark{}, fmt.Errorf("이벤트 로그 위치를 읽을 수 없습니다: %w", err)
	}
	m.ok = true
	return m, nil
}

func markEventFile(path string) (eventFileMark, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return eventFileMark{}, nil
	}
	if err != nil {
		return eventFileMark{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return eventFileMark{}, err
	}
	tail, err := readTail(f, fi.Size())
	if err != nil {
		return eventFileMark{}, err
	}
	return eventFileMark{fi: fi, size: fi.Size(), tail: tail}, nil
}

// readTail은 파일의 [size-eventMarkTail, size) 부분을 읽는다.
func readTail(f *os.File, size int64) ([]byte, error) {
	from := max(size-eventMarkTail, 0)
	buf := make([]byte, size-from)
	if _, err := f.ReadAt(buf, from); err != nil {
		return nil, err
	}
	return buf, nil
}

// same은 연 파일 f(정보 fi)가 표시 시점의 그 파일(덧붙임만 했을 수 있음)인지다.
func (m eventFileMark) same(f *os.File, fi os.FileInfo) bool {
	if m.fi == nil || !os.SameFile(fi, m.fi) || fi.Size() < m.size {
		return false
	}
	tail, err := readTail(f, m.size)
	return err == nil && bytes.Equal(tail, m.tail)
}

// ListEventsSince는 m 뒤에 더해진 이벤트만 오래된 순으로 돌려준다. 그 사이 로그가 돌아갔어도(회전) 맞게 읽는다:
//   - 표시 때의 events.jsonl과 같은 파일(지금 events.jsonl이든, 돌아간 events.jsonl.1이든)은 표시 때 크기 뒤만 읽는다.
//   - 표시 때의 events.jsonl.1과 같은 파일은 읽지 않는다(전부 표시 전 이벤트).
//   - 그 밖의 파일은 표시 뒤에 새로 생긴 것이라 전부 읽는다.
//
// 표시하지 않은 위치(MarkEvents 실패)면 아무것도 돌려주지 않는다(표시 전 이벤트를 섞지 않음).
//
// 로그는 한 세대(events.jsonl.1)만 남기므로, 표시 뒤에 두 번 이상 돌아가면 표시 때의 events.jsonl은 이미
// 지워져 그 안의 표시 뒤 이벤트는 읽지 못한다(세 번 이상이면 그 사이에 생겼다 지워진 세대도). 이때도 남은
// 파일은 표시 뒤에 생긴 것이라 표시 전 이벤트를 섞지 않는다(누락만 있고 잘못 섞이지 않음). 회전은 1MB마다라
// 실행 한 번 동안 두 번 돌아가는 일은 드물다.
func (s *Store) ListEventsSince(m EventMark) ([]Event, error) {
	if !m.ok {
		return nil, nil
	}
	var out []Event
	err := s.withLock(eventsFile, syscall.LOCK_SH, func() error {
		path := filepath.Join(s.dir, eventsFile)
		for _, p := range []string{path + ".1", path} {
			data, err := readSinceMark(p, m)
			if err != nil {
				return err
			}
			out = append(out, parseEvents(data)...)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("이벤트 로그를 읽을 수 없습니다: %w", err)
	}
	return out, nil
}

// readSinceMark는 파일 하나에서 표시 뒤에 더해진 부분을 읽는다. 연 파일을 기준으로 판단한다.
func readSinceMark(path string, m EventMark) ([]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var from int64
	switch {
	case m.cur.same(f, fi):
		from = m.cur.size
	case m.old.same(f, fi):
		return nil, nil
	}
	// 표시 위치가 줄 중간이면(이전 쓰기가 끊김) 앞부분 조각은 parseEvents가 해석하지 못해 건너뛴다.
	return io.ReadAll(io.NewSectionReader(f, from, fi.Size()-from))
}

func readIfExists(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func parseEvents(data []byte) []Event {
	var out []Event
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var e Event
		if json.Unmarshal(line, &e) != nil || e.Version != schemaVersion || e.Type == "" {
			continue
		}
		out = append(out, e)
	}
	return out
}

// oneLine은 줄바꿈·제어 문자를 공백으로 바꾸고 n글자로 자른다.
func oneLine(s string, n int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }), " ")
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// UnmarshalJSON preserves whether legacy events actually supplied a duration.
func (e *Event) UnmarshalJSON(data []byte) error {
	type eventAlias Event
	var v struct {
		*eventAlias
		Duration *float64 `json:"durationSec"`
	}
	v.eventAlias = (*eventAlias)(e)
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	e.DurationKnown = v.Duration != nil
	if v.Duration != nil {
		e.DurationSec = *v.Duration
	}
	return nil
}
