// Package worker는 워커 CLI 실행을 감싸 한도 오류를 감지한다.
// 출력은 그대로 사용자에게 넘기고, 판단에 필요한 끝부분만 메모리에 잠시 둔다(파일에 남기지 않음).
package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/config"
)

// DefaultLimitPatterns는 설정 limitPatterns가 없을 때 쓰는 한도 오류 정규식이다.
// 각 CLI의 실제 메시지를 확인하지 못해 넓게 잡았다. 오탐을 줄이려고 종료 코드가 0이 아닐 때
// stderr 끝부분과 stdout 마지막 줄만 검사한다.
var DefaultLimitPatterns = []string{
	`(?i)usage limit`,
	`(?i)rate[ _-]?limit`,
	`(?i)limit (reached|exceeded)`,
	`(?i)too many requests`,
	`\b429\b`,
	`(?i)quota (exceeded|exhausted)`,
}

// unsupportedModelPattern은 지정한 모델을 그 계정에서 쓸 수 없다는 오류다(한도가 아님).
// 예: "The 'gpt-6-sol' model is not supported when using Codex with a ChatGPT account."
// 한도 정규식보다 먼저 검사해 쿨다운으로 잘못 기록하지 않는다. 설정으로 바꾸지 않는다.
var unsupportedModelPattern = regexp.MustCompile(`(?i)model is not supported`)

// 검사 범위.
const (
	stderrTailBytes = 16 << 10
	stdoutTailBytes = 16 << 10
	stdoutTailLines = 20
	maxMatchLen     = 200
)

// outputDrainTimeout은 워커가 끝난 뒤 남은 출력을 기다리는 최대 시간이다(변수: 테스트에서 줄임).
var outputDrainTimeout = 2 * time.Second

// ErrCommandNotAllowed는 명령이 --cli로 지정한 CLI의 실행 파일이 아닌 경우다.
var ErrCommandNotAllowed = errors.New("worker run은 지정한 CLI의 실행 파일만 실행합니다")

// CheckCommand는 argv[0]이 경로 없는 실행 파일 이름이고, 그 이름이 cli이거나 설정 cliCommands에
// 등록된 이름인지 본다. steward 명령은 hook이 모두 허용하므로, 이 검사와 ResolveCommand가 없으면
// worker run으로 아무 명령이나 실행할 수 있다.
func CheckCommand(cli string, argv []string, commands map[string]string) error {
	if !config.IsKnownCLI(cli) {
		return fmt.Errorf("알 수 없는 CLI: %q (가능한 값: %s)", cli, strings.Join(config.KnownCLIs(), ", "))
	}
	if len(argv) == 0 || argv[0] == "" {
		return errors.New("실행할 명령이 없습니다(-- 뒤에 워커 CLI 명령을 적으세요)")
	}
	if strings.ContainsRune(argv[0], '/') {
		return fmt.Errorf("%w: 경로 없이 실행 파일 이름만 적으세요(PATH에서 찾습니다): %s", ErrCommandNotAllowed, argv[0])
	}
	allowed := []string{cli}
	if c := config.Command(cli, commands); c != cli {
		allowed = append(allowed, c)
	}
	ok := false
	for _, a := range allowed {
		if argv[0] == a {
			ok = true
		}
	}
	if !ok {
		return fmt.Errorf("%w: --cli %s에는 %s만 쓸 수 있습니다(받은 명령: %s)", ErrCommandNotAllowed, cli, strings.Join(allowed, ", "), argv[0])
	}
	for _, arg := range argv[1:] {
		if f := dirFlag(cli, arg); f != "" {
			return fmt.Errorf("%w: %s 옵션은 쓸 수 없습니다. 워커는 확인한 worktree에서만 일합니다(--dir로 지정)", ErrCommandNotAllowed, f)
		}
	}
	if f := privilegeFlag(cli, argv[1:]); f != "" {
		return fmt.Errorf("%w: %s 옵션은 쓸 수 없습니다. 워커 샌드박스·권한 경계는 steward가 정합니다", ErrCommandNotAllowed, f)
	}
	return checkSessionArgs(cli, argv[1:])
}

