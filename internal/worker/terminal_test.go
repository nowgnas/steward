package worker

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/config"
)

func TestNamedTerminalPrecedence(t *testing.T) {
	terminals := map[string]config.Terminal{
		"mine": {Command: []string{"my-terminal", "{dir}", "{cmd}"}},
		"gh":   {Preset: "ghostty"},
		"rex":  {Command: []string{"custom-terminal", "{command}"}},
	}
	for _, tc := range []struct {
		flag, env string
		cfg       config.Terminal
		want      string
	}{
		{"", "", config.Terminal{}, "terminal"},
		{"", "", config.Terminal{Preset: "mine"}, "mine"},
		{"", "gh", config.Terminal{Preset: "mine"}, "gh"},
		{"mine", "gh", config.Terminal{Preset: "terminal"}, "mine"},
		{"mine", "missing", config.Terminal{}, "mine"},
		{"rex", "", config.Terminal{}, "rex"},
		{"", "rex", config.Terminal{}, "rex"},
		{"", "", config.Terminal{Preset: "rex"}, "rex"},
	} {
		got, err := ChooseTerminal(tc.flag, tc.env, tc.cfg, terminals, func(string) bool { return true })
		if err != nil || got.Name != tc.want {
			t.Fatalf("%+v: got %+v, %v", tc, got, err)
		}
		if tc.want == "gh" && got.Preset != "ghostty" {
			t.Fatalf("프리셋 이름 해석: %+v", got)
		}
		if tc.want == "mine" {
			got := TerminalLauncher(got, "title", "/some dir", "echo {dir}")
			if !reflect.DeepEqual(got, []string{"my-terminal", "/some dir", "echo {dir}"}) {
				t.Fatalf("템플릿 치환: %q", got)
			}
		}
	}
	for _, tc := range []struct{ flag, env, cfg string }{
		{"missing", "mine", "terminal"},
		{"", "missing", "mine"},
		{"", "", "missing"},
	} {
		if _, err := ChooseTerminal(tc.flag, tc.env, config.Terminal{Preset: tc.cfg}, terminals, func(string) bool { return true }); err == nil || !strings.Contains(err.Error(), "정의되지 않은 터미널") {
			t.Fatalf("%+v: fallback 없이 오류여야 함: %v", tc, err)
		}
	}
}

func TestRemovedTerminalWithoutTemplate(t *testing.T) {
	for _, tc := range []struct{ flag, env, cfg string }{
		{"rex", "terminal", "terminal"},
		{"", "rex", "terminal"},
		{"", "", "rex"},
	} {
		if _, err := ChooseTerminal(tc.flag, tc.env, config.Terminal{Preset: tc.cfg}, nil, func(string) bool { return true }); err == nil || !strings.Contains(err.Error(), "정의되지 않은 터미널") {
			t.Fatalf("%+v: 제거된 프리셋은 템플릿 없이 쓸 수 없음: %v", tc, err)
		}
	}
}
