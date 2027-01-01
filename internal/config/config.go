// Package config는 steward 설정 파일을 읽고 상태·설정 경로를 해결한다.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/nowgnas/steward/internal/repoid"
)

// NotesDirName은 관리 세션이 메모를 쓸 수 있는 상태 폴더 하위 폴더 이름이다.
// 상태 폴더의 나머지 파일(worktrees.json 등)은 steward 명령으로만 쓴다.
const NotesDirName = "notes"

// NotesDir은 상태 폴더 stateDir의 메모 폴더 경로다.
func NotesDir(stateDir string) string {
	if stateDir == "" {
		return ""
	}
	return filepath.Join(stateDir, NotesDirName)
}

// ReviewNotePath는 review format --slug가 리뷰 결과를 저장하는 메모 경로다.
func ReviewNotePath(stateDir, slug string) string {
	return filepath.Join(NotesDir(stateDir), slug+"-review.md")
}

// WorkerLogPath는 worker start(headless)가 워커 출력을 남기는 로그 경로다.
func WorkerLogPath(stateDir, slug string) string {
	return filepath.Join(stateDir, "logs", slug+".log")
}

// CLI 식별자. #1 규약으로 claude·codex·agy 세 개로 고정한다.
// route 등 다른 패키지도 이 값을 쓴다(config가 route를 가져오면 순환이 생기므로 여기에 둔다).
const (
	CLIClaude = "claude"
	CLICodex  = "codex"
	CLIAgy    = "agy"
	CLICursor = "cursor"
)

// KnownCLIs는 CLI 식별자 목록(이름 순)이다.
func KnownCLIs() []string { return []string{CLIAgy, CLIClaude, CLICodex, CLICursor} }

// IsKnownCLI는 cli가 정해진 CLI 식별자인지 본다.
func IsKnownCLI(cli string) bool {
	return cli == CLIClaude || cli == CLICodex || cli == CLIAgy || cli == CLICursor
}

// builtinCommands는 CLI 식별자와 실행 파일 이름이 다른 CLI의 기본 실행 파일이다(설정 cliCommands가 덮어씀).
var builtinCommands = map[string]string{CLICursor: "cursor-agent"}

// Command는 cli의 실행 파일 이름이다. 설정 cliCommands > 기본 실행 파일 > CLI 식별자 순이다.
func Command(cli string, commands map[string]string) string {
	if c, ok := commands[cli]; ok && c != "" {
		return c
	}
	if c, ok := builtinCommands[cli]; ok {
		return c
	}
	return cli
}

// ErrInvalidModels는 설정 models 값이 잘못된 경우다.
var ErrInvalidModels = errors.New("설정 models 값이 잘못되었습니다")

// ValidateModels는 CLI별 모델 덮어쓰기 값을 확인한다. 키는 정해진 CLI, 값은 비어 있지 않아야 한다.
func ValidateModels(models map[string]string) error {
	for cli, model := range models {
		if !IsKnownCLI(cli) {
			return fmt.Errorf("%w: 모르는 CLI %q (가능한 값: %s)", ErrInvalidModels, cli, strings.Join(KnownCLIs(), ", "))
		}
		if strings.TrimSpace(model) == "" {
			return fmt.Errorf("%w: %s의 모델이 비어 있습니다", ErrInvalidModels, cli)
		}
	}
	return nil
}

// DefaultMaxWorkers는 동시에 돌릴 워커 수의 기본값이다.
const DefaultMaxWorkers = 3

// ModelGrade는 review 게이트의 모델 등급표 한 줄이다.
// Vendor는 계열(같은 계열끼리는 리뷰하지 않음), Tier는 클수록 높은 등급이다.
type ModelGrade struct {
	Name    string   `json:"name"`
	Vendor  string   `json:"vendor"`
	Tier    int      `json:"tier"`
	Aliases []string `json:"aliases,omitempty"`
}

// DefaultModelGrades는 기본 등급표다. 숫자는 초안이며 설정 modelGrades로 덮어쓴다.
// agy는 실제 모델명이 정해지지 않아(agy-run은 실행 래퍼 이름) 넣지 않는다.
func DefaultModelGrades() []ModelGrade {
	return []ModelGrade{
		{Name: "claude-opus-5-5", Vendor: "anthropic", Tier: 3, Aliases: []string{"opus", "opus-5.5", "claude-opus-5.5"}},
		{Name: "claude-sonnet-5-5", Vendor: "anthropic", Tier: 2, Aliases: []string{"sonnet", "sonnet-5.5", "claude-sonnet-5.5"}},
		{Name: "claude-haiku-5-5", Vendor: "anthropic", Tier: 1, Aliases: []string{"haiku", "haiku-5.5", "claude-haiku-5.5"}},
		{Name: "gpt-6.2-sol", Vendor: "openai", Tier: 3},
		{Name: "gpt-6.1-sol", Vendor: "openai", Tier: 3},
		// gpt-6-sol은 이전 route 기본값이다. 이미 남은 review 기록을 판단할 수 있게 둔다.
		{Name: "gpt-6-sol", Vendor: "openai", Tier: 3},
	}
}

// mergeModelGrades는 기본 등급표에 설정 값을 합친다. 같은 이름은 설정이 덮어쓰고 새 이름은 더한다.
// 이름·alias는 대소문자를 구분하지 않고 겹치면 안 된다.
func mergeModelGrades(custom []ModelGrade) ([]ModelGrade, error) {
	out := DefaultModelGrades()
	seen := map[string]bool{}
	for _, g := range custom {
		g.Name = strings.TrimSpace(g.Name)
		g.Vendor = strings.TrimSpace(g.Vendor)
		if g.Name == "" || g.Vendor == "" {
			return nil, fmt.Errorf("modelGrades의 name·vendor는 비어 있을 수 없습니다: %+v", g)
		}
		if g.Tier < 1 {
			return nil, fmt.Errorf("modelGrades.%s의 tier는 1 이상이어야 합니다: %d", g.Name, g.Tier)
		}
		key := strings.ToLower(g.Name)
		if seen[key] {
			return nil, fmt.Errorf("modelGrades에 %s가 두 번 있습니다", g.Name)
		}
		seen[key] = true
		replaced := false
		for i := range out {
			if strings.EqualFold(out[i].Name, g.Name) {
				out[i], replaced = g, true
			}
		}
		if !replaced {
			out = append(out, g)
		}
	}
	names := map[string]string{} // 소문자 이름·alias → 모델
	for _, g := range out {
		for _, n := range append([]string{g.Name}, g.Aliases...) {
			k := strings.ToLower(strings.TrimSpace(n))
			if k == "" {
				return nil, fmt.Errorf("modelGrades.%s에 빈 alias가 있습니다", g.Name)
			}
			if other, ok := names[k]; ok && other != g.Name {
				return nil, fmt.Errorf("modelGrades: %q가 %s와 %s에 함께 쓰였습니다", n, other, g.Name)
			}
			names[k] = g.Name
		}
	}
	return out, nil
}

// DefaultStaleIdleMinutes는 `worker stale`이 활성 워커를 오래된 것으로 보는 기본 유휴 시간(분)이다.
const DefaultStaleIdleMinutes = 120

// DefaultCooldownMinutes는 리셋 시각을 모르는 한도 기록에 적용하는 기본 쿨다운(분)이다.
const DefaultCooldownMinutes = 30

