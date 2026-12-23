package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/nowgnas/steward/internal/config"
)

// worker start 실행 방식.
const (
	ModeHeadless = "headless" // worker run과 같은 경로로 실행하고 출력은 로그 파일에 남김
	ModeTerminal = "terminal" // 터미널 앱 새 탭에서 대화형으로 띄움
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
// 상대 경로는 notesDir 기준으로 풀고 앞의 notes/ 하나는 뗀다. ~/는 홈 폴더로 푼다.
// 앞뒤 공백은 지운다. 지시문이 '-'로 시작하면 CLI가 옵션으로 읽으므로 거부한다.
func ReadPrompt(notesDir, path string) (prompt, resolved string, err error) {
	if notesDir == "" {
		return "", "", fmt.Errorf("%w: 상태 폴더를 알 수 없습니다", ErrPromptOutsideNotes)
	}
	candidate := path
	relative := !filepath.IsAbs(path) && !strings.HasPrefix(path, "~/")
	if strings.HasPrefix(candidate, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", fmt.Errorf("지시문 파일의 홈 폴더를 찾을 수 없습니다(%s): %w", path, err)
		}
		candidate = filepath.Join(home, candidate[2:])
	} else if !filepath.IsAbs(candidate) {
		candidate = filepath.Clean(candidate)
		if candidate == config.NotesDirName {
			candidate = "."
		} else {
			candidate = strings.TrimPrefix(candidate, config.NotesDirName+string(filepath.Separator))
		}
		candidate = filepath.Join(notesDir, candidate)
	}
	abs, err := filepath.Abs(candidate)
	if err != nil {
		return "", "", err
	}
	defer func() {
		if relative && (errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrPromptOutsideNotes)) {
			err = fmt.Errorf("%w (찾은 경로: %s; 상대 경로는 notes 폴더 기준)", err, abs)
		}
	}()
	notesAbs, err := filepath.Abs(notesDir)
	if err != nil {
		return "", "", err
	}
	outsideError := func() error {
		if relative {
			return fmt.Errorf("%w (notes: %s)", ErrPromptOutsideNotes, notesDir)
		}
		return fmt.Errorf("%w: %s (notes: %s)", ErrPromptOutsideNotes, path, notesDir)
	}
	if relative && (abs == notesAbs || !under(notesAbs, abs)) {
		return "", "", outsideError()
	}
	notesReal, err := filepath.EvalSymlinks(notesAbs)
	if err != nil {
		return "", "", fmt.Errorf("%w: notes 폴더가 없습니다(%s)", ErrPromptOutsideNotes, notesDir)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", fmt.Errorf("지시문 파일을 찾을 수 없습니다(%s): %w", path, err)
	}
	if real == notesReal || !under(notesReal, real) {
		return "", "", outsideError()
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
//   - claude headless: claude -p <지시문> --model <모델> --permission-mode acceptEdits --allowedTools <목록>
//     (지시문은 --allowedTools·--add-dir 같은 가변 인자 옵션에 먹히지 않게 -p 바로 뒤에 둔다)
//   - codex terminal: codex -m <모델> <지시문>
//   - claude terminal: claude --model <모델> <지시문>
//
// tools는 claude headless에만 쉼표로 이어 `--allowedTools` 값 하나로 붙인다(비어 있으면 붙이지 않음).
// 호출하는 쪽은 WorkerAllowedTools로 기본값·설정 workerAllowedTools 중 하나를 골라 넘긴다.
func StartArgv(cli, mode, model, prompt string, tools []string) ([]string, int, error) {
	if !ValidModel(model) {
		return nil, 0, fmt.Errorf("%w: 모델 이름 %q", ErrStartUnsupported, model)
	}
	switch {
	case cli == config.CLICodex && mode == ModeHeadless:
		return []string{cli, "exec", "-m", model, "--sandbox", "workspace-write", prompt}, 6, nil
	case cli == config.CLIClaude && mode == ModeHeadless:
		argv := []string{cli, "-p", prompt, "--model", model, "--permission-mode", "acceptEdits"}
		if len(tools) > 0 {
			argv = append(argv, "--allowedTools", strings.Join(tools, ","))
		}
		return argv, 2, nil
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

// DefaultClaudeAllowedTools는 claude 헤드리스 워커(`worker start`)에 기본으로 허용하는 Bash 명령이다.
// `--permission-mode acceptEdits`는 파일 편집만 자동 허용하므로, -p 모드에서 검증(make·go)과
// 로컬 커밋(git add·commit)이 승인 대기로 거부되지 않게 한다. git push는 넣지 않는다.
// 관리 세션 hook용 설정 allowedTools와는 관계없다.
//
// 기본값은 Go 저장소를 예로 든 것이다. 전역·저장소별 설정으로 바꾸거나 더할 수 있다.
// 검증 명령은 고정 인자로 둬(`go test ./...`, `gofmt -l .`) 옵션을 덧붙여 다른 실행 파일(`go test -exec`,
// `go vet -vettool`)이나 바깥 경로를 쓰는 여지를 줄인다. 임의 옵션을 받는 `make fmt`·`gofmt:*`·`go test:*`는 넣지 않는다.
// git 조회·add도 고정 인자다. `git diff:*`·`git log:*`·`git show:*`는 `--output=<경로>`로 worktree 밖에 쓸 수 있다.
// 끝 와일드카드는 커밋 메시지를 받아야 하는 `Bash(git commit -m:*)` 하나뿐이다.
//
// 이 목록은 승인 질문을 줄이는 장치일 뿐 격리 경계가 아니다. 알려진 한계:
//   - `make test`·`go test ./...`는 워커가 쓴 코드(테스트·Makefile)를 실행하므로 그 코드는 무엇이든 할 수 있다.
//   - `Bash(git commit -m:*)`는 뒤에 `--no-verify` 같은 옵션을 붙이는 것을 막지 못한다.
//   - `Bash(git commit -m:*)`는 전역 옵션이 앞에 붙은 `git -c k=v commit -m ...`와는 매칭되지 않아 그 형태는 승인 대기가 된다.
var DefaultClaudeAllowedTools = []string{
	"Bash(git status)",
	"Bash(git diff)",
	"Bash(git diff --stat)",
	"Bash(git diff --cached)",
	"Bash(git log --oneline -20)",
	"Bash(git show --stat HEAD)",
	"Bash(git add -A)",
	"Bash(git commit -m:*)",
	"Bash(make test)",
	"Bash(make vet)",
	"Bash(go test ./...)",
	"Bash(go vet ./...)",
	"Bash(go build ./...)",
	"Bash(gofmt -l .)",
}

// 허용 도구 목록의 출처(dry-run 출력용).
const (
	ToolsSourceDefault = "기본값"
	ToolsSourceConfig  = "설정(replace)"
)

// WorkerAllowedTools는 cli·mode 워커에 `--allowedTools`로 덧붙일 목록과 출처를 돌려준다.
// claude headless만 덧붙이고(설정 workerAllowedTools.claude가 있으면 기본값 대신 그 목록),
// 그 밖에는 nil과 빈 출처를 돌려준다. configured는 Load로 검증을 마친 설정 값이다.
func WorkerAllowedTools(cli, mode string, configured map[string][]string) ([]string, string) {
	return ResolveWorkerAllowedTools(cli, mode, config.Config{WorkerAllowedTools: configured}, "")
}

// ResolveWorkerAllowedTools는 저장소 규칙 > 전역 규칙 > 기본값 순으로 고른다.
// extend는 기본 목록에 선택한 규칙만 더하며, 첫 등장 순서로 중복을 제거한다.
func ResolveWorkerAllowedTools(cli, mode string, cfg config.Config, repo string) ([]string, string) {
	if cli != config.CLIClaude || mode != ModeHeadless {
		return nil, ""
	}
	configured, policyMode, pattern := cfg.WorkerToolsPolicy(repo)
	tools, ok := configured[cli]
	if !ok {
		return append([]string{}, DefaultClaudeAllowedTools...), ToolsSourceDefault
	}
	source := ToolsSourceConfig
	if policyMode == "extend" {
		source = "설정(extend)"
	}
	if pattern != "" {
		if policyMode == "" {
			policyMode = "replace"
		}
		source = "저장소별(" + pattern + ", " + policyMode + ")"
	}
	if policyMode != "extend" {
		return append([]string{}, tools...), source
	}
	out := append([]string{}, DefaultClaudeAllowedTools...)
	seen := make(map[string]bool)
	for _, t := range out {
		seen[t] = true
	}
	for _, t := range tools {
		if !seen[t] {
			out = append(out, t)
			seen[t] = true
		}
	}
	return out, source
}

// dirCommandTimeout은 workerWritableDirs의 command를 기다리는 최대 시간이다.
const dirCommandTimeout = 10 * time.Second

// DirCommandFunc는 dir(worktree)에서 argv(workerWritableDirs의 command)를 실행하고 stdout을 돌려준다.
// 테스트에서 실제 명령 없이 바꿔 끼운다.
type DirCommandFunc func(dir string, argv []string) (string, error)

// SupportsWritableDirs는 cli가 추가 쓰기 허용 경로(`--add-dir`)를 받을 수 있는지다.
//
// cursor는 넣지 않는다. cursor-agent의 --add-dir(worker run이 막는 옵션)가 샌드박스(--sandbox enabled)의
// 쓰기 허용 경로까지 넓히는지 확인하지 못했고, --force 없이 worktree 밖 쓰기는 실행 전에 거부되므로
// 효과 없는 옵션을 넣지 않는다. 확인되면 AddWritableDirs에 위치를 정해 추가한다.
func SupportsWritableDirs(cli string) bool {
	return cli == config.CLICodex || cli == config.CLIClaude
}

// RunDirCommand는 exe(절대 경로)로 dir에서 args를 인자로 실행해 stdout을 돌려준다.
// stderr는 버리고 stdin은 비운다.
func RunDirCommand(exe string, args []string, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dirCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s 실패: %w", filepath.Base(exe), err)
	}
	return out.String(), nil
}

// LastLine은 명령 출력의 마지막 비어 있지 않은 줄이다(앞뒤 공백 제거).
func LastLine(out string) string {
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			line = l
		}
	}
	return line
}

