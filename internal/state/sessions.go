package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"syscall"
	"time"
)

const sessionsFile = "sessions.json"

// 세션 역할.
const SessionRoleManager = "manager"

// 같은 세션을 마지막 기록 뒤 SessionTouchInterval 안에 다시 보면 sessions.json을 다시 쓰지 않는다(hook이 도구 호출마다 불리므로).
const SessionTouchInterval = 60 * time.Second

// EnforcedCarry 안에 pre-tool-use가 enforced로 기록한 세션은 등록 전용 기록(enforced=false)이 덮지 않는다.
// 같은 세션에 두 hook이 함께 걸려 있으면 pre-tool-use가 도구 호출마다(쓰기는 SessionTouchInterval마다) lastSeen을 갱신하므로
// 이 시간 안에 늘 기록이 있다. 그보다 오래된 enforced 기록은 hook 없이 이어 연 세션(claude --resume 등)일 수 있으므로 false로 바꾼다.
const EnforcedCarry = 2 * SessionTouchInterval

// sessionKeep보다 오래 보이지 않은 세션 기록은 다음 쓰기 때 지운다.
const sessionKeep = 7 * 24 * time.Hour

// maxSessions는 sessions.json에 남기는 최대 세션 수다. 오래된 것부터 버린다.
const maxSessions = 50

// ErrSessionBusy는 다른 곳이 sessions.json 잠금을 잡고 있어 기록을 건너뛴 경우다.
var ErrSessionBusy = errors.New("세션 기록 잠금을 잡지 못해 건너뜁니다")

// Session은 hook이 본 관리 세션 하나다. 대화 본문은 없고 경로·시각만 둔다.
type Session struct {
	ID             string    `json:"id"`
	Role           string    `json:"role"`
	CLI            string    `json:"cli"`
	TranscriptPath string    `json:"transcriptPath"`
	Cwd            string    `json:"cwd"`
	FirstSeen      time.Time `json:"firstSeen"`
	LastSeen       time.Time `json:"lastSeen"`
	// Enforced는 PreToolUse hook(steward hook pre-tool-use)이 쓰기를 막는 세션이라는 뜻이다.
	// 등록만 하는 session-touch hook으로 남은 세션은 false다. EnforcedCarry 안의 true 기록은 false로 덮지 않는다.
	// JSON에서는 false일 때만 "enforced": false를 쓰고, 필드가 없으면(이 필드가 생기기 전 기록 포함) true로 읽는다.
	Enforced bool `json:"-"`
}

// sessionJSON은 Session의 저장 형식이다. enforced는 false일 때만 남긴다.
type sessionJSON struct {
	ID             string    `json:"id"`
	Role           string    `json:"role"`
	CLI            string    `json:"cli"`
	TranscriptPath string    `json:"transcriptPath"`
	Cwd            string    `json:"cwd"`
	FirstSeen      time.Time `json:"firstSeen"`
	LastSeen       time.Time `json:"lastSeen"`
	Enforced       *bool     `json:"enforced,omitempty"`
}

// MarshalJSON은 enforced 세션이면 enforced 필드를 생략한다(예전 기록과 같은 모양).
func (s Session) MarshalJSON() ([]byte, error) {
	out := sessionJSON{ID: s.ID, Role: s.Role, CLI: s.CLI, TranscriptPath: s.TranscriptPath, Cwd: s.Cwd, FirstSeen: s.FirstSeen, LastSeen: s.LastSeen}
	if !s.Enforced {
		f := false
		out.Enforced = &f
	}
	return json.Marshal(out)
}

// UnmarshalJSON은 enforced 필드가 없으면 true로 읽는다.
func (s *Session) UnmarshalJSON(data []byte) error {
	var in sessionJSON
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	*s = Session{ID: in.ID, Role: in.Role, CLI: in.CLI, TranscriptPath: in.TranscriptPath, Cwd: in.Cwd, FirstSeen: in.FirstSeen, LastSeen: in.LastSeen,
		Enforced: in.Enforced == nil || *in.Enforced}
	return nil
}

type sessionsDoc struct {
	Version  int       `json:"version"`
	Sessions []Session `json:"sessions"`
}