// Config는 steward 설정이다. 경로 값은 절대 경로이거나 `~/`로 시작해야 한다.
type Config struct {
	WorktreeBase string `json:"worktreeBase,omitempty"`
	StateDir     string `json:"stateDir,omitempty"`
	WorktreeDir  string `json:"worktreeDir,omitempty"`
	// WtCleanDisposable은 wt clean이 다시 만들 수 있는 ignored 항목(그대로 지움)으로 볼 이름 패턴이다.
	// 기본 목록(node_modules·.gradle·bin 등)에 더한다. 경로 구분자 없는 이름 또는 glob(예: "build", "*.log").
	WtCleanDisposable []string `json:"wtCleanDisposable,omitempty"`
	MaxWorkers        int      `json:"maxWorkers,omitempty"`
	// AllowedTools는 관리 세션 hook이 추가로 허용할 도구 이름이다(워커 CLI에 넘기는 WorkerAllowedTools와 별개).
	AllowedTools        []string `json:"allowedTools,omitempty"`
	AllowedWritePaths   []string `json:"allowedWritePaths,omitempty"`
	AllowedBashPrefixes []string `json:"allowedBashPrefixes,omitempty"`
	// CooldownMinutes는 리셋 시각을 모르는 한도 기록의 쿨다운(분)이다. 0이면 기본값.
	CooldownMinutes int `json:"cooldownMinutes,omitempty"`
	// Models는 `route --live`에서 CLI별 기본 모델을 덮어쓴다(키: claude·codex·agy).
	Models map[string]string `json:"models,omitempty"`
	// LimitPatterns는 `worker run`이 한도 오류로 볼 출력 정규식(Go RE2)이다. CLI별로 기본값을 통째로 바꾼다.
	LimitPatterns map[string][]string `json:"limitPatterns,omitempty"`
	// StaleIdleMinutes는 `worker stale`의 기본 유휴 시간(분)이다. 0이면 기본값.
	StaleIdleMinutes int `json:"staleIdleMinutes,omitempty"`
	// ModelGrades는 review 게이트 등급표다. 설정에는 덮어쓸 줄만 적고, Load 뒤에는 기본값과 합친 전체 표가 들어 있다.
	ModelGrades []ModelGrade `json:"modelGrades,omitempty"`
	// CLICommands는 `worker run`이 그 CLI로 인정하는 실행 파일 이름이다(기본은 CLI 이름 그대로).
	// 예: {"agy": "agy-run"}
	CLICommands map[string]string `json:"cliCommands,omitempty"`
	// WorkerAllowedTools는 `worker start`(headless)가 워커 CLI에 `--allowedTools`로 넘길 목록이다(키: CLI 이름).
	// 기본은 교체이고 Mode로 더하기를 고를 수 있다. claude만 받으며 관리 세션 hook용 AllowedTools와 별개다.
	WorkerAllowedTools       map[string][]string `json:"workerAllowedTools,omitempty"`
	WorkerAllowedToolsMode   string              `json:"workerAllowedToolsMode,omitempty"`
	WorkerAllowedToolsByRepo []WorkerToolsRepo   `json:"workerAllowedToolsByRepo,omitempty"`
	// ReviewSensitivePathsByRepo는 review risk가 민감 경로로 볼 저장소별 경로 패턴이다. 기본 민감 경로에 더하며
	// 저장소 경로(repo, 절대 경로 또는 glob)에 맞는 항목을 모두 합친다.
	ReviewSensitivePathsByRepo []ReviewSensitiveRepo `json:"reviewSensitivePathsByRepo,omitempty"`
	// Notify는 선택적 Slack 알림 설정이다. 기본은 꺼짐이다.
	Notify Notify `json:"notify,omitempty"`
	// Retro는 steward retro의 개선안 PR 정책이다. 기본은 꺼짐이고, 켜도 allowedRepos에 정확히 적은 저장소에만 PR을 만든다.
	Retro RetroConfig `json:"retro,omitempty"`
	// SessionLogRoots는 CLI별 세션 기록(transcript·rollout) 루트다(키: claude·codex). 비면 기본 루트를 쓴다.
	// steward는 이 루트 아래(심볼릭 링크를 푼 실제 경로 기준)의 기록만 연다.
	SessionLogRoots map[string]string `json:"sessionLogRoots,omitempty"`
	// ContextWindows는 모델 이름(정확 일치)별 컨텍스트 창 크기(토큰)다. 기본 표·기록 값보다 우선한다.
	ContextWindows map[string]int `json:"contextWindows,omitempty"`
	// ContextWarnPercent 이상이면 status가 컨텍스트 사용률을 노랑으로 보여 준다. 0이면 기본값.
	ContextWarnPercent int `json:"contextWarnPercent,omitempty"`
	// ContextAttentionPercent 이상이면 빨강으로 보여 주고, 관리 세션은 Attention(context_high)에 올린다. 0이면 기본값.
	ContextAttentionPercent int `json:"contextAttentionPercent,omitempty"`
	// ManagerCommands는 관리 세션 hook이 추가로 허용할 명령과 하위 명령이다. allowedBashPrefixes와 달리
	// cwd와 경로 인자가 쓰기 허용 폴더 밖인지, 인자에 glob·~user가 없는지를 hook이 함께 검사한다.
	ManagerCommands []ManagerCommand `json:"managerCommands,omitempty"`
	// WorkerWritableDirs는 `worker start`가 codex·claude 워커에 `--add-dir`로 덧붙일 쓰기 허용 폴더다.
	// 고정 경로(path)나, worktree에서 실행해 stdout 마지막 줄로 경로를 돌려받는 명령(command)을 받는다.
	WorkerWritableDirs []WorkerWritableDir `json:"workerWritableDirs,omitempty"`
	// Projects는 사용자가 등록한 프로젝트(저장소 루트)다. 관리 세션을 steward-open으로 열면 등록된 루트와 메모 폴더를
	// CLI 작업 폴더에 더해, 실행 위치가 달라도 승인된 프로젝트를 읽고 관리 문서를 쓸 수 있게 한다. hook의 쓰기 허용은
	// 넓히지 않는다. 등록은 사용자가 설정 파일로만 한다(관리 세션은 설정 폴더에 쓸 수 없음). 비어 있으면 기존 동작이다.
	Projects []Project `json:"projects,omitempty"`
	// Terminal은 worker start --mode terminal과 steward-open이 새 탭을 여는 방법이다(프리셋 이름이나 명령 템플릿).
	// 비우면 macOS Terminal.app(DefaultTerminalPreset)이다. --terminal과 환경 변수 STEWARD_TERMINAL이 이 값보다 우선한다.
	Terminal  Terminal            `json:"terminal,omitempty"`
	Terminals map[string]Terminal `json:"terminals,omitempty"`

	// configPath는 이 설정을 읽은 파일 경로다(LoadFile이 채움). 실행 중에 찾은 쓰기 허용 폴더가
	// 설정 폴더와 겹치는지 볼 때 쓴다.
	configPath string
}

// ManagerCommand는 관리 세션 hook이 허용할 명령 하나다. Subcommands 중 하나가 첫 인자일 때만 허용한다.
type ManagerCommand struct {
	Command     string   `json:"command"`
	Subcommands []string `json:"subcommands"`
}

// WorkerWritableDir는 워커 쓰기 허용 폴더 하나다. Path와 Command 중 하나만 쓴다.
type WorkerWritableDir struct {
	// Path는 고정 폴더다(절대 경로이거나 ~/로 시작).
	Path string `json:"path,omitempty"`
	// Command는 worktree에서 실행할 명령이다. Command[0]은 경로 없는 실행 파일 이름이고
	// 실행 파일은 PATH에서 찾는다(관리 세션·워커가 쓸 수 있는 곳의 실행 파일은 쓰지 않음).
	Command []string `json:"command,omitempty"`
}

// ConfigDir는 설정 파일이 든 폴더(심볼릭 링크를 푼 경로)다. 파일 경로를 모르면 빈 문자열이다.
func (c Config) ConfigDir() string {
	if c.configPath == "" {
		return ""
	}
	return filepath.Dir(resolveExisting(filepath.Clean(c.configPath)))
}

// managerCommandName은 명령·하위 명령 이름으로 받는 형식이다(경로·옵션·glob·셸 문자 없음).
var managerCommandName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// ManagerCommandDenied는 managerCommands에 넣을 수 없는 명령이다. 다른 명령을 대신 실행하는 명령과
// hook이 따로 판정하는 git·steward·gh는 이 설정으로 넓히지 않는다(넓히려면 allowedBashPrefixes를 쓴다).
var ManagerCommandDenied = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "csh": true, "tcsh": true,
	"xargs": true, "eval": true, "exec": true, "source": true, ".": true,
	"command": true, "builtin": true, "sudo": true, "doas": true, "nohup": true,
	"time": true, "nice": true, "timeout": true, "watch": true, "parallel": true, "env": true,
	"git": true, "steward": true, "gh": true,
}