// CheckWritableDir는 p가 worktree dir에 덧붙일 수 있는 쓰기 허용 폴더인지 보고 정리한 경로를 돌려준다.
// 절대 경로이며 이미 있는 폴더여야 한다(만들지 않는다). worktree 자신이나 그 상위 폴더(예: /, 홈)는
// 쓰기 허용을 너무 넓히므로 받지 않는다.
func CheckWritableDir(p, dir string) (string, error) {
	switch {
	case p == "":
		return "", errors.New("경로가 비었습니다")
	case !filepath.IsAbs(p) || strings.ContainsAny(p, "\x00\r\n"):
		return "", fmt.Errorf("절대 경로가 아닙니다: %q", p)
	}
	p = filepath.Clean(p)
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("폴더가 아직 없습니다: %s", p)
	}
	if under(p, dir) || under(realOr(p), realOr(dir)) {
		return "", fmt.Errorf("worktree를 포함합니다: %s", p)
	}
	return p, nil
}

// WritableDirs는 설정 workerWritableDirs를 차례대로 풀어 worktree dir에 덧붙일 쓰기 허용 폴더를 돌려준다.
// path는 그대로, command는 run으로 dir에서 실행해 stdout 마지막 줄을 쓴다. 각 경로는 CheckWritableDir와
// check(상태 폴더·설정 폴더·저장소와 겹치는지 등)를 통과해야 한다. 쓸 수 없는 항목은 건너뛰고 그 이유를
// warns로 돌려준다(워커 실행은 막지 않는다).
func WritableDirs(dir string, entries []config.WorkerWritableDir, run DirCommandFunc, check func(string) error) (dirs []string, warns []string) {
	for i, e := range entries {
		label := fmt.Sprintf("workerWritableDirs[%d]", i)
		p := e.Path
		if len(e.Command) > 0 {
			label += " (" + strings.Join(e.Command, " ") + ")"
			if run == nil {
				warns = append(warns, label+": 명령을 실행할 수 없습니다")
				continue
			}
			out, err := run(dir, e.Command)
			if err != nil {
				warns = append(warns, fmt.Sprintf("%s: %v", label, err))
				continue
			}
			if p = LastLine(out); p == "" {
				warns = append(warns, label+": 출력이 비었습니다")
				continue
			}
		}
		clean, err := CheckWritableDir(p, dir)
		if err == nil && check != nil {
			err = check(clean)
		}
		if err != nil {
			warns = append(warns, fmt.Sprintf("%s: %v", label, err))
			continue
		}
		dirs = append(dirs, clean)
	}
	return dirs, warns
}

