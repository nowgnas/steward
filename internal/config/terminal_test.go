package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestTerminalSettings는 설정 terminal의 프리셋·명령 템플릿 형식 검증을 확인한다.
func TestTerminalSettings(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)

	writeConfig(t, `{}`)
	cfg, err := Load()
	if err != nil || !cfg.Terminal.IsZero() {
		t.Fatalf("기본값: %+v %v", cfg.Terminal, err)
	}
	for _, p := range TerminalPresets() {
		writeConfig(t, `{"terminal": "`+p+`"}`)
		cfg, err := Load()
		if err != nil || cfg.Terminal.Preset != p || cfg.Terminal.Command != nil {
			t.Errorf("프리셋 %s: %+v %v", p, cfg.Terminal, err)
		}
	}
	writeConfig(t, `{"terminal": {"command": ["/usr/local/bin/wezterm", "start", "--cwd", "{dir}", "--class={title}", "--", "/bin/zsh", "-lic", "{command}"]}}`)
	cfg, err = Load()
	if err != nil || len(cfg.Terminal.Command) != 9 || cfg.Terminal.Preset != "" {
		t.Fatalf("템플릿: %+v %v", cfg.Terminal, err)
	}
	writeConfig(t, `{"terminal": {"command": ["kitty", "sh", "-c", "cd {dir} && {command}"]}}`)
	if _, err := Load(); err != nil {
		t.Errorf("한 인자 안의 여러 자리표시자: %v", err)
	}

	bad := map[string]string{
		`{"terminal": "iterm"}`:                                              "정의되지 않은 터미널",
		`{"terminal": "Ghostty"}`:                                            "정의되지 않은 터미널",
		`{"terminal": 3}`:                                                    "terminal은",
		`{"terminal": ["kitty", "{command}"]}`:                               "terminal은",
		`{"terminal": {"command": []}}`:                                      "비어 있습니다",
		`{"terminal": {"command": ["kitty"]}}`:                               "{command}",
		`{"terminal": {"command": ["kitty", "{dir}"]}}`:                      "{command}",
		`{"terminal": {"command": ["kitty", "{unknown}", "{command}"]}}`:     "모르는 자리표시자",
		`{"terminal": {"command": ["", "{command}"]}}`:                       "실행 파일",
		`{"terminal": {"command": ["-e", "{command}"]}}`:                     "'-'",
		`{"terminal": {"command": ["{command}"]}}`:                           "자리표시자를 쓸 수 없습니다",
		`{"terminal": {"command": ["bin/kitty", "{command}"]}}`:              "절대 경로",
		`{"terminal": {"command": ["kitty", "a\nb", "{command}"]}}`:          "줄바꿈",
		`{"terminal": {"command": ["kitty", "{command}"], "preset": "rex"}}`: "terminal은",
	}
	for body, want := range bad {
		writeConfig(t, body)
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: 오류에 %q가 있어야 함: %v", body, want, err)
		}
	}
}

// TestTerminalJSONRoundTrip은 MarshalJSON 결과를 UnmarshalJSON이 같은 값으로 다시 읽는지 본다.
func TestTerminalJSONRoundTrip(t *testing.T) {
	for _, in := range []Terminal{{}, {Preset: "rex"}, {Command: []string{"kitty", "{command}"}}} {
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out Terminal
		if err := json.Unmarshal(data, &out); err != nil || !reflect.DeepEqual(in, out) {
			t.Errorf("%+v → %s → %+v (%v)", in, data, out, err)
		}
	}
	var null Terminal
	if err := json.Unmarshal([]byte("null"), &null); err != nil || !null.IsZero() {
		t.Errorf("null: %+v %v", null, err)
	}
}

func TestNamedTerminals(t *testing.T) {
	setEnv(t, t.TempDir())
	writeConfig(t, `{"terminal":"mine","terminals":{"mine":{"command":["my-terminal","{dir}","{cmd}"]},"gh":"ghostty"}}`)
	cfg, err := Load()
	if err != nil || cfg.Terminal.Preset != "mine" || cfg.Terminals["gh"].Preset != "ghostty" {
		t.Fatalf("이름 설정: %+v, %v", cfg, err)
	}
	for _, body := range []string{
		`{"terminals":{"mine":"missing"}}`,
		`{"terminals":{"mine":"mine"}}`,
		`{"terminals":{"mine":null}}`,
		`{"terminals":{"mine":{"command":["my-terminal","{typo}"]}}}`,
		`{"terminals":{"terminal":"ghostty"}}`,
		`{"terminals":{"":"terminal"}}`,
	} {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("잘못된 terminals를 허용함: %s", body)
		}
	}
}

func TestRemovedTerminalWarning(t *testing.T) {
	setEnv(t, t.TempDir())
	for _, body := range []string{`{"terminal":"rex"}`, `{}`} {
		writeConfig(t, body)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		env := ""
		if cfg.Terminal.IsZero() {
			env = "rex"
		}
		if warning := cfg.TerminalWarning(env); !strings.Contains(warning, "terminals") || !strings.Contains(warning, "command") {
			t.Fatalf("이전 설정 안내 누락: %q", warning)
		}
	}
	writeConfig(t, `{"terminal":"rex","terminals":{"rex":{"command":["my-terminal","{cmd}"]}}}`)
	cfg, err := Load()
	if err != nil || cfg.TerminalWarning("rex") != "" {
		t.Fatalf("직접 정의하면 경고 없음: %v %q", err, cfg.TerminalWarning("rex"))
	}
}
