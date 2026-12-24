package harness

import (
	"reflect"
	"strings"
	"testing"
)

var testSpec = Spec{
	"worker": {NeedsSub: true, Subs: map[string]Command{
		"add":    {Flags: []string{"cli", "json"}},
		"update": {Flags: []string{"status", "json"}},
		"list":   {Flags: []string{"json"}},
	}},
	"route":   {Flags: []string{"task", "live", "json"}, Subs: map[string]Command{"report": {Flags: []string{"cli", "status"}}}},
	"status":  {Flags: []string{"compact", "json", "w"}},
	"review":  {NeedsSub: true, Subs: map[string]Command{"format": {Flags: []string{"slug", "file"}}}},
	"git":     {PassThrough: true},
	"version": {},
}

var testKeys = map[string]bool{"maxWorkers": true, "models": true, "workerAllowedTools": true}

func kinds(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		s := f.Kind + "@" + string(rune('0'+f.Line))
		if f.Command != "" {
			s += " " + f.Command
		}
		if f.Flag != "" {
			s += " " + f.Flag
		}
		if f.Key != "" {
			s += " " + f.Key
		}
		out = append(out, s)
	}
	return out
}

func TestCheckDocClean(t *testing.T) {
	doc := strings.Join([]string{
		"# 규칙",
		"- `steward worker add <slug> --cli <cli> [--json]`로 기록하고 `steward worker add|update|list`를 쓴다.",
		"- `steward route --task <fix|impl> --live`, `steward route report --cli claude --status limited`.",
		"- `steward status [--compact|--json]`, `steward status -w`, `steward version`, `steward --version`.",
		"- `cat review.md | steward review format --slug x`, `steward git -C repo log --oneline -5`.",
		"- `steward`, `steward <명령>`, `steward worker <sub>`, `~/.config/steward/`, `steward-open`.",
		"- steward is prose here and steward foo is not code.",
		"- 설정 `maxWorkers`, 설정 `workerAllowedTools.claude`, 전역 설정의 `core.excludesFile`, 저장소 설정의 `pretty.x`.",
		"- 설정 `.claude/**`는 경로라 보지 않음. 재설정 `foo`도 보지 않음.",
		"```",
		"$ STEWARD_STATE_DIR=/tmp steward worker list --json",
		"  manager  steward    claude  85%",
		"steward route --task fix && steward status --compact",
		"```",
	}, "\n")
	if got := CheckDoc("a.md", []byte(doc), testSpec, testKeys); len(got) != 0 {
		t.Fatalf("정상 문서 경고: %v", kinds(got))
	}
}

func TestCheckDocFindings(t *testing.T) {
	doc := strings.Join([]string{
		"`steward worker spawn x` and `steward deploy`",
		"`steward worker add x --cli c --force --force`",
		"`steward worker add|spawn`",
		"```sh",
		"steward status --compact --verbose | steward route --dry",
		"```",
		"설정 `maxWorkerz`를 바꾼다. `steward --debug`",
		"`steward route report --cli c --reset now`",
	}, "\n")
	got := kinds(CheckDoc("a.md", []byte(doc), testSpec, testKeys))
	want := []string{
		"unknown_command@1 steward worker spawn",
		"unknown_command@1 steward deploy",
		"unknown_flag@2 steward worker add --force",
		"unknown_command@3 steward worker spawn",
		"unknown_flag@5 steward status --verbose",
		"unknown_flag@5 steward route --dry",
		"unknown_flag@7 steward --debug",
		"unknown_config_ref@7 maxWorkerz",
		"unknown_flag@8 steward route report --reset",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("결과\n got %q\nwant %q", got, want)
	}
	// 코드 블록 밖 일반 글의 steward는 보지 않는다(백틱 구간만).
	if got := CheckDoc("a.md", []byte("run steward worker spawn now\n"), testSpec, nil); len(got) != 0 {
		t.Fatalf("일반 글 = %v", kinds(got))
	}
	// configKeys가 nil이면 설정 키 문장은 보지 않는다.
	if got := CheckDoc("a.md", []byte("설정 `nope`\n"), testSpec, nil); len(got) != 0 {
		t.Fatalf("키 없이 = %v", kinds(got))
	}
}

func TestCheckConfig(t *testing.T) {
	cfg := "{\n  \"maxWorkers\": 3,\n  \"modles\": {\"cursor\": \"x\", \"nested\": {\"maxWorkerz\": 1}},\n\n  \"extra\": []\n}\n"
	got := kinds(CheckConfig("c.json", []byte(cfg), testKeys))
	want := []string{"unknown_config_key@3 modles", "unknown_config_key@5 extra"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("결과 %q", got)
	}
	if got := CheckConfig("c.json", []byte(`{"maxWorkers": 2}`), testKeys); len(got) != 0 {
		t.Fatalf("정상 = %v", kinds(got))
	}
	for _, bad := range []string{"[1]", "{\n\"a\": ,}", ""} {
		got := CheckConfig("c.json", []byte(bad), testKeys)
		if len(got) != 1 || got[0].Kind != KindInvalidConfig {
			t.Fatalf("%q = %v", bad, kinds(got))
		}
	}
	if got := CheckConfig("c.json", []byte("{\n\"a\": ,}"), testKeys); got[0].Line != 2 {
		t.Fatalf("문법 오류 줄 = %d", got[0].Line)
	}
}

func TestConfigKeys(t *testing.T) {
	type cfg struct {
		A int    `json:"alpha,omitempty"`
		B string `json:"-"`
		C bool
		d int
	}
	got := ConfigKeys(reflect.TypeOf(&cfg{}))
	if !reflect.DeepEqual(got, map[string]bool{"alpha": true, "C": true}) {
		t.Fatalf("키 = %v", got)
	}
}