// managerRunnerCommands는 인자로 받은 코드·스크립트·작업 정의를 실행하는 인터프리터·실행기다. managerCommands나
// allowedBashPrefixes에 넣으면 하위 명령을 좁혀도(예: python -c, npm run, make <대상>) 관리 세션이 임의 코드를
// 실행할 수 있다. 기존 설정 호환을 위해 거부하지 않고 경고만 한다.
var managerRunnerCommands = map[string]bool{
	"python": true, "python3": true, "node": true, "deno": true, "bun": true, "perl": true, "ruby": true,
	"php": true, "lua": true, "osascript": true, "awk": true, "gawk": true, "java": true,
	"npx": true, "npm": true, "pnpm": true, "yarn": true, "uv": true, "uvx": true, "pipx": true,
	"make": true, "just": true, "rake": true, "go": true, "cargo": true, "gradle": true, "mvn": true,
	"docker": true, "podman": true,
}

// ManagerCommandWarnings는 managerCommands·allowedBashPrefixes 중 인터프리터·실행기로 시작하는 항목마다 경고 한
// 줄을 돌려준다. 동작은 막지 않는다.
func (c Config) ManagerCommandWarnings() []string {
	var out []string
	for _, m := range c.ManagerCommands {
		if managerRunnerCommands[m.Command] {
			out = append(out, fmt.Sprintf("managerCommands의 %s는 인터프리터·실행기라 하위 명령(%s)을 좁혀도 관리 세션이 임의 코드를 실행할 수 있습니다",
				m.Command, strings.Join(m.Subcommands, ", ")))
		}
	}
	for _, p := range c.AllowedBashPrefixes {
		if f := strings.Fields(p); len(f) > 0 && managerRunnerCommands[filepath.Base(f[0])] {
			out = append(out, fmt.Sprintf("allowedBashPrefixes의 %q는 인터프리터·실행기로 시작해 관리 세션이 임의 코드를 실행할 수 있습니다", p))
		}
	}
	return out
}

// AllowedWritePathWarnings는 allowedWritePaths 중 git 저장소 작업 트리 안(메모 폴더 아래 제외)을 가리키는 항목마다
// 경고 한 줄을 돌려준다. 관리 세션이 저장소 파일을 직접 고칠 수 있게 되지만, 기존 설정을 갑자기 못 쓰게 하지 않도록
// 막지 않고 경고만 한다. 저장소 판정은 자신이나 상위 폴더의 .git(폴더, worktree·submodule의 .git 파일)로 한다.
func (c Config) AllowedWritePathWarnings() []string {
	notes := resolveExisting(NotesDir(c.StateDir))
	var out []string
	for _, p := range c.AllowedWritePaths {
		root := resolveExisting(p)
		if c.StateDir != "" && within(notes, root) {
			continue
		}
		if repo, ok := gitWorkTree(root); ok {
			out = append(out, fmt.Sprintf("allowedWritePaths(%s)가 git 저장소 작업 트리(%s) 안에 있어 관리 세션이 저장소 파일을 직접 고칠 수 있습니다. 저장소 작업은 worktree 워커에 맡기고 이 경로는 저장소 밖으로 옮기세요", p, repo))
		}
	}
	return out
}

// gitWorkTree는 p 자신이나 상위 폴더 중 .git(폴더 또는 파일)이 있는 가장 가까운 폴더를 돌려준다.
func gitWorkTree(p string) (string, bool) {
	for dir := filepath.Clean(p); ; {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// validateManagerCommands는 managerCommands 형식을 확인한다.
func validateManagerCommands(list []ManagerCommand) error {
	seen := map[string]bool{}
	for _, m := range list {
		if !managerCommandName.MatchString(m.Command) {
			return fmt.Errorf("managerCommands의 command는 경로가 아닌 실행 파일 이름이어야 합니다(영문·숫자·._+-): %q", m.Command)
		}
		if ManagerCommandDenied[m.Command] {
			return fmt.Errorf("managerCommands에 %s를 넣을 수 없습니다(다른 명령을 실행하거나 hook이 따로 판정하는 명령)", m.Command)
		}
		if seen[m.Command] {
			return fmt.Errorf("managerCommands에 %s가 두 번 있습니다", m.Command)
		}
		seen[m.Command] = true
		if len(m.Subcommands) == 0 {
			return fmt.Errorf("managerCommands.%s의 subcommands가 비어 있습니다(허용할 하위 명령을 적으세요)", m.Command)
		}
		subs := map[string]bool{}
		for _, s := range m.Subcommands {
			if !managerCommandName.MatchString(s) {
				return fmt.Errorf("managerCommands.%s의 하위 명령 %q가 잘못되었습니다(영문·숫자·._+-, '-'로 시작하지 않음)", m.Command, s)
			}
			if subs[s] {
				return fmt.Errorf("managerCommands.%s에 하위 명령 %s가 두 번 있습니다", m.Command, s)
			}
			subs[s] = true
		}
	}
	return nil
}

// normalizeWorkerWritableDirs는 workerWritableDirs 형식을 확인하고 path를 절대 경로로 정리한다.
// 고정 경로는 루트·홈 자체이거나 상태 폴더·설정 폴더와 겹치면 오류다(워커가 steward 기록이나 설정을 고칠 수 있게 됨).
func (c *Config) normalizeWorkerWritableDirs() error {
	for i, d := range c.WorkerWritableDirs {
		hasPath, hasCmd := d.Path != "", len(d.Command) > 0
		if hasPath == hasCmd {
			return fmt.Errorf("workerWritableDirs[%d]에는 path와 command 중 하나만 적어야 합니다", i)
		}
		if hasCmd {
			name := d.Command[0]
			if name == "" || name == "." || name == ".." || strings.ContainsRune(name, filepath.Separator) || strings.HasPrefix(name, "-") {
				return fmt.Errorf("workerWritableDirs[%d].command[0]는 경로가 아닌 실행 파일 이름이어야 합니다: %q", i, name)
			}
			for _, a := range d.Command {
				if strings.ContainsAny(a, "\x00\n\r") {
					return fmt.Errorf("workerWritableDirs[%d].command에 줄바꿈·NUL이 있습니다", i)
				}
			}
			continue
		}
		dir, err := absPath(fmt.Sprintf("workerWritableDirs[%d].path", i), d.Path)
		if err != nil {
			return err
		}
		if err := rejectBroadRoot(fmt.Sprintf("workerWritableDirs[%d].path", i), dir); err != nil {
			return err
		}
		if err := c.CheckWorkerWritableDir(dir); err != nil {
			return fmt.Errorf("workerWritableDirs[%d].path: %w", i, err)
		}
		c.WorkerWritableDirs[i].Path = dir
	}
	return nil
}

// CheckWorkerWritableDir는 워커 쓰기 허용 폴더 p가 상태 폴더나 설정 폴더와 겹치지 않는지 본다
// (같거나, 한쪽이 다른 쪽 아래). 겹치면 워커가 workers.json 같은 기록이나 설정·hook 설정을 고칠 수 있다.
// 실행 중에 명령으로 찾은 경로에도 같은 검사를 쓴다.
func (c Config) CheckWorkerWritableDir(p string) error {
	rp := resolveExisting(filepath.Clean(p))
	if c.StateDir != "" {
		state := resolveExisting(c.StateDir)
		if within(rp, state) || within(state, rp) {
			return fmt.Errorf("상태 폴더(%s)와 겹칩니다: %s", c.StateDir, p)
		}
	}
	if dir := c.ConfigDir(); dir != "" {
		if within(rp, dir) || within(dir, rp) {
			return fmt.Errorf("설정 폴더(%s)와 겹칩니다: %s", dir, p)
		}
	}
	return sensitiveWritableDir(p, rp)
}

// sensitiveHomeDirs는 홈 아래에서 워커에게 쓰기를 주면 샌드박스 밖 실행으로 이어지는 폴더다. CLI 설정·hook
// (.claude, .codex 등), git 전역 hook·설정(.config/git), 셸·ssh 설정, PATH의 실행 파일(.local/bin)이 있다.
// ~/.local은 도구 상태(~/.local/state/<도구>)를 쓰는 정상 사용이 있어 실행 파일 폴더(.local/bin)만 막는다.
var sensitiveHomeDirs = []string{
	".claude", ".codex", ".cursor", ".gemini", ".config", ".ssh", ".gnupg", filepath.Join(".local", "bin"),
}

// sharedRootsCanonical은 루트 바로 아래 폴더(/tmp, /var 등)와 임시 폴더의 심볼릭 링크를 푼 경로를 돌려준다.
// macOS의 /tmp는 /private/tmp를 가리키므로, 루트 바로 아래인지 이름만 보면 /private/tmp를 놓친다.
func sharedRootsCanonical() []string {
	root := string(filepath.Separator)
	names := []string{"tmp", "var", "etc"}
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			names = append(names, e.Name())
		}
	}
	var out []string
	for _, n := range names {
		if real, err := filepath.EvalSymlinks(filepath.Join(root, n)); err == nil {
			out = append(out, filepath.Clean(real))
		}
	}
	if tmp := os.TempDir(); tmp != "" {
		if real, err := filepath.EvalSymlinks(tmp); err == nil {
			out = append(out, filepath.Clean(real))
		}
	}
	return out
}