// dirFlags는 CLI별로 작업 폴더를 바꾸거나 다른 폴더 접근을 여는 옵션이다(각 CLI --help 기준).
// 이 옵션을 허용하면 확인한 worktree가 아닌 곳(예: 메인 체크아웃)에서 일하게 된다.
// 사용자가 넘기는 인자에는 예외가 없다. 예외는 steward가 이 검사를 마친 뒤 스스로 찾아 덧붙이는
// forge 상태 폴더 하나(`--add-dir <forge state path>`, AddForgeStateDir)와 codex의 worktree git 쓰기 경로
// (GitWritableDirs, AddWritableDirs)뿐이다.
var dirFlags = map[string][]string{
	config.CLICodex:  {"-C", "--cd", "--add-dir"},
	config.CLIClaude: {"--add-dir"},
	config.CLICursor: {"--workspace", "--add-dir", "-w", "--worktree"},
}

// dirFlag는 arg가 cli의 폴더 옵션이면 그 옵션 이름을 돌려준다(`--cd=x`, `-Cx` 형태 포함).
func dirFlag(cli, arg string) string {
	for _, f := range dirFlags[cli] {
		switch {
		case arg == f, strings.HasPrefix(arg, f+"="):
			return f
		case len(f) == 2 && strings.HasPrefix(arg, f) && !strings.HasPrefix(arg, "--"):
			return f
		}
	}
	return ""
}

// privilegeFlag는 워커 샌드박스·권한 경계를 풀거나 설정 파일을 바꿔치기하는 옵션이면 그 이름을 돌려준다.
// hook이 steward 명령을 전부 허용하므로, 이 검사가 없으면 관리 세션이 worker run으로
// worktree 밖 쓰기가 가능한 워커를 띄울 수 있다. steward가 스스로 붙이는 옵션
// (worker start의 --permission-mode acceptEdits, --sandbox workspace-write/enabled)은
// CheckCommand를 거치지 않으므로 여기서는 사용자 인자만 본다.
func privilegeFlag(cli string, args []string) string {
	for i, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		next := ""
		if !hasValue && i+1 < len(args) {
			next = args[i+1]
		}
		switch {
		case strings.HasPrefix(name, "--dangerously-"):
			return name
		case cli == config.CLIClaude && (name == "--settings" || name == "--mcp-config"):
			return name
		case cli == config.CLIClaude && name == "--permission-mode" &&
			(value == "bypassPermissions" || next == "bypassPermissions"):
			return name
		case cli == config.CLICodex && (name == "--sandbox" || name == "-s") &&
			(value == "danger-full-access" || next == "danger-full-access"):
			return name
		case cli == config.CLICodex && (name == "-c" || name == "--config") &&
			(strings.Contains(value, "sandbox_mode") || strings.Contains(next, "sandbox_mode") ||
				strings.Contains(value, "danger-full-access") || strings.Contains(next, "danger-full-access")):
			return name
		case cli == config.CLICursor && (name == "--force" || name == "--yolo" || arg == "-f"):
			return name
		case cli == config.CLICursor && name == "--sandbox" &&
			(value == "disabled" || next == "disabled"):
			return name
		}
	}
	return ""
}

// ResolveCommand는 실행 파일 이름을 PATH에서 찾아 절대 경로를 돌려준다. 찾은 파일이나 그
// 심볼릭 링크 대상이 untrusted(관리 세션·워커가 쓸 수 있는 폴더) 아래면 거부한다. 그곳에 같은
// 이름의 스크립트를 두고 PATH를 바꿔 다른 프로그램을 실행하는 우회를 막는다.
func ResolveCommand(name string, untrusted []string, lookPath func(string) (string, error)) (string, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	found, err := lookPath(name)
	if err != nil {
		return "", fmt.Errorf("PATH에서 %s를 찾을 수 없습니다: %w", name, err)
	}
	if !filepath.IsAbs(found) {
		return "", fmt.Errorf("%w: PATH의 상대 경로에서 찾은 실행 파일은 쓰지 않습니다: %s", ErrCommandNotAllowed, found)
	}
	candidates := []string{realOr(filepath.Dir(found))}
	if real, err := filepath.EvalSymlinks(found); err == nil {
		candidates = append(candidates, real)
	}
	for _, root := range untrusted {
		if root == "" {
			continue
		}
		r := realOr(root)
		for _, c := range candidates {
			if under(r, c) {
				return "", fmt.Errorf("%w: %s(%s)가 관리 세션이나 워커가 쓸 수 있는 폴더(%s) 안에 있습니다", ErrCommandNotAllowed, name, c, root)
			}
		}
	}
	return found, nil
}