// gitDirsTimeout은 `git rev-parse`를 기다리는 최대 시간이다.
const gitDirsTimeout = 10 * time.Second

// GitDirsFunc는 dir(worktree)에서 git으로 worktree 전용 gitdir과 공통 디렉터리(둘 다 절대 경로)를 얻는다.
// 테스트에서 git 실패를 흉내 낼 때 바꿔 끼운다.
type GitDirsFunc func(dir string) (gitDir, commonDir string, err error)

// SupportsGitDirs는 cli에 worktree의 git 쓰기 경로를 덧붙이는지다.
//
// codex만 넣는다. codex(--sandbox workspace-write)는 worktree 밖의 git 메타데이터에 쓰지 못해
// git add·commit이 실패한다. claude는 Bash 명령에 파일 샌드박스가 없어 필요 없고, cursor는
// SupportsWritableDirs와 같은 이유(--add-dir 효과를 확인하지 못함)로 넣지 않는다.
func SupportsGitDirs(cli string) bool { return cli == config.CLICodex }

// RunGitDirs는 gitExe(절대 경로)로 dir에서 `git rev-parse --absolute-git-dir --path-format=absolute
// --git-common-dir`를 실행해 gitdir과 공통 디렉터리를 돌려준다. GIT_DIR 같은 저장소 위치 환경 변수는
// 지워 dir 기준으로 찾게 한다.
func RunGitDirs(gitExe, dir string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitDirsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, gitExe, "rev-parse", "--absolute-git-dir", "--path-format=absolute", "--git-common-dir")
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "GIT_DIR" && k != "GIT_COMMON_DIR" && k != "GIT_WORK_TREE" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("git rev-parse 실패: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		return "", "", fmt.Errorf("git rev-parse 출력이 두 줄이 아닙니다: %q", out.String())
	}
	return strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1]), nil
}