// hookConfigNames는 그 아래를 쓸 수 있으면 다음 git·CLI 실행에서 명령이 실행되는 설정 폴더 이름이다
// (저장소 hook·설정, 프로젝트별 CLI hook 설정).
var hookConfigNames = []string{".git", ".claude", ".codex", ".cursor", ".husky", ".githooks"}

// sensitiveWritableDir는 워커 쓰기 허용 폴더가 너무 넓거나 hook 설정을 포함하는지 본다. p는 정리한 경로,
// rp는 심볼릭 링크를 푼 경로다. 거부: 홈이나 그 상위, 루트 바로 아래 폴더(/tmp, /Users 등), 홈의 민감한
// 폴더와 겹치는 경로, 경로 안에 .git·.claude 같은 설정 폴더가 있는 경로, 바로 아래에 그런 폴더가 있는
// 경로(저장소·프로젝트 루트). 더 깊은 곳의 저장소까지는 찾지 않는다.
func sensitiveWritableDir(p, rp string) error {
	for _, q := range []string{filepath.Clean(p), rp} {
		if q == string(filepath.Separator) || filepath.Dir(q) == string(filepath.Separator) {
			return fmt.Errorf("파일시스템 루트나 그 바로 아래 폴더는 너무 넓습니다: %s", p)
		}
	}
	for _, s := range sharedRootsCanonical() {
		if rp == s {
			return fmt.Errorf("공유 폴더(%s)라 너무 넓습니다: %s", s, p)
		}
	}
	if home, err := homeDir(); err == nil {
		rh := resolveExisting(home)
		for _, h := range []string{filepath.Clean(home), rh} {
			if within(rp, h) || within(filepath.Clean(p), h) {
				return fmt.Errorf("홈 디렉토리(%s)를 포함합니다: %s", home, p)
			}
		}
		for _, name := range sensitiveHomeDirs {
			s := resolveExisting(filepath.Join(home, name))
			if within(rp, s) || within(s, rp) {
				return fmt.Errorf("홈의 %s(CLI·git·셸 설정이나 실행 파일)와 겹칩니다: %s", name, p)
			}
		}
	}
	for _, q := range []string{filepath.Clean(p), rp} {
		for _, c := range strings.Split(filepath.ToSlash(q), "/") {
			for _, name := range hookConfigNames {
				if c == name {
					return fmt.Errorf("%s 폴더(hook·설정) 안의 경로입니다: %s", name, p)
				}
			}
		}
	}
	for _, name := range hookConfigNames {
		if _, err := os.Lstat(filepath.Join(rp, name)); err == nil {
			return fmt.Errorf("바로 아래에 %s(hook·설정)가 있는 폴더입니다(저장소·프로젝트 루트): %s", name, p)
		}
	}
	return nil
}

// 컨텍스트 사용률 기준의 기본값(%).
const (
	DefaultContextWarnPercent      = 60
	DefaultContextAttentionPercent = 80
)

// defaultSessionLogRoots는 홈 기준 CLI별 세션 기록 기본 루트다.
var defaultSessionLogRoots = map[string]string{
	CLIClaude: filepath.Join(".claude", "projects"),
	CLICodex:  filepath.Join(".codex", "sessions"),
}

// SessionLogRoot는 cli의 세션 기록 루트다. 설정 sessionLogRoots > 홈 기준 기본값 순이고,
// 지원하지 않는 CLI이거나 홈을 모르면 빈 문자열이다.
func (c Config) SessionLogRoot(cli string) string {
	if p := c.SessionLogRoots[cli]; p != "" {
		return p
	}
	rel, ok := defaultSessionLogRoots[cli]
	if !ok {
		return ""
	}
	home, err := homeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, rel)
}

// validateContext는 sessionLogRoots·contextWindows·사용률 기준을 확인하고 기본값을 채운다.
func (c *Config) validateContext() error {
	for cli, p := range c.SessionLogRoots {
		if _, ok := defaultSessionLogRoots[cli]; !ok {
			return fmt.Errorf("sessionLogRoots: 모르는 CLI %q (가능한 값: %s, %s)", cli, CLIClaude, CLICodex)
		}
		dir, err := absPath("sessionLogRoots."+cli, p)
		if err != nil {
			return err
		}
		if err := rejectBroadRoot("sessionLogRoots."+cli, dir); err != nil {
			return err
		}
		c.SessionLogRoots[cli] = dir
	}
	for model, n := range c.ContextWindows {
		if strings.TrimSpace(model) == "" {
			return errors.New("contextWindows에 빈 모델 이름이 있습니다")
		}
		if n < 1 {
			return fmt.Errorf("contextWindows.%s는 양수여야 합니다: %d", model, n)
		}
	}
	if c.ContextWarnPercent == 0 {
		c.ContextWarnPercent = DefaultContextWarnPercent
	}
	if c.ContextAttentionPercent == 0 {
		c.ContextAttentionPercent = DefaultContextAttentionPercent
	}
	if c.ContextWarnPercent < 1 || c.ContextWarnPercent > 100 {
		return fmt.Errorf("contextWarnPercent는 1~100이어야 합니다: %d", c.ContextWarnPercent)
	}
	if c.ContextAttentionPercent < 1 || c.ContextAttentionPercent > 100 {
		return fmt.Errorf("contextAttentionPercent는 1~100이어야 합니다: %d", c.ContextAttentionPercent)
	}
	if c.ContextWarnPercent > c.ContextAttentionPercent {
		return fmt.Errorf("contextWarnPercent(%d)는 contextAttentionPercent(%d) 이하여야 합니다", c.ContextWarnPercent, c.ContextAttentionPercent)
	}
	return nil
}

// Notify는 워커 상태 알림 설정이다. 토큰은 저장하지 않고 토큰이 든 환경 변수 이름만 둔다.
type Notify struct {
	Enabled bool `json:"enabled,omitempty"`
	// SlackTokenEnv는 Slack 봇 토큰이 든 환경 변수 이름이다(예: STEWARD_SLACK_TOKEN).
	SlackTokenEnv string `json:"slackTokenEnv,omitempty"`
	SlackChannel  string `json:"slackChannel,omitempty"`
	// AllowedRepos는 외부 알림을 보내도 되는 저장소다(remote URL 또는 경로 패턴).
	// 비어 있거나 맞는 항목이 없으면 외부로 보내지 않는다(비공개 저장소 차단).
	AllowedRepos []string `json:"allowedRepos,omitempty"`
}

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validate는 notify 설정을 확인한다. 오류 메시지에 slackTokenEnv 값을 넣지 않는다.
// 환경 변수 이름 자리에 토큰 자체를 적은 실수일 수 있기 때문이다.
func (n Notify) validate() error {
	if n.SlackTokenEnv != "" && !envNamePattern.MatchString(n.SlackTokenEnv) {
		return errors.New("notify.slackTokenEnv는 환경 변수 이름이어야 합니다(영문·숫자·밑줄). 토큰 값은 설정에 적지 말고 환경 변수에 두세요")
	}
	for _, r := range n.AllowedRepos {
		if strings.TrimSpace(r) == "" {
			return errors.New("notify.allowedRepos에 빈 항목이 있습니다")
		}
		// 잘못된 glob은 알림 때 조용히 "맞지 않음"이 되므로 로드할 때 알린다. `/**` 접미사는 notify가 따로 다룬다.
		glob, _ := strings.CutSuffix(strings.TrimSpace(r), "/**")
		if _, err := path.Match(glob, ""); err != nil {
			return fmt.Errorf("notify.allowedRepos의 패턴 %q가 올바른 glob이 아닙니다: %w", r, err)
		}
	}
	if !n.Enabled {
		return nil
	}
	if n.SlackTokenEnv == "" {
		return errors.New("notify.enabled가 true면 notify.slackTokenEnv가 필요합니다")
	}
	if strings.TrimSpace(n.SlackChannel) == "" {
		return errors.New("notify.enabled가 true면 notify.slackChannel이 필요합니다")
	}
	return nil
}