// ListSessions는 sessions.json의 기록을 최근에 본 순으로 돌려준다.
func (s *Store) ListSessions() ([]Session, error) {
	var doc sessionsDoc
	err := s.withLock(sessionsFile, syscall.LOCK_SH, func() error {
		return s.read(sessionsFile, &doc, false)
	})
	if err != nil {
		return nil, err
	}
	sortSessions(doc.Sessions)
	return doc.Sessions, nil
}

// TouchSession은 세션을 기록하거나 lastSeen을 now로 바꾼다. 같은 id·경로를 SessionTouchInterval 안에
// 이미 기록했으면 쓰지 않고 false를 돌려준다. 잠금은 기다리지 않는다(다른 곳이 잡고 있으면 ErrSessionBusy).
// in.Enforced가 false인데 같은 id가 EnforcedCarry 안에 Enforced로 기록돼 있으면 쓰지 않는다(그 세션은 pre-tool-use가 갱신한다).
// 그보다 오래된 Enforced 기록은 false로 바꾼다.
// hook에서 부르므로 호출하는 쪽은 오류를 무시해야 한다.
func (s *Store) TouchSession(in Session, now time.Time) (bool, error) {
	if in.ID == "" || in.Role == "" || in.CLI == "" {
		return false, errors.New("세션 id·role·cli는 비어 있을 수 없습니다")
	}
	now = now.UTC().Truncate(time.Second)
	// 대부분의 호출은 60초 안의 재호출이므로 잠금 없이 먼저 읽어 쓰기를 건너뛴다(쓰기는 rename이라 읽기가 깨지지 않는다).
	var cur sessionsDoc
	if s.read(sessionsFile, &cur, false) == nil && fresh(cur.Sessions, in, now) {
		return false, nil
	}
	lf, err := s.lockFile(sessionsFile, syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return false, ErrSessionBusy
		}
		return false, err
	}
	defer lf.Close()
	var doc sessionsDoc
	if err := s.read(sessionsFile, &doc, true); err != nil {
		return false, err
	}
	if fresh(doc.Sessions, in, now) {
		return false, nil
	}
	in.LastSeen = now
	in.FirstSeen = now
	kept := make([]Session, 0, len(doc.Sessions)+1)
	for _, cur := range doc.Sessions {
		if cur.ID == in.ID {
			if !cur.FirstSeen.IsZero() {
				in.FirstSeen = cur.FirstSeen
			}
			continue
		}
		if now.Sub(cur.LastSeen) <= sessionKeep {
			kept = append(kept, cur)
		}
	}
	kept = append(kept, in)
	sortSessions(kept)
	if len(kept) > maxSessions {
		kept = kept[:maxSessions]
	}
	if err := s.writeAtomic(sessionsFile, sessionsDoc{Version: schemaVersion, Sessions: kept}); err != nil {
		return false, fmt.Errorf("%s 쓰기 실패: %w", sessionsFile, err)
	}
	return true, nil
}

// fresh는 다시 쓸 필요가 없는지 본다.
//   - 같은 세션(id·경로·cwd)을 SessionTouchInterval 안에 같은 enforced 값 이상으로 기록했다.
//     기록이 enforced가 아닌데 in이 enforced면 바로 올려야 하므로 fresh가 아니다.
//   - in이 등록 전용(enforced=false)이고 같은 id가 EnforcedCarry 안에 enforced로 기록돼 있다.
//     이때 lastSeen도 늘리지 않아야 hook 없이 이어 연 세션이 enforced를 계속 이어받지 않는다.
func fresh(list []Session, in Session, now time.Time) bool {
	for _, cur := range list {
		if cur.ID != in.ID {
			continue
		}
		d := now.Sub(cur.LastSeen)
		if cur.Enforced && !in.Enforced && d >= 0 && d <= EnforcedCarry {
			return true
		}
		if cur.TranscriptPath == in.TranscriptPath && cur.Cwd == in.Cwd && cur.Role == in.Role && cur.CLI == in.CLI &&
			(cur.Enforced || !in.Enforced) {
			return d >= 0 && d <= SessionTouchInterval
		}
		return false
	}
	return false
}

func sortSessions(list []Session) {
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].LastSeen.Equal(list[j].LastSeen) {
			return list[i].LastSeen.After(list[j].LastSeen)
		}
		return list[i].ID < list[j].ID
	})
}
