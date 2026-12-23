package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// runTerminalApp은 steward terminal launcher를 OS·앱 설치 여부·PATH 검색을 고정한 채 실행한다.
func runTerminalApp(goos string, exists func(string) bool, look func(string) (string, error), args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, goos: goos, appExists: exists, lookPath: look}
	code := a.run(append([]string{"terminal", "launcher"}, args...))
	return code, stdout.String(), stderr.String()
}

func splitNUL(s string) []string {
	if !strings.HasSuffix(s, "\x00") {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\x00"), "\x00")
}

func TestTerminalNamesAndList(t *testing.T) {
	isolate(t)
	t.Setenv("STEWARD_TERMINAL", "")
	writeTestConfig(t, `{"terminal":"mine","terminals":{"mine":{"command":["my-terminal","{dir}","{cmd}"]},"gh":"ghostty"}}`)
	look := func(name string) (string, error) { return "/usr/bin/" + name, nil }
	for _, tc := range []struct{ env, flag, executable string }{
		{"", "", "/usr/bin/my-terminal"},
		{"gh", "", "/usr/bin/open"},
		{"gh", "mine", "/usr/bin/my-terminal"},
	} {
		t.Setenv("STEWARD_TERMINAL", tc.env)
		args := []string{"--dir", "/repo", "--", "echo hello"}
		if tc.flag != "" {
			args = append([]string{"--terminal", tc.flag}, args...)
		}
		code, out, stderr := runTerminalApp("darwin", func(string) bool { return true }, look, args...)
		argv := splitNUL(out)
		if code != exitOK || len(argv) == 0 || argv[0] != tc.executable {
			t.Fatalf("%+v: code=%d out=%q stderr=%q", tc, code, out, stderr)
		}
	}
	code, out, stderr := runApp("", "terminal", "list")
	if code != exitOK || !strings.Contains(out, "설정 기본값: mine") || !strings.Contains(out, "환경 변수 기본값: gh") || !strings.Contains(out, "terminal (내장 프리셋)") || !strings.Contains(out, "ghostty (내장 프리셋)") || !strings.Contains(out, "gh (ghostty)") || !strings.Contains(out, "mine (command)") {
		t.Fatalf("목록: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, stderr := runTerminalApp("darwin", func(string) bool { return true }, look, "--terminal", "missing", "--dir", "/repo", "--", "x"); code != exitUsage || out != "" || !strings.Contains(stderr, "정의되지 않은 터미널") {
		t.Fatalf("모르는 이름: code=%d out=%q stderr=%q", code, out, stderr)
	}
}

func TestRemovedTerminalDoesNotBlockStatus(t *testing.T) {
	isolate(t)
	for _, tc := range []struct{ body, env string }{
		{`{"terminal":"rex"}`, ""},
		{`{}`, "rex"},
	} {
		writeTestConfig(t, tc.body)
		t.Setenv("STEWARD_TERMINAL", tc.env)
		code, out, stderr := runApp("", "status", "--json")
		if code != exitOK || !strings.HasPrefix(out, "{") || !strings.Contains(stderr, "경고") || !strings.Contains(stderr, "terminals") {
			t.Fatalf("status: code=%d out=%q stderr=%q", code, out, stderr)
		}
		code, out, stderr = runTerminalApp("darwin", func(string) bool { return true }, nil, "--dir", "/repo", "--", "x")
		if code != exitUsage || out != "" || !strings.Contains(stderr, "정의되지 않은 터미널") || !strings.Contains(stderr, "경고") {
			t.Fatalf("이전 프리셋 실행: code=%d out=%q stderr=%q", code, out, stderr)
		}
	}
}

func TestRemovedTerminalWarningSkipsHookAndVersion(t *testing.T) {
	isolate(t)
	for _, tc := range []struct{ body, env string }{
		{`{"terminal":"rex"}`, ""},
		{`{}`, "rex"},
	} {
		writeTestConfig(t, tc.body)
		t.Setenv("STEWARD_TERMINAL", tc.env)
		for _, args := range [][]string{
			{"hook", "pre-tool-use"},
			{"hook", "session-touch"},
			{"version"},
			{"--version"},
		} {
			code, out, stderr := runApp(`{"tool_name":"Read","tool_input":{"file_path":"/x"}}`, args...)
			if code != exitOK || stderr != "" {
				t.Fatalf("%q: code=%d out=%q stderr=%q", args, code, out, stderr)
			}
		}
	}
}

func TestTerminalListUndefinedDefault(t *testing.T) {
	isolate(t)
	t.Setenv("STEWARD_TERMINAL", "")
	for _, tc := range []struct{ body, want string }{
		{`{"terminal":"rex"}`, "rex (정의되지 않음)"},
		{`{"terminal":"rex","terminals":{"rex":{"command":["my-terminal","{cmd}"]}}}`, "rex"},
		{`{"terminal":{"command":["my-terminal","{cmd}"]}}`, "command"},
		{`{}`, "terminal"},
	} {
		writeTestConfig(t, tc.body)
		code, out, stderr := runApp("", "terminal", "list")
		if code != exitOK || !strings.HasPrefix(out, "설정 기본값: "+tc.want+"\n") {
			t.Fatalf("%s: code=%d out=%q stderr=%q", tc.body, code, out, stderr)
		}
	}
}

func TestEmptyTerminalFlagRejectsFallback(t *testing.T) {
	isolate(t)
	writeTestConfig(t, `{"terminal":"mine","terminals":{"mine":{"command":["my-terminal","{cmd}"]}}}`)
	t.Setenv("STEWARD_TERMINAL", "mine")
	for _, flag := range [][]string{{"--terminal="}, {"--terminal", ""}} {
		for _, args := range [][]string{
			append([]string{"worker", "start", "x", "--prompt-file", "x/task.md", "--mode", "terminal"}, flag...),
			append(append([]string{"terminal", "launcher"}, flag...), "--dir", "/repo", "--", "x"),
		} {
			code, out, stderr := runApp("", args...)
			if code != exitUsage || out != "" || !strings.Contains(stderr, "--terminal에 이름이 필요합니다") {
				t.Fatalf("%q: code=%d out=%q stderr=%q", args, code, out, stderr)
			}
		}
	}
}

// TestTerminalLauncherCommand는 terminal launcher가 설정 terminal(프리셋·템플릿·STEWARD_TERMINAL)로 조립한
// 명령을 인자마다 NUL로 끝내 출력하고, 실행 파일을 PATH에서 찾아 절대 경로로 바꾸는지 확인한다.
func TestTerminalLauncherCommand(t *testing.T) {
	isolate(t)
	t.Setenv("STEWARD_TERMINAL", "")
	sysBin := t.TempDir()
	look := func(name string) (string, error) { return filepath.Join(sysBin, name), nil }
	all := func(string) bool { return true }
	cmd := `claude --settings '/h/s.json'`

	// 기본값: Terminal.app(macOS).
	code, out, stderr := runTerminalApp("darwin", all, look, "--title", "steward:app", "--dir", "/w/app", "--", cmd)
	got := splitNUL(out)
	if code != exitOK || len(got) != 3 || got[0] != filepath.Join(sysBin, "osascript") ||
		!strings.Contains(got[2], `tell application "Terminal"`) || !strings.Contains(got[2], `set custom title of t to "steward:app"`) {
		t.Fatalf("기본값: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// 프리셋은 macOS 밖에서 거부한다.
	if code, _, stderr := runTerminalApp("linux", all, look, "--dir", "/w", "--", "x"); code != exitError || !strings.Contains(stderr, "macOS에서만") {
		t.Fatalf("linux 프리셋: code=%d stderr=%q", code, stderr)
	}

	// 설정 템플릿은 OS를 가리지 않는다. STEWARD_TERMINAL(프리셋)은 설정보다 우선한다.
	writeTestConfig(t, `{"terminal": {"command": ["kitty", "--directory={dir}", "--title", "{title}", "/bin/zsh", "-lic", "{command}"]}}`)
	code, out, stderr = runTerminalApp("linux", all, look, "--title", "steward-status", "--dir", "/w/a b", "--", "steward status --watch")
	want := []string{filepath.Join(sysBin, "kitty"), "--directory=/w/a b", "--title", "steward-status", "/bin/zsh", "-lic", "steward status --watch"}
	if code != exitOK || !reflect.DeepEqual(splitNUL(out), want) {
		t.Fatalf("템플릿: code=%d got=%q stderr=%q", code, splitNUL(out), stderr)
	}
	t.Setenv("STEWARD_TERMINAL", "ghostty")
	code, out, _ = runTerminalApp("darwin", all, look, "--dir", "/w", "--", "x")
	if got := splitNUL(out); code != exitOK || got[0] != filepath.Join(sysBin, "open") || got[2] != "/Applications/Ghostty.app" {
		t.Fatalf("STEWARD_TERMINAL 우선: code=%d got=%q", code, got)
	}
	if code, _, _ := runTerminalApp("darwin", func(string) bool { return false }, look, "--dir", "/w", "--", "x"); code != exitError {
		t.Fatalf("ghostty 앱이 없으면 실패해야 함: code=%d", code)
	}
	t.Setenv("STEWARD_TERMINAL", "iterm")
	if code, _, _ := runTerminalApp("darwin", all, look, "--dir", "/w", "--", "x"); code != exitUsage {
		t.Fatalf("모르는 STEWARD_TERMINAL: code=%d", code)
	}
	t.Setenv("STEWARD_TERMINAL", "")

	// 상태 폴더(관리 세션이 쓸 수 있는 곳) 안의 실행 파일은 쓰지 않는다.
	stateBin := filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes")
	evil := func(name string) (string, error) { return filepath.Join(stateBin, name), nil }
	if code, out, stderr := runTerminalApp("linux", all, evil, "--dir", "/w", "--", "x"); code != exitError || out != "" ||
		!strings.Contains(stderr, "터미널 명령을 쓸 수 없습니다") {
		t.Fatalf("상태 폴더 실행 파일: code=%d out=%q stderr=%q", code, out, stderr)
	}

	for _, args := range [][]string{
		{},
		{"--dir", "/w"},
		{"--dir", "w", "--", "x"},
		{"--dir", "/w", "--", ""},
		{"--dir", "/w", "--", "a", "b"},
		{"--dir", "/w", "--", "a\nb"},
		{"--title", "a\x00b", "--dir", "/w", "--", "x"},
	} {
		if code, out, _ := runTerminalApp("linux", all, look, args...); code != exitUsage || out != "" {
			t.Errorf("%q: 사용법 오류여야 함 code=%d out=%q", args, code, out)
		}
	}
	if code, _, _ := runApp("", "terminal", "open", "--dir", "/w", "--", "x"); code != exitUsage {
		t.Errorf("launcher 밖의 하위 명령은 사용법 오류여야 함: %d", code)
	}
}

// TestWorkerStartTerminalTemplate은 실제 실행 경로(a.launch 없음)에서 설정 terminal.command 템플릿으로
// 새 탭 명령을 실행하고, 관리 세션이 쓸 수 있는 곳의 실행 파일은 거부하며, 프리셋은 macOS 밖에서 거부하는지 확인한다.
func TestWorkerStartTerminalTemplate(t *testing.T) {
	_, _, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	a := startApp(nil, nil)
	a.sessionWait = 100 * time.Millisecond

	if runtime.GOOS != "darwin" {
		code, _, stderr := runWith(a, "job", "--prompt-file", prompt, "--mode", "terminal")
		if code != exitError || !strings.Contains(stderr, "macOS에서만") {
			t.Fatalf("linux 프리셋: code=%d stderr=%q", code, stderr)
		}
	}

	bin := t.TempDir()
	record := filepath.Join(t.TempDir(), "args")
	term := writeScript(t, bin, "fake-term", `for a in "$@"; do printf '%s\n' "$a"; done > '`+record+`'`)
	writeTestConfig(t, `{"terminal": {"command": ["`+term+`", "--cwd", "{dir}", "--title", "{title}", "--", "/bin/sh", "-c", "{command}"]}}`)
	code, out, stderr := runWith(a, "job", "--prompt-file", prompt, "--mode", "terminal")
	if code != exitOK || !strings.Contains(out, "command 새 탭에서 열었습니다") {
		t.Fatalf("템플릿 실행: code=%d out=%q stderr=%q", code, out, stderr)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 8 || lines[0] != "--cwd" || lines[3] != "worker:job" || lines[5] != "/bin/sh" ||
		!strings.Contains(lines[7], " worker run --cli codex --dir ") || !strings.Contains(lines[7], `"$(cat `) {
		t.Fatalf("탭 명령 인자: %q", lines)
	}

	// 상태 폴더 안의 가짜 터미널은 실행하지 않는다.
	evilDir := filepath.Join(stateDir, "notes")
	evil := writeScript(t, evilDir, "evil-term", `touch '`+record+`.evil'`)
	writeTestConfig(t, `{"terminal": {"command": ["`+evil+`", "{command}"]}}`)
	code, _, stderr = runWith(a, "job", "--prompt-file", prompt, "--mode", "terminal")
	if code != exitError || !strings.Contains(stderr, "터미널 명령을 쓸 수 없습니다") {
		t.Fatalf("상태 폴더 실행 파일: code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Stat(record + ".evil"); !os.IsNotExist(err) {
		t.Fatal("상태 폴더의 실행 파일이 실행됐습니다")
	}
}