// DefaultRetroMinCount는 retro 개선안 PR을 만드는 최소 신호 수의 기본값이다(소량 집계로 개별 작업을 유추하지 않게).
const DefaultRetroMinCount = 3

// RetroConfig는 steward retro의 개선안 PR 정책이다.
type RetroConfig struct {
	Enabled bool `json:"enabled,omitempty"`
	// AllowedRepos는 개선안 PR을 만들어도 되는 저장소의 정규화 원격 식별자(`github.com/owner/repo`)다.
	// 정확히 일치해야 하며(owner·repo는 대소문자 무시, 소문자로 저장) glob·로컬 경로·URL·github.com 밖 host는 받지 않는다.
	AllowedRepos []string `json:"allowedRepos,omitempty"`
	// MinCount는 PR을 만드는 최소 신호(explicit+inferred) 수다. 0이면 기본값.
	MinCount int `json:"minCount,omitempty"`
}

// normalize는 retro 설정의 기본값을 채우고 allowedRepos가 정확한 식별자인지 확인한다.
func (r *RetroConfig) normalize() error {
	if r.MinCount == 0 {
		r.MinCount = DefaultRetroMinCount
	}
	if r.MinCount < 1 {
		return fmt.Errorf("retro.minCount는 1 이상이어야 합니다: %d", r.MinCount)
	}
	seen := map[string]bool{}
	for i, repo := range r.AllowedRepos {
		switch {
		case strings.TrimSpace(repo) == "":
			return errors.New("retro.allowedRepos에 빈 항목이 있습니다")
		case strings.ContainsAny(repo, "*?["):
			return fmt.Errorf("retro.allowedRepos는 glob을 받지 않습니다(정확한 host/owner/repo만): %q", repo)
		case strings.HasPrefix(repo, "/") || strings.HasPrefix(repo, "~") || strings.HasPrefix(repo, "."):
			return fmt.Errorf("retro.allowedRepos는 로컬 경로를 받지 않습니다(host/owner/repo 형식, 예: github.com/owner/repo): %q", repo)
		case strings.Contains(repo, "://") || strings.Contains(repo, "@") || strings.Contains(repo, ":"):
			return fmt.Errorf("retro.allowedRepos는 URL이 아니라 host/owner/repo 형식이어야 합니다(예: github.com/owner/repo): %q", repo)
		case !repoid.ValidID(repo):
			return fmt.Errorf("retro.allowedRepos 항목은 host/owner/repo 형식이어야 합니다(소문자 host, 예: github.com/owner/repo): %q", repo)
		case !repoid.IsGitHub(repo):
			return fmt.Errorf("retro.allowedRepos는 github.com 저장소만 받습니다(개선안 PR은 gh로 github.com에만 엶): %q", repo)
		}
		// github.com의 owner·repo는 대소문자를 가리지 않으므로 소문자로 저장해 origin 정규화 값과 비교한다.
		canon := repoid.Canonical(repo)
		if seen[canon] {
			return fmt.Errorf("retro.allowedRepos에 같은 항목이 두 번 있습니다(대소문자 무시): %q", repo)
		}
		seen[canon] = true
		r.AllowedRepos[i] = canon
	}
	return nil
}

// ResolveConfigPath는 STEWARD_CONFIG → $XDG_CONFIG_HOME/steward/config.json →
// ~/.config/steward/config.json 순서로 설정 파일 경로를 정한다.
// macOS도 Linux와 같은 경로를 쓰도록 os.UserConfigDir는 쓰지 않는다.
func ResolveConfigPath() (string, error) {
	if p := os.Getenv("STEWARD_CONFIG"); p != "" {
		return envAbsPath("STEWARD_CONFIG", p)
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "steward", "config.json"), nil
	}
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "steward", "config.json"), nil
}

// ResolveStateDir는 STEWARD_STATE_DIR → $XDG_STATE_HOME/steward →
// ~/.local/state/steward 순서로 상태 폴더를 정한다.
func ResolveStateDir() (string, error) {
	if p := os.Getenv("STEWARD_STATE_DIR"); p != "" {
		return envAbsPath("STEWARD_STATE_DIR", p)
	}
	if x := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "steward"), nil
	}
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "steward"), nil
}

// Load는 설정 파일을 읽는다. 파일이 없으면 기본값을 돌려주고,
// 파일이 있는데 읽거나 해석할 수 없으면 오류를 돌려준다(hook은 이 오류로 차단한다).
func Load() (Config, error) {
	path, err := ResolveConfigPath()
	if err != nil {
		return Config{}, err
	}
	return LoadFile(path)
}

// LoadFile은 지정한 경로의 설정 파일을 읽는다. 규칙은 Load와 같다.
func LoadFile(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return Config{}, fmt.Errorf("설정 파일을 읽을 수 없습니다(%s): %w", path, err)
	default:
		dec := json.NewDecoder(bytes.NewReader(data))
		// 키 오타가 조용히 무시되면 허용 목록이 기대와 달라지므로 모르는 키는 오류로 본다.
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return Config{}, fmt.Errorf("설정 파일 형식이 잘못되었습니다(%s): %w", path, err)
		}
		var extra any
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			return Config{}, fmt.Errorf("설정 파일 형식이 잘못되었습니다(%s): JSON 뒤에 불필요한 내용이 있습니다", path)
		}
	}
	if err := cfg.normalize(path); err != nil {
		return Config{}, fmt.Errorf("설정 값이 잘못되었습니다(%s): %w", path, err)
	}
	warnings := append(cfg.WorkerRepoPatternWarnings(), cfg.ReviewRepoPatternWarnings()...)
	warnings = append(warnings, cfg.ManagerCommandWarnings()...)
	for _, warning := range append(warnings, cfg.AllowedWritePathWarnings()...) {
		fmt.Fprintln(os.Stderr, "steward: 경고: "+warning)
	}
	return cfg, nil
}