// gitCommonSubdirs는 공통 디렉터리 아래에서 커밋에 필요한 폴더(객체·ref·reflog)다.
//
// 공통 디렉터리 자체와 hooks·config·info는 넣지 않는다. 워커가 메인 저장소의 훅이나 설정
// (core.hooksPath·core.fsmonitor 등)을 바꾸면 다음에 사람이나 관리 세션이 샌드박스 밖에서 git을 실행할 때
// 그 명령이 실행되어, 샌드박스 밖 실행으로 이어진다.
var gitCommonSubdirs = []string{"objects", "refs", "logs"}

// GitWritableDirs는 dir(worktree)에서 codex가 git 커밋하려면 써야 하는 worktree 밖 경로를 돌려준다:
// worktree 전용 gitdir(index·HEAD 등)과 공통 디렉터리의 objects·refs·logs(있는 것만).
// gitdir이 worktree 안이면(메인 체크아웃 등) 이미 쓸 수 있으므로 nil을 돌려준다.
// 쓸 수 없으면 nil과 이유를 돌려준다(워커 실행은 막지 않음).
//
// worktree의 .git 파일과 gitdir 안의 commondir은 워커가 고칠 수 있다(gitdir은 지난 실행에서 쓰기 허용됨).
// 그래서 git이 알려 준 경로를 그대로 믿지 않고, 공통 디렉터리가 기록된 메인 저장소의 .git(repoRoot/.git)이고
// gitdir이 그 아래 worktrees/<이름>이며, gitdir의 commondir·gitdir 파일도 같은 저장소·이 worktree를
// 가리키는지 확인한다. 다르면 ~/.ssh나 다른 저장소의 refs처럼 엉뚱한 곳이 쓰기 허용될 수 있어 넣지 않는다.
func GitWritableDirs(dir, repoRoot string, run GitDirsFunc) ([]string, error) {
	gitDir, commonDir, err := run(dir)
	if err != nil {
		return nil, err
	}
	for _, p := range []string{gitDir, commonDir} {
		if !filepath.IsAbs(p) || strings.ContainsAny(p, "\x00\r\n") {
			return nil, fmt.Errorf("git 경로가 절대 경로가 아닙니다: %q", p)
		}
	}
	gitDir, commonDir = filepath.Clean(gitDir), filepath.Clean(commonDir)
	inWorktree := func(p string) bool { return under(dir, p) || under(realOr(dir), realOr(p)) }
	if inWorktree(gitDir) {
		return nil, nil
	}
	// worktree를 포함하는 경로(예: /, 홈)는 쓰기 허용을 너무 넓힌다.
	if under(gitDir, dir) || under(realOr(gitDir), realOr(dir)) {
		return nil, fmt.Errorf("gitdir이 worktree를 포함합니다: %s", gitDir)
	}
	if fi, err := os.Stat(gitDir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("gitdir이 없습니다: %s", gitDir)
	}
	if err := checkWorktreeGitDirs(dir, repoRoot, gitDir, commonDir); err != nil {
		return nil, err
	}
	dirs := []string{gitDir}
	for _, sub := range gitCommonSubdirs {
		p := filepath.Join(commonDir, sub)
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() || inWorktree(p) || p == gitDir {
			continue
		}
		dirs = append(dirs, p)
	}
	return dirs, nil
}

