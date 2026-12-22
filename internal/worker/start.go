package worker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nowgnas/steward/internal/config"
)

// worker start 실행 방식.
const (
	ModeHeadless = "headless" // worker run과 같은 경로로 실행하고 출력은 로그 파일에 남김
	ModeTerminal = "terminal" // 터미널 앱 새 탭에서 대화형으로 띄움
)

// 터미널 앱.
const (
	TerminalRex     = "rex"
	TerminalGhostty = "ghostty"

	RexApp     = "/Applications/Rex Beta.app"
	GhosttyApp = "/Applications/Ghostty.app"
)

// MaxPromptBytes는 지시문 파일 크기 상한이다. 지시문은 명령 인자 하나로 넘기므로
// 인자 하나의 길이 제한(Linux 128KiB)보다 작게 둔다.
const MaxPromptBytes = 100 << 10

// ErrPromptOutsideNotes는 지시문 파일이 상태 폴더의 notes/ 아래가 아닌 경우다(사용법 오류).
var ErrPromptOutsideNotes = errors.New("지시문 파일은 상태 폴더의 notes/ 아래만 쓸 수 있습니다")

// ErrBadPrompt는 지시문 내용이 인자로 넘길 수 없는 경우다(사용법 오류).
var ErrBadPrompt = errors.New("지시문을 쓸 수 없습니다")

// ErrStartUnsupported는 worker start가 다루지 않는 입력이다(사용법 오류).
var ErrStartUnsupported = errors.New("worker start가 지원하지 않는 값입니다")

