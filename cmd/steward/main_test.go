package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/hook"
)

// isolate는 사용자 설정·상태 폴더를 읽지 않도록 환경을 임시 경로로 돌린다.
func isolate(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("STEWARD_CONFIG", filepath.Join(home, "none.json"))
	t.Setenv("STEWARD_STATE_DIR", filepath.Join(home, "state"))
}

func runApp(stdin string, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr}
	code := a.run(args)
	return code, stdout.String(), stderr.String()
}

func TestExitCodes(t *testing.T) {
	isolate(t)
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"version", []string{"version"}, exitOK},
		{"help", []string{"help"}, exitOK},
		{"route", []string{"route", "--task", "impl"}, exitOK},
		{"route review agy", []string{"route", "--task", "review", "--impl", "agy"}, exitOK},
		{"route table", []string{"route", "--table", "--markdown"}, exitOK},
		{"인자 없음", nil, exitUsage},
		{"모르는 명령", []string{"deploy"}, exitUsage},
		{"모르는 task", []string{"route", "--task", "deploy"}, exitUsage},
		{"모르는 impl", []string{"route", "--task", "review", "--impl", "gemini"}, exitUsage},
		{"impl에 --impl", []string{"route", "--task", "impl", "--impl", "codex"}, exitUsage},
		{"fix에 --impl", []string{"route", "--task", "fix", "--impl", "claude"}, exitUsage},
		{"read에 --impl", []string{"route", "--task", "read", "--impl", "agy"}, exitUsage},
		{"모르는 옵션", []string{"route", "--bogus"}, exitUsage},
		{"wt 잘못된 slug", []string{"wt", "create", "Bad_Slug"}, exitUsage},
		{"hook 하위 명령 없음", []string{"hook"}, exitUsage},
		{"git 저장소 아님", []string{"wt", "list", "--repo", t.TempDir()}, exitError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runApp("", tc.args...)
			if code != tc.want {
				t.Fatalf("종료 코드 = %d, want %d (stderr=%q)", code, tc.want, stderr)
			}
		})
	}
}

func TestRouteReviewImplAgy(t *testing.T) {
	isolate(t)
	code, out, _ := runApp("", "route", "--task", "review", "--impl", "agy", "--json")
	want := `{"task":"review","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6-sol"}]}` + "\n"
	if code != exitOK || out != want {
		t.Fatalf("code=%d out=%q, want %q", code, out, want)
	}
}

func TestHookDenyExitsZero(t *testing.T) {
	isolate(t)
	code, out, _ := runApp(`{"tool_name":"Edit","tool_input":{"file_path":"/tmp/x.go"}}`, "hook", "pre-tool-use")
	if code != exitOK {
		t.Fatalf("hook은 차단해도 종료 코드 0이어야 함: %d", code)
	}
	if out != hook.DenyOutput {
		t.Fatalf("차단 JSON이 아님: %q", out)
	}

	code, out, _ = runApp(`{"tool_name":"Bash","tool_input":{"command":"git status"}}`, "hook", "pre-tool-use")
	if code != exitOK || out != "" {
		t.Fatalf("허용은 출력 없이 0이어야 함: code=%d out=%q", code, out)
	}

	code, out, _ = runApp(`not json`, "hook", "pre-tool-use")
	if code != exitOK || out != hook.DenyOutput {
		t.Fatalf("깨진 입력도 0 종료 + 차단이어야 함: code=%d out=%q", code, out)
	}
}

func TestHookRelativeStateDirDenies(t *testing.T) {
	isolate(t)
	t.Setenv("STEWARD_STATE_DIR", "rel")
	code, out, _ := runApp(`{"tool_name":"Read","tool_input":{"file_path":"/x"}}`, "hook", "pre-tool-use")
	if code != exitOK || out != hook.DenyOutput {
		t.Fatalf("상대 경로 STEWARD_STATE_DIR이면 0 종료 + 차단이어야 함: code=%d out=%q", code, out)
	}
}
