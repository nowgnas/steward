package worker

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/nowgnas/steward/internal/config"
)

// 프리셋 터미널 앱 경로. 프리셋 terminal(Terminal.app)은 macOS에 늘 있어 확인하지 않는다.
const (
	GhosttyApp = "/Applications/Ghostty.app"
)

// TerminalCustomName은 설정 terminal.command(사용자 템플릿)를 고른 경우의 표시 이름이다.
const TerminalCustomName = "command"

// TerminalChoice는 새 탭(창)을 열 터미널이다. Preset과 Command 중 하나만 채운다.
type TerminalChoice struct {
	// Name은 표시 이름이다(프리셋 이름이나 TerminalCustomName).
	Name    string
	Preset  string
	Command []string
}

// MacOnly는 macOS에서만 쓸 수 있는 프리셋(osascript·open)인지 본다. 사용자 템플릿은 OS를 가리지 않는다.
func (c TerminalChoice) MacOnly() bool { return c.Preset != "" }

// ChooseTerminal은 옵션 > 환경 변수 > 설정 기본값 > Terminal.app 순서로 고른다.
func ChooseTerminal(selected, env string, t config.Terminal, terminals map[string]config.Terminal, exists func(string) bool) (TerminalChoice, error) {
	if selected == "" {
		selected = env
	}
	if selected != "" {
		t = config.Terminal{Preset: selected}
	}
	name := t.Preset
	if name == "" && len(t.Command) == 0 {
		name = config.DefaultTerminalPreset
		t.Preset = name
	}
	if named, ok := terminals[name]; ok {
		t = named
	}
	if len(t.Command) > 0 {
		if name == "" {
			name = TerminalCustomName
		}
		return TerminalChoice{Name: name, Command: append([]string(nil), t.Command...)}, nil
	}
	if !config.IsTerminalPreset(t.Preset) {
		return TerminalChoice{}, fmt.Errorf("%w: 정의되지 않은 터미널: %q (steward terminal list로 확인하세요)", ErrStartUnsupported, name)
	}
	if t.Preset == config.TerminalPresetGhostty && !exists(GhosttyApp) {
		return TerminalChoice{}, fmt.Errorf("터미널 앱이 없습니다: %s (설정 terminal이나 --terminal로 다른 터미널을 고르세요)", GhosttyApp)
	}
	return TerminalChoice{Name: name, Preset: t.Preset}, nil
}

// TerminalLauncher는 새 탭(창)에서 dir을 작업 폴더로 셸 명령 cmd를 실행하는 명령이다. name은 탭 제목이다.
//
//   - terminal(Terminal.app): AppleScript `do script`로 새 창에서 `cd <dir> && /bin/zsh -lic <cmd>`
//   - ghostty: `open -na Ghostty.app --args ... -e /bin/zsh -lic <cmd>`
//   - 사용자 템플릿: 각 인자의 {dir}·{command}·{title}을 한 번에 바꾼다(값 안의 자리표시자는 다시 바꾸지 않음).
//     셸을 거치지 않으므로 {command}를 셸로 넘기는 것은 템플릿이 정한다(예: "/bin/zsh", "-lic", "{command}").
func TerminalLauncher(c TerminalChoice, name, dir, cmd string) []string {
	if len(c.Command) > 0 {
		r := strings.NewReplacer(config.TerminalPlaceholderDir, dir, config.TerminalPlaceholderCommand, cmd,
			config.TerminalPlaceholderTitle, name, config.TerminalPlaceholderCmd, cmd)
		out := make([]string, len(c.Command))
		for i, a := range c.Command {
			out[i] = r.Replace(a)
		}
		return out
	}
	switch c.Preset {
	case config.TerminalPresetGhostty:
		return []string{"open", "-na", GhosttyApp, "--args", "--title=" + name, "--working-directory=" + dir, "-e", "/bin/zsh", "-lic", cmd}
	}
	shell := "cd " + ShellQuote(dir) + " && /bin/zsh -lic " + ShellQuote(cmd)
	script := "tell application \"Terminal\"\n" +
		"  activate\n" +
		"  set t to do script " + appleQuote(shell) + "\n" +
		"  set custom title of t to " + appleQuote(name) + "\n" +
		"end tell"
	return []string{"osascript", "-e", script}
}

// ResolveLauncher는 launcher의 실행 파일을 절대 경로로 바꾼다. 이름이면 PATH에서 찾고, 절대 경로면 그대로 쓴다.
// 어느 쪽이든 관리 세션·워커가 쓸 수 있는 곳(untrusted) 안의 실행 파일이면 거부한다(심어 둔 가짜 터미널 차단).
func ResolveLauncher(launcher, untrusted []string, lookPath func(string) (string, error)) ([]string, error) {
	if len(launcher) == 0 || launcher[0] == "" {
		return nil, errors.New("터미널 명령이 비어 있습니다")
	}
	name := launcher[0]
	if filepath.IsAbs(name) {
		lookPath = func(string) (string, error) { return name, nil }
	} else if strings.ContainsRune(name, filepath.Separator) {
		return nil, fmt.Errorf("터미널 명령은 실행 파일 이름이거나 절대 경로여야 합니다: %s", name)
	}
	exe, err := ResolveCommand(name, untrusted, lookPath)
	if err != nil {
		return nil, err
	}
	out := append([]string(nil), launcher...)
	out[0] = exe
	return out, nil
}