// normalize는 기본값을 채우고 경로를 절대 경로로 정리한다.
// 상태 폴더는 STEWARD_STATE_DIR 환경 변수가 설정 파일 값보다 우선한다.
// configPath는 이 설정 파일의 경로로, 쓰기 허용 루트와 겹치는지 검사하는 데 쓴다.
func (c *Config) normalize(configPath string) error {
	if c.WorktreeBase == "" {
		c.WorktreeBase = "remote"
	}
	if c.WorktreeBase != "remote" && c.WorktreeBase != "local" {
		return fmt.Errorf("worktreeBase는 remote 또는 local이어야 합니다: %q", c.WorktreeBase)
	}
	if c.MaxWorkers == 0 {
		c.MaxWorkers = DefaultMaxWorkers
	}
	if c.MaxWorkers < 1 {
		return fmt.Errorf("maxWorkers는 1 이상이어야 합니다: %d", c.MaxWorkers)
	}
	if c.CooldownMinutes == 0 {
		c.CooldownMinutes = DefaultCooldownMinutes
	}
	if c.CooldownMinutes < 1 {
		return fmt.Errorf("cooldownMinutes는 1 이상이어야 합니다: %d", c.CooldownMinutes)
	}
	if c.StaleIdleMinutes == 0 {
		c.StaleIdleMinutes = DefaultStaleIdleMinutes
	}
	if c.StaleIdleMinutes < 1 {
		return fmt.Errorf("staleIdleMinutes는 1 이상이어야 합니다: %d", c.StaleIdleMinutes)
	}
	grades, err := mergeModelGrades(c.ModelGrades)
	if err != nil {
		return err
	}
	c.ModelGrades = grades
	// route --live에서만 쓰지만, 오타가 CLI 선택 단계에서야 드러나지 않도록 모든 명령에서 확인한다.
	if err := ValidateModels(c.Models); err != nil {
		return err
	}
	for cli, pats := range c.LimitPatterns {
		if !IsKnownCLI(cli) {
			return fmt.Errorf("limitPatterns: 모르는 CLI %q (가능한 값: %s)", cli, strings.Join(KnownCLIs(), ", "))
		}
		if len(pats) == 0 {
			return fmt.Errorf("limitPatterns.%s가 비어 있습니다(기본값을 쓰려면 키를 빼세요)", cli)
		}
		for _, p := range pats {
			if strings.TrimSpace(p) == "" {
				return fmt.Errorf("limitPatterns.%s에 빈 정규식이 있습니다", cli)
			}
			if _, err := regexp.Compile(p); err != nil {
				return fmt.Errorf("limitPatterns.%s의 정규식이 잘못되었습니다(%q): %w", cli, p, err)
			}
		}
	}
	for cli, name := range c.CLICommands {
		if !IsKnownCLI(cli) {
			return fmt.Errorf("cliCommands: 모르는 CLI %q (가능한 값: %s)", cli, strings.Join(KnownCLIs(), ", "))
		}
		// 경로가 아니라 실행 파일 이름만 받는다. worker run은 명령의 파일 이름(basename)과 비교한다.
		if name == "" || name == "." || name == ".." || strings.ContainsRune(name, filepath.Separator) {
			return fmt.Errorf("cliCommands.%s는 경로가 아닌 실행 파일 이름이어야 합니다: %q", cli, name)
		}
	}

	if err := ValidateWorkerAllowedTools(c.WorkerAllowedTools); err != nil {
		return err
	}

	if err := validateWorkerToolsMode("workerAllowedToolsMode", c.WorkerAllowedToolsMode); err != nil {
		return err
	}
	for i, rule := range c.WorkerAllowedToolsByRepo {
		if !filepath.IsAbs(rule.Repo) {
			return fmt.Errorf("workerAllowedToolsByRepo[%d].repo는 절대 경로 또는 glob이어야 합니다", i)
		}
		if clean := filepath.Clean(rule.Repo); clean != rule.Repo {
			return fmt.Errorf("workerAllowedToolsByRepo[%d].repo는 정리된 경로여야 합니다: %q 대신 %q를 쓰세요", i, rule.Repo, clean)
		}
		if _, err := filepath.Match(rule.Repo, ""); err != nil {
			return fmt.Errorf("workerAllowedToolsByRepo[%d].repo: %w", i, err)
		}
		if err := validateWorkerToolsMode(fmt.Sprintf("workerAllowedToolsByRepo[%d].mode", i), rule.Mode); err != nil {
			return err
		}
		if err := validateWorkerToolList(fmt.Sprintf("workerAllowedToolsByRepo[%d].claude", i), rule.Claude, false); err != nil {
			return err
		}
	}

	if err := c.validateReviewSensitivePaths(); err != nil {
		return err
	}

	if err := c.Notify.validate(); err != nil {
		return err
	}

	if err := c.Retro.normalize(); err != nil {
		return err
	}

	if err := c.validateContext(); err != nil {
		return err
	}

	if err := c.validateTerminals(); err != nil {
		return err
	}

	switch {
	case os.Getenv("STEWARD_STATE_DIR") != "" || c.StateDir == "":
		dir, err := ResolveStateDir()
		if err != nil {
			return err
		}
		c.StateDir = dir
	default:
		dir, err := absPath("stateDir", c.StateDir)
		if err != nil {
			return err
		}
		c.StateDir = dir
	}

	if c.WorktreeDir != "" {
		dir, err := absPath("worktreeDir", c.WorktreeDir)
		if err != nil {
			return err
		}
		c.WorktreeDir = dir
	}
	if err := ValidateWtCleanDisposable(c.WtCleanDisposable); err != nil {
		return err
	}

	for i, p := range c.AllowedWritePaths {
		dir, err := absPath("allowedWritePaths", p)
		if err != nil {
			return err
		}
		c.AllowedWritePaths[i] = dir
	}

	// 루트나 홈 전체를 쓰기 허용 루트로 두면 hook이 사실상 모든 쓰기를 허용한다.
	if err := rejectBroadRoot("stateDir", c.StateDir); err != nil {
		return err
	}
	for _, p := range c.AllowedWritePaths {
		if err := rejectBroadRoot("allowedWritePaths", p); err != nil {
			return err
		}
	}

	if err := c.checkWriteBoundaries(configPath); err != nil {
		return err
	}

	if err := validateManagerCommands(c.ManagerCommands); err != nil {
		return err
	}
	c.configPath = configPath
	if err := c.normalizeWorkerWritableDirs(); err != nil {
		return err
	}
	if err := c.normalizeProjects(configPath); err != nil {
		return err
	}

	for _, t := range c.AllowedTools {
		if judgedTools[t] {
			return fmt.Errorf("allowedTools에 %s를 넣을 수 없습니다(hook 판정을 건너뛰게 됩니다)", t)
		}
	}
	return nil
}

// checkWriteBoundaries는 관리 세션이 쓸 수 있는 루트(메모 폴더 + allowedWritePaths)가
// 설정 폴더(config.json, Claude Code hook 설정)나 steward가 관리하는 상태 파일을 덮지 않는지 본다.
// 덮으면 관리 세션이 허용 목록을 넓히거나 상태 기록을 조작해 hook을 무력화할 수 있다.
func (c *Config) checkWriteBoundaries(configPath string) error {
	notes := NotesDir(c.StateDir)
	configDir := ""
	if configPath != "" {
		configDir = filepath.Dir(resolveExisting(filepath.Clean(configPath)))
	}
	state := resolveExisting(c.StateDir)
	roots := append([]string{notes}, c.AllowedWritePaths...)
	for i, r := range roots {
		key := "allowedWritePaths"
		if i == 0 {
			key = "stateDir"
		}
		root := resolveExisting(r)
		if configDir != "" && within(root, configDir) {
			return fmt.Errorf("%s(%s)가 설정 파일 폴더(%s)를 덮습니다. 관리 세션이 설정을 고칠 수 있게 됩니다", key, r, configDir)
		}
		if i == 0 {
			// notes가 심볼릭 링크로 상태 폴더 밖(예: 저장소)이나 상태 폴더 자체를 가리키면
			// 링크 대상 전체가 쓰기 허용 루트가 되므로, 실제 경로가 상태 폴더의 엄격한 하위여야 한다.
			if root == state || !within(state, root) {
				return fmt.Errorf("메모 폴더(%s)의 실제 경로(%s)가 상태 폴더(%s) 안에 있지 않습니다", r, root, state)
			}
			continue
		}
		if within(root, state) {
			return fmt.Errorf("allowedWritePaths(%s)가 상태 폴더(%s)를 덮습니다. 메모는 %s 아래에 쓰세요", r, c.StateDir, notes)
		}
		if within(state, root) && !within(resolveExisting(notes), root) {
			return fmt.Errorf("allowedWritePaths(%s)는 상태 폴더 안에서는 %s 아래만 쓸 수 있습니다", r, notes)
		}
	}
	return nil
}

// within은 p가 root와 같거나 그 아래인지 경로 단위로 본다.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// resolveExisting은 존재하는 가장 깊은 상위 폴더의 심볼릭 링크를 풀어 비교가
// 링크 여부와 상관없이 같게 한다(macOS의 /var → /private/var 등).
func resolveExisting(p string) string {
	p = filepath.Clean(p)
	cur := p
	var rest []string
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				real = filepath.Join(real, rest[i])
			}
			return real
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = append(rest, filepath.Base(cur))
		cur = parent
	}
}

