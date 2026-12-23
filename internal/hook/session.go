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
	"github.com/nowgnas/steward/internal/worker"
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
// 진행 중인 워커의 세션(기록된 session id, worktree 안의 cwd)은 남기지 않는다.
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

// CodexSessionTouch는 Codex lifecycle hook에서 관리 세션을 등록한다. 판정이나 출력을 하지 않는다.
func CodexSessionTouch(stdin io.Reader, stdout io.Writer, loadConfig func() (config.Config, error)) {
	defer func() { _ = recover() }()
	_ = stdout
	raw, err := io.ReadAll(io.LimitReader(stdin, maxInput+1))
	if err != nil || len(raw) > maxInput {
		return
	}
	cfg, err := loadConfig()
	if err != nil {
		return
	}
	touchCodexSession(cfg, raw, time.Now())
}

func touchCodexSession(cfg config.Config, raw []byte, now time.Time) {
	defer func() { _ = recover() }()
	if cfg.StateDir == "" {
		return
	}
	var in sessionInput
	if json.Unmarshal(raw, &in) != nil || !session.SafeID(in.SessionID) || workerSession(cfg, in) {
		return
	}
	// SessionStart 때는 transcript 경로가 비었거나 rollout 파일이 아직 없을 수 있다. 그때는 기록 경로 없이 등록해
	// status가 context를 모름으로 보이게 하고, 다음 hook(PostToolUse)에서 파일이 생기면 경로를 채운다
	// (경로가 바뀌면 TouchSession이 60초 스로틀과 관계없이 다시 쓴다). 루트 밖 경로를 받으면 등록하지 않는다.
	transcript := ""
	if in.TranscriptPath != "" {
		real, _, err := session.ResolvePending(cfg.SessionLogRoot(config.CLICodex), in.TranscriptPath)
		if err != nil {
			return
		}
		transcript = real
	}
	st := state.Open(cfg.StateDir)
	if transcript == "" {
		// 이미 기록된 경로는 빈 값으로 지우지 않는다(이벤트마다 값이 다르거나 파일이 잠시 안 보일 수 있음).
		if list, err := st.ListSessions(); err == nil {
			for _, cur := range list {
				if cur.ID == in.SessionID && cur.CLI == config.CLICodex && cur.TranscriptPath != "" {
					transcript = cur.TranscriptPath
					break
				}
			}
		}
	}
	cwd := ""
	if filepath.IsAbs(in.Cwd) {
		cwd = filepath.Clean(in.Cwd)
	}
	_, _ = st.TouchSession(state.Session{
		ID: in.SessionID, Role: state.SessionRoleManager, CLI: config.CLICodex, TranscriptPath: transcript, Cwd: cwd,
	}, now)
}

func touchSessionAt(cfg config.Config, raw []byte, now time.Time) {
	defer func() { _ = recover() }()
	if cfg.StateDir == "" {
		return
	}
	var in sessionInput
	if json.Unmarshal(raw, &in) != nil || workerSession(cfg, in) {
		return
	}
	recordSession(cfg, raw, now, false)
}

// workerSession은 session-touch 입력이 진행 중인(완료가 아닌) 워커의 세션인지 본다.
// 워커 기록의 session id와 같거나, cwd가 워커 worktree 안이면 워커다. 워커 기록을 읽지 못하면 false(등록한다).
// 잠금은 잡지 않는다.
func workerSession(cfg config.Config, in sessionInput) bool {
	workers, err := state.Open(cfg.StateDir).PeekWorkers()
	if err != nil {
		return false
	}
	cwd := ""
	if filepath.IsAbs(in.Cwd) {
		cwd = filepath.Clean(in.Cwd)
	}
	for _, w := range workers {
		if w.Status == worker.StatusDone {
			continue
		}
		if w.Session != "" && w.Session == in.SessionID {
			return true
		}
		if cwd != "" && filepath.IsAbs(w.Worktree) && (within(cwd, w.Worktree) || withinReal(cwd, w.Worktree)) {
			return true
		}
	}
	return false
}

// within은 p가 dir 자신이거나 그 아래인지 본다(경로 문자열 기준).
func within(p, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), p)
	return err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// withinReal은 dir의 심볼릭 링크를 푼 경로로 within을 다시 본다(macOS의 /var → /private/var 등).
func withinReal(p, dir string) bool {
	real, err := filepath.EvalSymlinks(dir)
	return err == nil && real != filepath.Clean(dir) && within(p, real)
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
