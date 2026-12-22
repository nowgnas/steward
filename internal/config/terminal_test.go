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
		`{"terminal": "iterm"}`:                                              "모르는 프리셋",
		`{"terminal": "Ghostty"}`:                                            "모르는 프리셋",
		`{"terminal": 3}`:                                                    "terminal은",
		`{"terminal": ["kitty", "{command}"]}`:                               "terminal은",
		`{"terminal": {"command": []}}`:                                      "비어 있습니다",
		`{"terminal": {"command": ["kitty"]}}`:                               "{command}",
		`{"terminal": {"command": ["kitty", "{dir}"]}}`:                      "{command}",
		`{"terminal": {"command": ["kitty", "{cmd}", "{command}"]}}`:         "모르는 자리표시자",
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