// ValidateWorkerAllowedTools는 설정 workerAllowedTools의 형식을 확인한다. 지금은 claude 키만 받는다.
//
// 형식이 깨진 항목만 설정 오류다(괄호가 맞지 않거나 닫는 괄호 뒤에 글자가 더 있는 항목 포함). 항목은 쉼표로 이어 `--allowedTools` 값 하나로 넘기므로 쉼표·줄바꿈·제어
// 문자와 '-'로 시작하는 항목은 받지 않는다(규칙이 쪼개지거나 옵션으로 읽힌다). 빈 항목·앞뒤 공백·빈 목록,
// 모르는 CLI 키와 아직 지원하지 않는 CLI 키도 오류다.
//
// 넓은 권한(셸 전체, 셸·인터프리터·네트워크 명령, git push, 앞·중간 와일드카드)은 사용자가 자기 설정에서
// 승인하는 것이므로 막지 않는다. WorkerAllowedToolsWarnings로 경고만 낸다.
func ValidateWorkerAllowedTools(m map[string][]string) error {
	for cli, tools := range m {
		if cli != CLIClaude {
			if IsKnownCLI(cli) {
				return fmt.Errorf("workerAllowedTools: %s는 아직 지원하지 않습니다(가능한 값: %s)", cli, CLIClaude)
			}
			return fmt.Errorf("workerAllowedTools: 모르는 CLI %q (가능한 값: %s)", cli, CLIClaude)
		}
		if err := validateWorkerToolList("workerAllowedTools."+cli, tools, true); err != nil {
			return err
		}
	}
	return nil
}

func validateWorkerToolList(key string, tools []string, global bool) error {
	if len(tools) == 0 {
		if global {
			return fmt.Errorf("%s가 비어 있습니다(기본값을 쓰려면 키를 빼세요)", key)
		}
		return fmt.Errorf("%s가 비어 있습니다(도구를 하나 이상 적거나 저장소 규칙 항목을 제거하세요)", key)
	}
	for _, tool := range tools {
		if err := checkWorkerTool(tool); err != nil {
			return fmt.Errorf("%s의 %q: %w", key, tool, err)
		}
	}
	return nil
}

// checkWorkerTool은 workerAllowedTools 항목 하나의 형식을 확인한다.
func checkWorkerTool(t string) error {
	if strings.TrimSpace(t) == "" {
		return errors.New("빈 항목입니다")
	}
	if t != strings.TrimSpace(t) || strings.HasPrefix(t, "-") {
		return errors.New("앞뒤 공백이 있거나 '-'로 시작합니다")
	}
	for _, r := range t {
		if r == ',' || unicode.IsControl(r) {
			return errors.New("쉼표·줄바꿈·제어 문자는 쓸 수 없습니다(항목마다 하나씩 적으세요)")
		}
	}
	return checkWorkerToolParens(t)
}

// checkWorkerToolParens는 괄호가 있는 항목이 `이름(내용)` 한 덩어리인지 본다. 여는 괄호가 닫히지 않거나
// (`Bash(make test`), 닫는 괄호가 먼저 오거나(`Bash)`), 첫 괄호가 닫힌 뒤에 글자가 더 있으면
// (`Bash(ls)x`, `Bash(ls)(rm)`) 규칙이 의도와 다르게 읽히므로 오류다. 괄호가 없는 항목(`Read`)은 그대로 둔다.
func checkWorkerToolParens(t string) error {
	open := strings.IndexByte(t, '(')
	if open < 0 {
		if strings.ContainsRune(t, ')') {
			return errors.New("여는 괄호 없이 ')'가 있습니다")
		}
		return nil
	}
	if open == 0 {
		return errors.New("괄호 앞에 도구 이름이 없습니다(예: Bash(make test))")
	}
	if strings.ContainsRune(t[:open], ')') {
		return errors.New("여는 괄호 앞에 ')'가 있습니다")
	}
	depth := 0
	for i := open; i < len(t); i++ {
		switch t[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(t)-1 {
				return errors.New("괄호가 닫힌 뒤에 글자가 더 있습니다")
			}
		}
	}
	if depth != 0 {
		return errors.New("괄호가 맞지 않습니다(')'로 끝나야 합니다)")
	}
	return nil
}

// workerToolShells는 임의 명령을 실행하게 하는 셸·인터프리터·명령 실행기다(Bash 규칙의 첫 단어로 비교).
var workerToolShells = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "fish": true, "dash": true, "ksh": true, "csh": true, "tcsh": true,
	"env": true, "eval": true, "exec": true, "xargs": true, "sudo": true, "nohup": true, "command": true,
	"python": true, "python3": true, "node": true, "deno": true, "bun": true, "npx": true, "perl": true,
	"ruby": true, "php": true, "lua": true, "osascript": true,
}

// workerToolNetwork는 네트워크에 접속하는 명령이다(Bash 규칙의 첫 단어로 비교).
var workerToolNetwork = map[string]bool{
	"curl": true, "wget": true, "nc": true, "ncat": true, "netcat": true, "ssh": true, "scp": true,
	"sftp": true, "rsync": true, "ftp": true, "telnet": true,
}

// WorkerAllowedToolsWarnings는 cli 워커에 넘길 허용 도구 중 넓은 권한을 여는 항목마다 경고 한 줄을 돌려준다.
// 형식 확인은 ValidateWorkerAllowedTools가 하고, 여기서는 동작을 막지 않는다. 경고 대상:
//   - 제한 없는 Bash(`Bash`, `Bash(*)`, `Bash(:*)`)
//   - git push를 허용할 수 있는 항목(`Bash(git push:*)`, `Bash(git:*)`, `Bash(git pu*)`, `Bash(git -c:*)` 등)
//   - 셸·인터프리터·네트워크 명령으로 시작하는 항목(`Bash(bash:*)`, `Bash(env:*)`, `Bash(curl:*)`, `Bash(curl*)` 등).
//     첫 단어에 `*`가 바로 붙으면 그 단어로 시작하는 명령 이름도 본다(`Bash(cur*)`는 curl, `Bash(s*)`는 sh·ssh)
//   - 패턴 앞이나 중간에 와일드카드가 있는 항목(`Bash(git * main)`, `Bash(* --version)`)
//
// 첫 단어로만 판단하는 휴리스틱이라 모든 위험을 찾지는 못한다(예: 테스트 명령이 실행하는 코드).
func WorkerAllowedToolsWarnings(cli string, tools []string) []string {
	return WorkerAllowedToolsWarningsAt("workerAllowedTools."+cli, tools)
}

// WorkerAllowedToolsWarningsAt는 실제 설정 키를 경고에 표시한다.
func WorkerAllowedToolsWarningsAt(key string, tools []string) []string {
	var out []string
	for _, t := range tools {
		if reasons := workerToolRisks(t); len(reasons) > 0 {
			out = append(out, fmt.Sprintf("%s의 %q는 %s", key, t, strings.Join(reasons, "; ")))
		}
	}
	return out
}

// workerToolRisks는 항목 하나가 넓은 권한을 여는 이유들을 돌려준다(없으면 nil).
func workerToolRisks(t string) []string {
	const unrestricted = "셸 명령 전체를 허용합니다"
	name, rest, hasArgs := strings.Cut(t, "(")
	if !strings.EqualFold(strings.TrimSpace(name), "Bash") {
		return nil
	}
	if !hasArgs {
		return []string{unrestricted}
	}
	cmd := strings.Join(strings.Fields(strings.ToLower(strings.TrimSuffix(rest, ")"))), " ")
	// 끝의 와일드카드(`:*`, `*`) 하나는 접두사 매칭이다. 떼어 낸 뒤에도 `*`가 남으면 앞·중간 와일드카드다.
	// `:*`는 단어 경계 뒤의 접두사이고, 공백 없이 붙은 `*`(`cur*`)는 단어 일부까지 매칭한다.
	prefix, wild := strings.CutSuffix(cmd, ":*")
	partialWord := false
	if !wild {
		prefix, wild = strings.CutSuffix(cmd, "*")
		partialWord = wild && prefix != "" && !strings.HasSuffix(prefix, " ")
	}
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return []string{unrestricted}
	}
	inner := strings.Contains(prefix, "*")
	fields := strings.Fields(prefix)
	first := filepath.Base(strings.TrimSuffix(fields[0], ":"))
	// 첫 단어에 `*`가 바로 붙으면(`Bash(cur*)`, `Bash(py*)`) 그 단어로 시작하는 명령 이름이 모두 매칭된다.
	partialFirst := partialWord && len(fields) == 1
	matches := func(names map[string]bool) bool {
		if names[first] {
			return true
		}
		if partialFirst {
			for n := range names {
				if strings.HasPrefix(n, first) {
					return true
				}
			}
		}
		return false
	}

	var reasons []string
	// git push가 되는 경우: git(또는 첫 단어 와일드카드) 뒤에 push가 들어 있음, 접두사가 "git push"의
	// 앞부분(`git:*`, `git pu*`), git 뒤가 와일드카드이거나 전역 옵션만 있음(`git -c:*`, `git -C x:*`),
	// git 뒤 중간 와일드카드(`git * main`).
	gitPush := ((first == "git" || strings.Contains(first, "*")) && strings.Contains(cmd, "push")) ||
		(wild && strings.HasPrefix("git push", prefix)) ||
		(first == "git" && (inner || (wild && (len(fields) == 1 || strings.HasPrefix(fields[1], "-")))))
	if gitPush {
		reasons = append(reasons, "git push를 허용할 수 있습니다")
	}
	if matches(workerToolNetwork) {
		reasons = append(reasons, "네트워크 명령을 허용합니다")
	}
	if matches(workerToolShells) {
		reasons = append(reasons, "셸·인터프리터로 임의 명령을 실행하게 합니다")
	}
	if inner {
		reasons = append(reasons, "패턴 앞이나 중간의 와일드카드로 의도보다 넓게 매칭됩니다")
	}
	return reasons
}

