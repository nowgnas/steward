package hook

import (
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/session"
	"github.com/nowgnas/steward/internal/state"
)

// sessionInput은 PreToolUse 입력 중 관리 세션 등록에 쓰는 필드다. 판정에는 쓰지 않는다.
type sessionInput struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
}

// registerSession은 관리 세션을 sessions.json에 남긴다. 판정이 끝난 뒤에 부르고 실패는 모두 무시한다.
// transcript가 claude 세션 기록 루트 아래(심볼릭 링크를 푼 실제 경로)일 때만 남긴다. 기록 내용은 읽지 않는다.
func registerSession(cfg config.Config, raw []byte, now time.Time) {
	defer func() { _ = recover() }()
	if cfg.StateDir == "" {
		return
	}
	var in sessionInput
	if json.Unmarshal(raw, &in) != nil || !session.SafeID(in.SessionID) {
		return
	}
	transcript, err := session.Resolve(cfg.SessionLogRoot(config.CLIClaude), in.TranscriptPath)
	if err != nil {
		return
	}
	cwd := ""
	if filepath.IsAbs(in.Cwd) {
		cwd = filepath.Clean(in.Cwd)
	}
	_, _ = state.Open(cfg.StateDir).TouchSession(state.Session{
		ID: in.SessionID, Role: state.SessionRoleManager, CLI: config.CLIClaude, TranscriptPath: transcript, Cwd: cwd,
	}, now)
}

func touchSession(cfg config.Config, raw []byte) { registerSession(cfg, raw, time.Now()) }