// checkWorktreeGitDirs는 git이 알려 준 gitdir·공통 디렉터리가 기록된 메인 저장소의 linked worktree 구조인지 본다.
// 비교는 심볼릭 링크를 푼 경로로 한다.
func checkWorktreeGitDirs(dir, repoRoot, gitDir, commonDir string) error {
	if repoRoot == "" || !filepath.IsAbs(repoRoot) {
		return fmt.Errorf("기록된 메인 저장소 경로가 없습니다: %q", repoRoot)
	}
	wantCommon := realOr(filepath.Join(repoRoot, ".git"))
	if realOr(commonDir) != wantCommon {
		return fmt.Errorf("공통 git 디렉터리(%s)가 기록된 메인 저장소의 .git(%s)이 아닙니다", commonDir, wantCommon)
	}
	realGitDir := realOr(gitDir)
	if filepath.Dir(realGitDir) != filepath.Join(wantCommon, "worktrees") {
		return fmt.Errorf("gitdir(%s)이 메인 저장소의 worktrees 아래가 아닙니다", gitDir)
	}
	// gitdir/commondir은 git이 공통 디렉터리를 찾는 파일이다. rev-parse 결과와 같아야 한다.
	common, err := readMetaFile(filepath.Join(realGitDir, "commondir"))
	if err != nil {
		return fmt.Errorf("gitdir의 commondir을 읽을 수 없습니다: %w", err)
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(realGitDir, common)
	}
	if realOr(common) != wantCommon {
		return fmt.Errorf("gitdir의 commondir(%s)이 메인 저장소의 .git이 아닙니다", common)
	}
	// gitdir/gitdir은 이 worktree의 .git 파일을 가리킨다. 다른 worktree의 gitdir을 빌려 쓰지 못하게 한다.
	back, err := readMetaFile(filepath.Join(realGitDir, "gitdir"))
	if err != nil {
		return fmt.Errorf("gitdir의 gitdir 파일을 읽을 수 없습니다: %w", err)
	}
	if !filepath.IsAbs(back) {
		back = filepath.Join(realGitDir, back)
	}
	if filepath.Base(back) != ".git" || !under(realOr(filepath.Dir(back)), realOr(dir)) {
		return fmt.Errorf("gitdir(%s)이 이 worktree(%s)의 것이 아닙니다", gitDir, dir)
	}
	return nil
}

// readMetaFile은 git 메타데이터 파일(한 줄 경로)을 일반 파일일 때만 4KiB까지 읽어 앞뒤 공백을 뗀 값을 돌려준다.
// O_NONBLOCK으로 열고 연 파일을 다시 확인해, 워커가 FIFO로 바꿔 두어도 멈추지 않는다.
func readMetaFile(p string) (string, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 4<<10 {
		return "", fmt.Errorf("%s는 작은 일반 파일이 아닙니다", filepath.Base(p))
	}
	data, err := io.ReadAll(io.LimitReader(f, 4<<10))
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(data))
	if v == "" || strings.ContainsAny(v, "\x00\n\r") {
		return "", fmt.Errorf("%s 내용이 한 줄 경로가 아닙니다", filepath.Base(p))
	}
	return v, nil
}

