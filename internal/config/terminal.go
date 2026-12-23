package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// 터미널 프리셋 이름. 설정 terminal과 환경 변수 STEWARD_TERMINAL이 받는 값이다.
const (
	TerminalPresetApp     = "terminal" // macOS 기본 Terminal.app(기본값)
	TerminalPresetGhostty = "ghostty"  // Ghostty
)

// DefaultTerminalPreset은 설정 terminal이 없을 때 쓰는 프리셋이다.
const DefaultTerminalPreset = TerminalPresetApp

// TerminalPresets는 알려진 프리셋 이름이다(안내·검사용, 이 순서로 보여 준다).
func TerminalPresets() []string {
	return []string{TerminalPresetApp, TerminalPresetGhostty}
}

// IsTerminalPreset은 name이 알려진 프리셋인지 본다.
func IsTerminalPreset(name string) bool {
	for _, p := range TerminalPresets() {
		if p == name {
			return true
		}
	}
	return false
}

// 터미널 명령 템플릿의 자리표시자.
const (
	TerminalPlaceholderDir     = "{dir}"     // 작업 폴더(worktree·저장소)
	TerminalPlaceholderCmd     = "{cmd}"     // {command}의 짧은 이름
	TerminalPlaceholderCommand = "{command}" // 새 탭에서 실행할 셸 명령 한 줄
	TerminalPlaceholderTitle   = "{title}"   // 탭·창 제목
)

// Terminal은 worker start --mode terminal과 steward-open이 새 탭(창)을 여는 방법이다.
// JSON으로는 프리셋 이름 문자열(내장 프리셋 또는 terminals의 이름)이나 명령 템플릿 {"command": [...]}를 받는다.
// 둘 다 비면 기본 프리셋이다.
type Terminal struct {
	// Preset은 프리셋 이름이다.
	Preset string
	// Command는 사용자 명령 템플릿이다. 각 인자 안의 {dir}·{command}·{title}을 값으로 바꿔 셸 없이 실행한다.
	Command []string
}

// IsZero는 설정이 비었는지(기본값을 쓰는지) 본다.
func (t Terminal) IsZero() bool { return t.Preset == "" && len(t.Command) == 0 }

// UnmarshalJSON은 문자열(프리셋)이나 {"command": [...]} 객체를 받는다. 객체의 모르는 키는 오류다.
func (t *Terminal) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if bytes.Equal(b, []byte("null")) {
		*t = Terminal{}
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*t = Terminal{Preset: s}
		return nil
	}
	var obj struct {
		Command []string `json:"command"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&obj); err != nil {
		return fmt.Errorf("terminal은 프리셋 이름 문자열이나 {\"command\": [...]} 객체여야 합니다: %w", err)
	}
	*t = Terminal{Command: obj.Command}
	return nil
}

// MarshalJSON은 UnmarshalJSON이 다시 읽을 수 있는 형태로 쓴다.
func (t Terminal) MarshalJSON() ([]byte, error) {
	if len(t.Command) > 0 {
		return json.Marshal(struct {
			Command []string `json:"command"`
		}{t.Command})
	}
	return json.Marshal(t.Preset)
}

// terminalPlaceholder는 템플릿 안의 {이름} 모양이다. 모르는 이름은 오타로 보고 설정 오류로 둔다.
var terminalPlaceholder = regexp.MustCompile(`\{[A-Za-z_][A-Za-z0-9_]*\}`)

// validate는 terminal 설정 형식을 확인한다.
func (t Terminal) validate() error {
	if t.Preset != "" && len(t.Command) > 0 {
		return errors.New("terminal에는 프리셋 이름과 command 중 하나만 적어야 합니다")
	}
	if t.Preset != "" {
		return nil
	}
	if t.Command == nil {
		return nil
	}
	if len(t.Command) == 0 {
		return errors.New("terminal.command가 비어 있습니다(기본값을 쓰려면 키를 빼세요)")
	}
	name := t.Command[0]
	switch {
	case name == "" || name == "." || name == "..":
		return fmt.Errorf("terminal.command[0]이 실행 파일이 아닙니다: %q", name)
	case strings.HasPrefix(name, "-"):
		return fmt.Errorf("terminal.command[0]은 '-'로 시작할 수 없습니다: %q", name)
	case strings.Contains(name, "{"):
		return fmt.Errorf("terminal.command[0]에는 자리표시자를 쓸 수 없습니다: %q", name)
	case strings.ContainsRune(name, filepath.Separator) && !filepath.IsAbs(name):
		return fmt.Errorf("terminal.command[0]은 실행 파일 이름이거나 절대 경로여야 합니다: %q", name)
	}
	hasCommand := false
	for i, a := range t.Command {
		if strings.ContainsAny(a, "\x00\n\r") {
			return fmt.Errorf("terminal.command[%d]에 줄바꿈·NUL이 있습니다", i)
		}
		for _, ph := range terminalPlaceholder.FindAllString(a, -1) {
			switch ph {
			case TerminalPlaceholderDir, TerminalPlaceholderTitle:
			case TerminalPlaceholderCommand, TerminalPlaceholderCmd:
				hasCommand = true
			default:
				return fmt.Errorf("terminal.command[%d]에 모르는 자리표시자 %s가 있습니다(가능한 값: {dir}, {command}, {cmd}, {title})", i, ph)
			}
		}
	}
	if !hasCommand {
		return errors.New("terminal.command에 실행할 명령 자리표시자 {command}가 없습니다")
	}
	return nil
}

// validateTerminals는 이름별 정의와 기본 터미널 참조를 확인한다.
func (c Config) validateTerminals() error {
	for name, t := range c.Terminals {
		if strings.TrimSpace(name) != name || name == "" || strings.ContainsAny(name, " \t\n\r\x00") || IsTerminalPreset(name) {
			return fmt.Errorf("terminals: 사용할 수 없는 이름 %q", name)
		}
		if err := t.validate(); err != nil {
			return fmt.Errorf("terminals[%q]: %w", name, err)
		}
		if t.IsZero() || (t.Preset != "" && !IsTerminalPreset(t.Preset)) {
			return fmt.Errorf("terminals[%q]: 프리셋 이름(%s) 또는 명령 템플릿이 필요합니다", name, strings.Join(TerminalPresets(), ", "))
		}
	}
	if err := c.Terminal.validate(); err != nil {
		return err
	}
	name := c.Terminal.Preset
	if name != "" && !IsTerminalPreset(name) && !legacyTerminal(name) {
		if _, ok := c.Terminals[name]; !ok {
			return fmt.Errorf("정의되지 않은 터미널: %q", name)
		}
	}
	return nil
}

// legacyTerminal은 제거된 프리셋의 이전 설정 안내에만 쓴다.
func legacyTerminal(name string) bool { return name == "rex" }

// TerminalWarning은 다른 명령을 막지 않고 제거된 프리셋의 설정 이전을 안내한다.
func (c Config) TerminalWarning(env string) string {
	for _, name := range []string{c.Terminal.Preset, env} {
		if legacyTerminal(name) {
			if _, ok := c.Terminals[name]; !ok {
				return fmt.Sprintf("이전 터미널 %q 프리셋은 제거되었습니다. 사용하려면 terminals에 같은 이름의 명령 템플릿 {\"command\": [...]}을 정의하세요", name)
			}
		}
	}
	return ""
}
