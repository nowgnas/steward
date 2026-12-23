package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const eventsFile = "events.jsonl"

// maxEventsBytes를 넘으면 events.jsonl을 events.jsonl.1로 돌린다(한 세대만 남김).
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
	if strings.TrimSpace(e.Type) == "" {
		return errors.New("이벤트 종류가 비어 있습니다")
	}
	e.Version = schemaVersion
	if e.At.IsZero() {
		e.At = time.Now()
	}
	e.At = e.At.UTC().Truncate(time.Second)
	e.Detail = oneLine(e.Detail, maxEventDetail)
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	return s.withLock(eventsFile, how, func() error {
		path := filepath.Join(s.dir, eventsFile)
		if fi, err := os.Stat(path); err == nil && fi.Size()+int64(len(line)) > maxEventsBytes {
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
	})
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