func realOr(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// under는 p가 root와 같거나 그 아래인지 경로 단위로 본다.
func under(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Patterns는 CLI의 한도 정규식이다. 설정에 있으면 그것을, 없으면 기본값을 쓴다.
// 설정 값은 config.Load에서 이미 컴파일을 확인했다.
func Patterns(cli string, configured map[string][]string) ([]*regexp.Regexp, error) {
	src := DefaultLimitPatterns
	if p, ok := configured[cli]; ok {
		src = p
	}
	out := make([]*regexp.Regexp, 0, len(src))
	for _, s := range src {
		re, err := regexp.Compile(s)
		if err != nil {
			return nil, fmt.Errorf("한도 정규식이 잘못되었습니다(%q): %w", s, err)
		}
		out = append(out, re)
	}
	return out, nil
}

// Options는 Run의 입력이다.
type Options struct {
	Argv   []string
	Dir    string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Interactive면 입출력을 그대로 연결하고 감지하지 않는다(TTY에 붙은 대화형 세션).
	Interactive bool
	// StdinIsTerminal이면 워커를 steward와 같은 프로세스 그룹에 둔다(다른 그룹은 터미널 입력을 읽다 멈춤).
	StdinIsTerminal bool
	Patterns        []*regexp.Regexp
	// Started는 워커 프로세스가 시작된 직후 그 PID로 불린다(워커 기록에 PID를 남길 때 씀). 비어도 된다.
	Started func(pid int)
}

// Result는 Run의 결과다.
type Result struct {
	ExitCode int
	// Checked는 출력 검사를 했는지다(헤드리스이고 종료 코드가 0이 아닐 때만).
	Checked bool
	Limited bool
	// ModelUnsupported는 모델 미지원 오류(model is not supported)를 감지했는지다. Limited와 함께 참이 되지 않는다.
	ModelUnsupported bool
	// Match는 한도·모델 미지원으로 본 출력 줄(앞뒤 공백 제거, 최대 200자)이다. 화면에만 보여 주고 저장하지 않는다.
	Match string
}

// Run은 명령을 실행하고 종료 코드와 한도 감지 결과를 돌려준다. 오류는 명령을 시작하지 못한 경우뿐이다.
func Run(ctx context.Context, opts Options) (Result, error) {
	cmd := exec.CommandContext(ctx, opts.Argv[0], opts.Argv[1:]...)
	cmd.Dir = opts.Dir
	cmd.Stdin = opts.Stdin
	cmd.Env = workerEnv(os.Environ())
	// 터미널 입력이 필요 없는 헤드리스 실행은 워커를 별도 프로세스 그룹으로 띄워, 받은 신호를
	// 워커와 그 하위 프로세스에 한 번만 전달한다.
	// 워커가 출력을 물려받은 백그라운드 자식(서버 등)을 남기고 끝나면 파이프가 닫히지 않아 Wait가
	// 끝나지 않는다. 워커가 끝난 뒤 출력은 이 시간까지만 기다린다.
	cmd.WaitDelay = outputDrainTimeout
	ownGroup := !opts.Interactive && !opts.StdinIsTerminal
	if ownGroup {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}

	var outTail, errTail *tailBuffer
	if opts.Interactive {
		cmd.Stdout, cmd.Stderr = opts.Stdout, opts.Stderr
	} else {
		outTail, errTail = newTailBuffer(stdoutTailBytes), newTailBuffer(stderrTailBytes)
		cmd.Stdout = io.MultiWriter(opts.Stdout, outTail)
		cmd.Stderr = io.MultiWriter(opts.Stderr, errTail)
	}

	// steward는 신호로 먼저 죽지 않고 워커의 종료를 기다려 결과를 기록한다. 받은 신호는 워커에 넘긴다.
	// 워커가 steward와 같은 프로세스 그룹(대화형이거나 stdin이 터미널)이면 터미널의 Ctrl-C를 워커도
	// 직접 받으므로 SIGINT는 넘기지 않는다(두 번 받으면 정리 없이 강제 종료하는 CLI가 있음).
	// 그래서 이 경우 steward에만 보낸 SIGINT는 워커에 가지 않는다.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)

	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("워커 명령을 시작할 수 없습니다(%s): %w", opts.Argv[0], err)
	}
	if opts.Started != nil {
		opts.Started(cmd.Process.Pid)
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-sigs:
				switch {
				case s == os.Interrupt && !ownGroup:
				case ownGroup:
					_ = syscall.Kill(-cmd.Process.Pid, s.(syscall.Signal))
				default:
					_ = cmd.Process.Signal(s)
				}
			case <-done:
				return
			}
		}
	}()
	waitErr := cmd.Wait()
	close(done)

	res := Result{ExitCode: exitCode(waitErr)}
	if opts.Interactive || res.ExitCode == 0 {
		return res, nil
	}
	res.Checked = true
	text := errTail.String() + "\n" + lastLines(outTail.String(), stdoutTailLines)
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		if unsupportedModelPattern.MatchString(line) {
			res.ModelUnsupported = true
			res.Match = truncate(strings.TrimSpace(line), maxMatchLen)
			return res, nil
		}
	}
	for _, line := range lines {
		for _, re := range opts.Patterns {
			if re.MatchString(line) {
				res.Limited = true
				res.Match = truncate(strings.TrimSpace(line), maxMatchLen)
				return res, nil
			}
		}
	}
	return res, nil
}

