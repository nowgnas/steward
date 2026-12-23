package hook

import (
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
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

// registerSession은 PreToolUse hook이 본 관리 세션을 sessions.json에 남긴다(enforced). 판정이 끝난 뒤에 부르고 실패는 모두 무시한다.
func registerSession(cfg config.Config, raw []byte, now time.Time) {
	recordSession(cfg, raw, now, true)
}

// recordSession은 관리 세션을 sessions.json에 남긴다. 실패는 모두 무시한다.
// transcript가 claude 세션 기록 루트 아래(심볼릭 링크를 푼 실제 경로)일 때만 남긴다. 기록 내용은 읽지 않는다.
// enforced는 이 세션의 쓰기를 PreToolUse hook이 막는지다(session-touch 경로는 false).
func recordSession(cfg config.Config, raw []byte, now time.Time, enforced bool) {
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
		ID: in.SessionID, Role: state.SessionRoleManager, CLI: config.CLIClaude, TranscriptPath: transcript, Cwd: cwd, Enforced: enforced,
	}, now)
}

func touchSession(cfg config.Config, raw []byte) { registerSession(cfg, raw, time.Now()) }

// touchInput은 session-touch 입력 중 등록 여부를 정하는 필드다.
type touchInput struct {
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
}

// SessionTouch는 Claude Code PostToolUse hook(steward hook session-touch)이다. 판정을 하지 않고, 아무것도 출력하지 않는다.
// Bash 명령의 첫 단어가 steward일 때만 그 세션을 관리 세션(enforced=false)으로 sessions.json에 남긴다.
// 입력·설정·잠금·쓰기 오류는 모두 조용히 무시한다. 호출하는 쪽은 항상 종료 코드 0으로 끝나야 한다.
// stdout은 hook 출력 자리라서 받지만 쓰지 않는다.
func SessionTouch(stdin io.Reader, stdout io.Writer, loadConfig func() (config.Config, error)) {
	defer func() { _ = recover() }()
	_ = stdout
	raw, err := io.ReadAll(io.LimitReader(stdin, maxInput+1))
	if err != nil || len(raw) > maxInput || !stewardCommand(raw) {
		return
	}
	cfg, err := loadConfig()
	if err != nil {
		return
	}
	touchSessionAt(cfg, raw, time.Now())
}

func touchSessionAt(cfg config.Config, raw []byte, now time.Time) {
	recordSession(cfg, raw, now, false)
}

// stewardCommand는 Bash 호출이고 command의 첫 단어가 정확히 steward인지 본다.
// 앞에 환경 변수 대입(FOO=1 steward …)이나 env·경로(/usr/local/bin/steward)가 붙은 경우는 보수적으로 등록하지 않는다.
func stewardCommand(raw []byte) bool {
	var in touchInput
	if json.Unmarshal(raw, &in) != nil || in.ToolName != "Bash" {
		return false
	}
	cmd, ok := stringField(in.ToolInput, "command")
	if !ok {
		return false
	}
	fields := strings.Fields(cmd)
	return len(fields) > 0 && fields[0] == "steward"
}