// judgedTools는 hook이 입력을 직접 판정하는 도구다. allowedTools로 통째로 허용하면 판정이 우회된다.
var judgedTools = map[string]bool{
	"Bash": true, "Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true,
}

func rejectBroadRoot(key, p string) error {
	clean := filepath.Clean(p)
	if clean == string(filepath.Separator) {
		return fmt.Errorf("%s에 파일시스템 루트를 쓸 수 없습니다: %q", key, p)
	}
	home, err := homeDir()
	if err != nil {
		return err
	}
	if clean == filepath.Clean(home) {
		return fmt.Errorf("%s에 홈 디렉토리 자체를 쓸 수 없습니다: %q", key, p)
	}
	return nil
}

// envAbsPath는 환경 변수로 받은 경로를 펼치고, 상대 경로면 오류를 돌려준다.
// 상대 경로는 hook을 실행하는 cwd에 따라 다른 곳을 가리키게 된다.
func envAbsPath(key, p string) (string, error) {
	expanded, err := expandPath(p)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("%s는 절대 경로나 ~/로 시작하는 경로여야 합니다: %q", key, p)
	}
	return expanded, nil
}

func absPath(key, p string) (string, error) {
	expanded, err := expandPath(p)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("%s는 절대 경로나 ~/로 시작하는 경로여야 합니다: %q", key, p)
	}
	return filepath.Clean(expanded), nil
}

func expandPath(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
}

func homeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("홈 디렉토리를 찾을 수 없습니다: %v", err)
	}
	return home, nil
}

// WorkerToolsRepo는 메인 저장소 경로에 적용할 허용 도구 규칙이다.
// CLI 필드는 claude만 둬 JSON decoder가 지원하지 않는 CLI 키를 거부한다.
type WorkerToolsRepo struct {
	Repo   string   `json:"repo"`
	Mode   string   `json:"mode,omitempty"`
	Claude []string `json:"claude"`
}

func validateWorkerToolsMode(key, mode string) error {
	if mode != "" && mode != "replace" && mode != "extend" {
		return fmt.Errorf("%s: 모르는 mode %q (replace 또는 extend)", key, mode)
	}
	return nil
}

// WorkerToolsPolicy는 심볼릭 링크가 해제된 메인 저장소 경로로 가장 긴 패턴 하나를 고른다.
// 같은 길이면 glob 없는 패턴, 그다음 설정에서 먼저 나온 항목을 쓴다. 저장소 규칙의 mode 기본값도 replace다.
func (c Config) WorkerToolsPolicy(repo string) (tools map[string][]string, mode, pattern string) {
	tools, mode = c.WorkerAllowedTools, c.WorkerAllowedToolsMode
	for _, rule := range c.WorkerAllowedToolsByRepo {
		matched, _ := filepath.Match(rule.Repo, repo)
		if matched && (pattern == "" || len(rule.Repo) > len(pattern) ||
			(len(rule.Repo) == len(pattern) && !hasRepoGlob(rule.Repo) && hasRepoGlob(pattern))) {
			tools, mode, pattern = map[string][]string{CLIClaude: rule.Claude}, rule.Mode, rule.Repo
		}
	}
	return
}

func hasRepoGlob(pattern string) bool {
	return strings.ContainsAny(pattern, "*?[\\")
}

// WorkerToolsKey는 선택된 규칙의 실제 설정 위치를 돌려준다.
func (c Config) WorkerToolsKey(cli, repo string) string {
	_, _, pattern := c.WorkerToolsPolicy(repo)
	for i, rule := range c.WorkerAllowedToolsByRepo {
		if rule.Repo == pattern {
			return fmt.Sprintf("workerAllowedToolsByRepo[%d].%s", i, cli)
		}
	}
	return "workerAllowedTools." + cli
}

// WorkerRepoPatternWarnings는 glob 이전의 완전한 경로 요소만 심볼릭 링크를 푼다.
// 패턴을 자동 변경하면 설정의 적용 범위가 달라지므로 안내만 한다.
func (c Config) WorkerRepoPatternWarnings() []string {
	var warnings []string
	for i, rule := range c.WorkerAllowedToolsByRepo {
		if w := repoPatternWarning(fmt.Sprintf("workerAllowedToolsByRepo[%d].repo", i), rule.Repo); w != "" {
			warnings = append(warnings, w)
		}
	}
	return warnings
}

// ReviewRepoPatternWarnings는 reviewSensitivePathsByRepo의 repo 패턴을 WorkerRepoPatternWarnings와 같은 방식으로 본다.
func (c Config) ReviewRepoPatternWarnings() []string {
	var warnings []string
	for i, rule := range c.ReviewSensitivePathsByRepo {
		if w := repoPatternWarning(fmt.Sprintf("reviewSensitivePathsByRepo[%d].repo", i), rule.Repo); w != "" {
			warnings = append(warnings, w)
		}
	}
	return warnings
}

func repoPatternWarning(key, pattern string) string {
	prefix := pattern
	if n := strings.IndexAny(prefix, "*?[\\"); n >= 0 {
		prefix = filepath.Dir(prefix[:n] + "_")
	}
	if resolved, err := filepath.EvalSymlinks(prefix); err == nil && resolved != prefix {
		return fmt.Sprintf("%s의 경로 %q는 심볼릭 링크 해제 시 %q입니다. 실제 경로로 패턴을 수정하세요(자동으로 함께 매칭하지 않습니다)", key, prefix, resolved)
	}
	return ""
}

// WorkerToolsCandidates는 저장소 조회 전 명령 형식 검사에만 쓰는 승인 후보의 합집합이다.
// 실행 승인은 반드시 실제 저장소의 WorkerToolsPolicy로 다시 검사해야 한다.
func (c Config) WorkerToolsCandidates(cli string) []string {
	out := append([]string{}, c.WorkerAllowedTools[cli]...)
	if cli == CLIClaude {
		for _, rule := range c.WorkerAllowedToolsByRepo {
			out = append(out, rule.Claude...)
		}
	}
	return out
}

// ValidateWtCleanDisposable은 설정 wtCleanDisposable을 검사한다. 빈 값, 경로 구분자, 잘못된 glob,
// 모든 항목에 맞는 패턴(*)은 받지 않는다(산출물·비밀 후보까지 다시 만들 수 있는 것으로 보게 됨).
func ValidateWtCleanDisposable(list []string) error {
	for _, p := range list {
		switch {
		case strings.TrimSpace(p) != p || p == "":
			return fmt.Errorf("wtCleanDisposable 항목이 비었거나 앞뒤 공백이 있습니다: %q", p)
		case strings.ContainsAny(p, "/\\"):
			return fmt.Errorf("wtCleanDisposable 항목은 경로가 아닌 이름이나 glob이어야 합니다: %q", p)
		case strings.Trim(p, "*") == "":
			return fmt.Errorf("wtCleanDisposable 항목 %q는 모든 항목에 맞아 쓸 수 없습니다(--discard-ignored를 쓰세요)", p)
		}
		if _, err := filepath.Match(p, "x"); err != nil {
			return fmt.Errorf("wtCleanDisposable 항목 %q의 glob이 잘못되었습니다: %w", p, err)
		}
	}
	return nil
}