// gitRepoEnv는 git이 저장소·작업 트리를 고르는 데 쓰는 환경 변수다. 워커에 물려주면 확인한
// worktree가 아닌 다른 저장소(예: 메인 체크아웃)를 건드릴 수 있다.
var gitRepoEnv = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_INDEX_FILE": true, "GIT_COMMON_DIR": true,
	"GIT_OBJECT_DIRECTORY": true, "GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_NAMESPACE": true,
}

// sessionEnv는 관리 세션(Claude Code)이 자기 하위 프로세스에 붙이는 세션 식별 변수다.
// 워커에 물려주면 claude 워커가 중첩 실행으로 보고 시작을 거부하거나, 관리 세션의 메시징
// 소켓·토큰이 워커로 새어 나간다. 사용자 설정 변수(CLAUDE_CODE_USE_BEDROCK 등)는 그대로 둔다.
var sessionEnv = map[string]bool{
	"CLAUDECODE": true, "CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CODE_SESSION_ID": true,
	"CLAUDE_CODE_CHILD_SESSION": true, "CLAUDE_CODE_SESSION_ATTENDED": true, "CLAUDE_CODE_EXECPATH": true,
	"CLAUDE_CODE_MESSAGING_SOCKET": true, "CLAUDE_CODE_MESSAGING_TOKEN": true,
	"CLAUDE_CODE_CHILD_NOTES_DIR": true, "CLAUDE_PID": true,
}

// workerEnv는 env에서 저장소를 고르는 git 변수와 관리 세션 식별 변수를 뺀다.
// 나머지(PATH, 인증, 사용자 설정)는 그대로 둔다.
func workerEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if gitRepoEnv[key] || sessionEnv[key] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// exitCode는 Wait 결과를 셸과 같은 종료 코드로 바꾼다(신호로 끝나면 128+신호 번호).
func exitCode(err error) int {
	// 워커는 성공했지만 남은 자식 프로세스가 출력을 붙잡고 있어 기다림을 멈춘 경우다.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		if c := ee.ExitCode(); c >= 0 {
			return c
		}
	}
	return 1
}

func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// tailBuffer는 마지막 max바이트만 남기는 io.Writer다.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newTailBuffer(max int) *tailBuffer { return &tailBuffer{max: max} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	// 잘린 앞부분의 깨진 UTF-8·반쪽 줄은 첫 줄바꿈까지 버린다.
	b := t.buf
	if len(b) == t.max {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return string(b)
}