// AddWritableDirs는 argv에 dirs를 `--add-dir <경로>`로 차례대로 넣은 새 명령과 바뀐 지시문 위치를 돌려준다.
// 빈 값은 건너뛰고 같은 경로는 한 번만 넣는다. dirs가 비었거나 cli가 지원하지 않으면 그대로 돌려준다.
// promptIdx가 음수면(모름) 그대로 둔다.
//
// worker run(CheckCommand)은 사용자가 넘긴 --add-dir를 막는다. 이 함수는 steward가 확인을 마친 명령에
// 스스로 찾은 경로(설정 workerWritableDirs·git 쓰기 경로)만 덧붙이는 예외이며, CheckCommand 뒤에만 부른다.
//
//   - codex: 지시문(위치 인자)보다 앞, `exec` 뒤(대화형이면 실행 파일 바로 뒤)에 둔다.
//   - claude: --add-dir는 값을 여러 개 받으므로 지시문 앞에 두면 지시문을 폴더로 먹는다. 맨 끝에 둔다
//     (headless는 지시문이 -p 바로 뒤, terminal은 지시문 뒤라 먹히지 않는다).
func AddWritableDirs(cli string, argv []string, promptIdx int, dirs []string) ([]string, int) {
	if len(argv) == 0 || !SupportsWritableDirs(cli) {
		return argv, promptIdx
	}
	var flag []string
	seen := map[string]bool{}
	for _, d := range dirs {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		flag = append(flag, "--add-dir", d)
	}
	if len(flag) == 0 {
		return argv, promptIdx
	}
	if cli == config.CLIClaude {
		return append(append([]string{}, argv...), flag...), promptIdx
	}
	at := 1
	if len(argv) > 1 && argv[1] == "exec" {
		at = 2
	}
	out := make([]string, 0, len(argv)+2)
	out = append(append(append(out, argv[:at]...), flag...), argv[at:]...)
	if promptIdx >= at {
		promptIdx += len(flag)
	}
	return out, promptIdx
}

// TabCommand는 터미널 새 탭에서 실행할 셸 명령이다. 워커는 stewardExe의 `worker run`으로 감싸
// worktree 확인·PID·이벤트 기록을 거친다. 지시문은 인용하지 않고 promptFile에서 "$(cat ...)"로 읽어
// 셸·AppleScript 인용 문제가 생기지 않게 한다. argv[promptIdx]는 이 자리로 바뀐다.
// writableDirs면 `--writable-dirs`를 붙여 worker run이 실행할 때 설정 workerWritableDirs를 다시 풀어 허용하게 한다.
// gitDirs면 `--git-dirs`를 붙여 worker run이 실행할 때 worktree의 git 쓰기 경로를 다시 찾아 허용하게 한다.
func TabCommand(stewardExe, cli, dir string, argv []string, promptIdx int, promptFile string,
	writableDirs, gitDirs bool) (string, error) {
	for _, v := range []string{stewardExe, dir, promptFile} {
		if strings.ContainsAny(v, "\x00\n\r") {
			return "", fmt.Errorf("%w: 경로에 줄바꿈이 있습니다: %q", ErrStartUnsupported, v)
		}
	}
	parts := []string{ShellQuote(stewardExe), "worker", "run", "--cli", cli, "--dir", ShellQuote(dir)}
	if writableDirs {
		parts = append(parts, "--writable-dirs")
	}
	if gitDirs {
		parts = append(parts, "--git-dirs")
	}
	parts = append(parts, "--")
	for i, a := range argv {
		if i == promptIdx {
			parts = append(parts, `"$(cat `+ShellQuote(promptFile)+`)"`)
			continue
		}
		parts = append(parts, ShellQuote(a))
	}
	return strings.Join(parts, " "), nil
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

// Overlaps는 a와 b가 같거나 한쪽이 다른 쪽 아래인지 본다(심볼릭 링크를 푼 경로로도 비교). 둘 중 하나라도
// 비어 있으면 false다.
func Overlaps(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, rb := realOr(a), realOr(b)
	return under(a, b) || under(b, a) || under(ra, rb) || under(rb, ra)
}