// modelPattern은 명령 인자·셸 명령에 그대로 넣어도 되는 모델 이름이다.
var modelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,99}$`)

// ValidModel은 model이 worker start가 넘길 수 있는 모델 이름인지 본다.
func ValidModel(model string) bool { return modelPattern.MatchString(model) }

// ReadPrompt는 notesDir(상태 폴더의 notes/) 아래의 지시문 파일을 읽는다. 심볼릭 링크를 푼 실제
// 경로가 notes/ 아래여야 하고, 일반 파일·100KiB 이하·비어 있지 않은 UTF-8 텍스트여야 한다.
// 앞뒤 공백은 지운다. 지시문이 '-'로 시작하면 CLI가 옵션으로 읽으므로 거부한다.
func ReadPrompt(notesDir, path string) (string, string, error) {
	if notesDir == "" {
		return "", "", fmt.Errorf("%w: 상태 폴더를 알 수 없습니다", ErrPromptOutsideNotes)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	notesReal, err := filepath.EvalSymlinks(notesDir)
	if err != nil {
		return "", "", fmt.Errorf("%w: notes 폴더가 없습니다(%s)", ErrPromptOutsideNotes, notesDir)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", fmt.Errorf("지시문 파일을 찾을 수 없습니다(%s): %w", path, err)
	}
	if real == notesReal || !under(notesReal, real) {
		return "", "", fmt.Errorf("%w: %s (notes: %s)", ErrPromptOutsideNotes, path, notesDir)
	}
	f, err := os.Open(real)
	if err != nil {
		return "", "", fmt.Errorf("지시문 파일을 열 수 없습니다(%s): %w", path, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", "", err
	}
	// 확인한 뒤 연 사이에 링크로 바뀌지 않았는지 본다.
	if li, err := os.Lstat(real); err != nil || !os.SameFile(fi, li) {
		return "", "", fmt.Errorf("%w: 확인하는 동안 파일이 바뀌었습니다: %s", ErrPromptOutsideNotes, path)
	}
	if !fi.Mode().IsRegular() {
		return "", "", fmt.Errorf("%w: 일반 파일이 아닙니다: %s", ErrBadPrompt, path)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxPromptBytes+1))
	if err != nil {
		return "", "", err
	}
	if len(data) > MaxPromptBytes {
		return "", "", fmt.Errorf("%w: %d바이트를 넘습니다: %s", ErrBadPrompt, MaxPromptBytes, path)
	}
	text := strings.TrimSpace(string(data))
	switch {
	case text == "":
		return "", "", fmt.Errorf("%w: 비어 있습니다: %s", ErrBadPrompt, path)
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		return "", "", fmt.Errorf("%w: UTF-8 텍스트가 아닙니다: %s", ErrBadPrompt, path)
	case strings.HasPrefix(text, "-"):
		return "", "", fmt.Errorf("%w: '-'로 시작하면 CLI가 옵션으로 읽습니다. 첫 줄을 바꾸세요: %s", ErrBadPrompt, path)
	}
	return text, real, nil
}

// StartArgv는 worker start가 실행할 워커 명령과 그 안의 지시문 위치(인덱스)를 돌려준다.
//
//   - codex headless: codex exec -m <모델> --sandbox workspace-write <지시문>
//   - claude headless: claude -p <지시문> --model <모델> --permission-mode acceptEdits
//     (지시문은 --allowedTools 같은 가변 인자 옵션이 뒤에 붙어도 먹히지 않게 -p 바로 뒤에 둔다)
//   - codex terminal: codex -m <모델> <지시문>
//   - claude terminal: claude --model <모델> <지시문>
func StartArgv(cli, mode, model, prompt string) ([]string, int, error) {
	if !ValidModel(model) {
		return nil, 0, fmt.Errorf("%w: 모델 이름 %q", ErrStartUnsupported, model)
	}
	switch {
	case cli == config.CLICodex && mode == ModeHeadless:
		return []string{cli, "exec", "-m", model, "--sandbox", "workspace-write", prompt}, 6, nil
	case cli == config.CLIClaude && mode == ModeHeadless:
		return []string{cli, "-p", prompt, "--model", model, "--permission-mode", "acceptEdits"}, 2, nil
	case cli == config.CLICodex && mode == ModeTerminal:
		return []string{cli, "-m", model, prompt}, 3, nil
	case cli == config.CLIClaude && mode == ModeTerminal:
		return []string{cli, "--model", model, prompt}, 3, nil
	// 샌드박스 안에서는 셸 명령이 승인 없이 실행되고 worktree 밖 쓰기는 실행 전에 거부된다.
	// --force(전부 실행)는 샌드박스 제한까지 풀어 홈 폴더에도 쓰므로 쓰지 않는다(cursor-agent 2026.09 확인).
	// --trust는 처음 보는 worktree의 신뢰 확인 질문을 건너뛴다(steward가 만든 worktree만 연다).
	case cli == config.CLICursor && mode == ModeHeadless:
		return []string{config.Command(cli, nil), "-p", prompt, "--model", model, "--sandbox", "enabled", "--trust", "--output-format", "text"}, 2, nil
	case cli == config.CLICursor && mode == ModeTerminal:
		return []string{config.Command(cli, nil), "--model", model, prompt}, 3, nil
	case mode != ModeHeadless && mode != ModeTerminal:
		return nil, 0, fmt.Errorf("%w: --mode %q (가능한 값: %s, %s)", ErrStartUnsupported, mode, ModeHeadless, ModeTerminal)
	}
	return nil, 0, fmt.Errorf("%w: CLI %q (claude·codex·cursor만 띄울 수 있습니다)", ErrStartUnsupported, cli)
}

// TabCommand는 터미널 새 탭에서 실행할 셸 명령이다. 워커는 stewardExe의 `worker run`으로 감싸
// worktree 확인·PID·이벤트 기록을 거친다. 지시문은 인용하지 않고 promptFile에서 "$(cat ...)"로 읽어
// 셸·AppleScript 인용 문제가 생기지 않게 한다. argv[promptIdx]는 이 자리로 바뀐다.
func TabCommand(stewardExe, cli, dir string, argv []string, promptIdx int, promptFile string) (string, error) {
	for _, v := range []string{stewardExe, dir, promptFile} {
		if strings.ContainsAny(v, "\x00\n\r") {
			return "", fmt.Errorf("%w: 경로에 줄바꿈이 있습니다: %q", ErrStartUnsupported, v)
		}
	}
	parts := []string{ShellQuote(stewardExe), "worker", "run", "--cli", cli, "--dir", ShellQuote(dir), "--"}
	for i, a := range argv {
		if i == promptIdx {
			parts = append(parts, `"$(cat `+ShellQuote(promptFile)+`)"`)
			continue
		}
		parts = append(parts, ShellQuote(a))
	}
	return strings.Join(parts, " "), nil
}

// ChooseTerminal은 env(STEWARD_TERMINAL) 값과 앱 설치 여부로 터미널 앱을 고른다.
// 기본은 Rex Beta이고, 없으면 Ghostty를 쓴다.
func ChooseTerminal(env string, exists func(string) bool) (string, error) {
	switch env {
	case "", TerminalRex:
		if exists(RexApp) {
			return TerminalRex, nil
		}
	case TerminalGhostty:
	default:
		return "", fmt.Errorf("%w: STEWARD_TERMINAL=%q (가능한 값: %s, %s)", ErrStartUnsupported, env, TerminalRex, TerminalGhostty)
	}
	if exists(GhosttyApp) {
		return TerminalGhostty, nil
	}
	return "", fmt.Errorf("터미널 앱이 없습니다: %s 또는 %s", RexApp, GhosttyApp)
}

// TerminalLauncher는 터미널 앱 새 탭(세션)에서 dir을 작업 폴더로 cmd를 실행하는 명령이다.
func TerminalLauncher(term, name, dir, cmd string) []string {
	if term == TerminalRex {
		script := "tell application \"Rex Beta\"\n" +
			"  activate\n" +
			"  set s to new session named " + appleQuote(name) + " at " + appleQuote(dir) + " running " + appleQuote(cmd) + "\n" +
			"end tell"
		return []string{"osascript", "-e", script}
	}
	return []string{"open", "-na", GhosttyApp, "--args", "--title=" + name, "--working-directory=" + dir, "-e", "/bin/zsh", "-lic", cmd}
}

// appleQuote는 AppleScript 문자열 리터럴이다(역슬래시·큰따옴표 이스케이프).
func appleQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// ShellQuote는 POSIX 셸에서 s 하나로 읽히는 문자열이다.
func ShellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ShellJoin은 argv를 셸에서 그대로 붙여 넣을 수 있는 한 줄로 만든다(dry-run 출력용).
func ShellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = ShellQuote(a)
	}
	return strings.Join(parts, " ")
}
