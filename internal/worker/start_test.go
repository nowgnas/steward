package worker

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
)

// TestStartArgv는 codex·claude × headless·terminal 명령 조립을 확인한다.
func TestStartArgv(t *testing.T) {
	prompt := "여러 줄\n지시문 'quote' \"dq\" $(echo x) `y`"
	cases := []struct {
		cli, mode string
		want      []string
	}{
		{"codex", ModeHeadless, []string{"codex", "exec", "-m", "gpt-6.1-sol", "--sandbox", "workspace-write", prompt}},
		{"claude", ModeHeadless, []string{"claude", "-p", prompt, "--model", "gpt-6.1-sol", "--permission-mode", "acceptEdits"}},
		{"codex", ModeTerminal, []string{"codex", "-m", "gpt-6.1-sol", prompt}},
		{"claude", ModeTerminal, []string{"claude", "--model", "gpt-6.1-sol", prompt}},
	}
	for _, tc := range cases {
		t.Run(tc.cli+"/"+tc.mode, func(t *testing.T) {
			argv, idx, err := StartArgv(tc.cli, tc.mode, "gpt-6.1-sol", prompt, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(argv, tc.want) {
				t.Fatalf("argv = %q\nwant  %q", argv, tc.want)
			}
			if argv[idx] != prompt {
				t.Fatalf("지시문 위치가 틀림: %d", idx)
			}
			// 조립한 명령은 worker run의 명령 검사를 통과해야 한다.
			if err := CheckCommand(tc.cli, argv, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
	// claude headless는 지시문이 가변 인자 옵션 뒤에 오지 않도록 -p 바로 뒤에 있어야 한다.
	argv, idx, _ := StartArgv("claude", ModeHeadless, "opus", "x", nil)
	if idx != 2 || argv[1] != "-p" {
		t.Fatalf("claude 지시문 위치: %q", argv)
	}
	// 다른 CLI·claude terminal에는 tools를 넘겨도 붙이지 않는다.
	for _, tc := range []struct{ cli, mode string }{
		{"codex", ModeHeadless}, {"codex", ModeTerminal}, {"claude", ModeTerminal}, {"cursor", ModeHeadless},
	} {
		argv, _, err := StartArgv(tc.cli, tc.mode, "m1", "x", []string{"Bash(make test)"})
		if err != nil || strings.Contains(strings.Join(argv, " "), "--allowedTools") {
			t.Errorf("%s/%s: %q %v", tc.cli, tc.mode, argv, err)
		}
	}
	for _, bad := range []struct{ cli, mode, model string }{
		{"agy", ModeHeadless, "agy-run"},
		{"codex", "background", "gpt-6.1-sol"},
		{"codex", ModeHeadless, "gpt 6; rm -rf"},
		{"codex", ModeHeadless, "-m"},
		{"codex", ModeHeadless, ""},
	} {
		if _, _, err := StartArgv(bad.cli, bad.mode, bad.model, "x", nil); !errors.Is(err, ErrStartUnsupported) {
			t.Errorf("%+v: err = %v", bad, err)
		}
	}
}

func notesFixture(t *testing.T) (state, notes string) {
	t.Helper()
	state = t.TempDir()
	notes = filepath.Join(state, "notes")
	if err := os.MkdirAll(filepath.Join(notes, "job"), 0o700); err != nil {
		t.Fatal(err)
	}
	return state, notes
}

func write(t *testing.T, p, body string) string {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadPrompt(t *testing.T) {
	state, notes := notesFixture(t)
	ok := write(t, filepath.Join(notes, "job", "task.md"), "\n# 작업\n둘째 줄\n\n")
	text, real, err := ReadPrompt(notes, ok)
	if err != nil {
		t.Fatal(err)
	}
	if text != "# 작업\n둘째 줄" || filepath.Base(real) != "task.md" {
		t.Fatalf("text=%q real=%q", text, real)
	}

	outside := write(t, filepath.Join(state, "workers.json"), "{}")
	other := write(t, filepath.Join(t.TempDir(), "x.md"), "secret")
	link := filepath.Join(notes, "link.md")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(notes, "dirlink")
	if err := os.Symlink(filepath.Dir(other), dirLink); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]string{
		"상태 폴더의 다른 파일":  outside,
		"다른 폴더":         other,
		"..로 빠져나감":      filepath.Join(notes, "..", "workers.json"),
		"밖을 가리키는 링크":    link,
		"밖을 가리키는 폴더 링크": filepath.Join(dirLink, "x.md"),
		"notes 폴더 자체":   notes,
	} {
		if _, _, err := ReadPrompt(notes, p); !errors.Is(err, ErrPromptOutsideNotes) {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	for name, body := range map[string]string{
		"빈 파일":     " \n\t\n",
		"-로 시작":    "--dangerously-skip-permissions\n작업",
		"NUL 포함":   "a\x00b",
		"UTF-8 아님": "\xff\xfe",
		"너무 큼":     strings.Repeat("a", MaxPromptBytes+1),
	} {
		p := write(t, filepath.Join(notes, "bad.md"), body)
		if _, _, err := ReadPrompt(notes, p); !errors.Is(err, ErrBadPrompt) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, _, err := ReadPrompt(notes, filepath.Join(notes, "job")); !errors.Is(err, ErrBadPrompt) {
		t.Errorf("폴더: err = %v", err)
	}
	if _, _, err := ReadPrompt(notes, filepath.Join(notes, "none.md")); err == nil {
		t.Error("없는 파일은 오류여야 함")
	}
	if _, _, err := ReadPrompt("", ok); !errors.Is(err, ErrPromptOutsideNotes) {
		t.Errorf("상태 폴더 없음: err = %v", err)
	}
}

func TestReadPromptPaths(t *testing.T) {
	state, notes := notesFixture(t)
	file := write(t, filepath.Join(notes, "job", "task.md"), "작업 지시문\n")
	wantReal, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", state)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Error(err)
		}
	})
	// notes/는 한 번만 뗀다. notes/notes/...는 notes 폴더 아래의 notes/...다.
	if err := os.MkdirAll(filepath.Join(notes, "notes", "job"), 0o700); err != nil {
		t.Fatal(err)
	}
	nested := write(t, filepath.Join(notes, "notes", "job", "task.md"), "중첩 지시문")
	for _, path := range []string{"job/task.md", "notes/job/task.md", "./notes/job/task.md", "notes//job/task.md", "notes/./job/task.md", "unused/../notes/job/task.md", file, "~/notes/job/task.md"} {
		t.Run(path, func(t *testing.T) {
			text, real, err := ReadPrompt(notes, path)
			if err != nil || text != "작업 지시문" || real != wantReal {
				t.Fatalf("text=%q real=%q err=%v", text, real, err)
			}
		})
	}
	// notes 폴더 자체가 링크여도 실제 절대 경로와 상대 경로를 모두 받는다.
	notesLink := filepath.Join(state, "linked-notes")
	if err := os.Symlink(notes, notesLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(notes, "inside.md")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"job/task.md", "inside.md", wantReal} {
		if text, real, err := ReadPrompt(notesLink, path); err != nil || text != "작업 지시문" || real != wantReal {
			t.Errorf("notes 링크(%s): text=%q real=%q err=%v", path, text, real, err)
		}
	}
	if text, _, err := ReadPrompt(notes, "notes/notes/job/task.md"); err != nil || text != "중첩 지시문" {
		t.Fatalf("앞의 notes/ 하나만 제거해야 함(%s): text=%q err=%v", nested, text, err)
	}
	write(t, filepath.Join(notes, "x"), "정리한 경로의 지시문")
	if text, _, err := ReadPrompt(notes, "notes/../x"); err != nil || text != "정리한 경로의 지시문" {
		t.Fatalf("접두사를 떼기 전에 경로를 정리해야 함: text=%q err=%v", text, err)
	}
	write(t, filepath.Join(state, "x"), "외부 지시문")
	if err := os.Symlink(filepath.Join(state, "x"), filepath.Join(notes, "outside.md")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../x", "notes/../../x", "../missing", "outside.md", "notes/outside.md", ".", "notes/", notes} {
		if _, _, err := ReadPrompt(notes, path); !errors.Is(err, ErrPromptOutsideNotes) {
			t.Errorf("%s: err=%v", path, err)
		}
	}
	_, _, err = ReadPrompt(notes, "job/missing.md")
	if err == nil || !strings.Contains(err.Error(), filepath.Join(notes, "job", "missing.md")) ||
		!strings.Contains(err.Error(), "상대 경로는 notes 폴더 기준") {
		t.Errorf("찾은 경로와 기준 안내가 필요함: %v", err)
	}
}

func TestReadPromptErrorHint(t *testing.T) {
	state, notes := notesFixture(t)
	t.Setenv("HOME", state)
	write(t, filepath.Join(state, "outside.md"), "외부 지시문")
	write(t, filepath.Join(notes, "empty.md"), " \n")
	write(t, filepath.Join(notes, "invalid.md"), "\xff\xfe")
	if err := os.Symlink(filepath.Join(state, "outside.md"), filepath.Join(notes, "link.md")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path string
		wantHint   bool
		wantError  error
	}{
		{"상대 파일 없음", "missing.md", true, os.ErrNotExist},
		{"상대 notes 밖", "../outside.md", true, ErrPromptOutsideNotes},
		{"상대 외부 링크", "link.md", true, ErrPromptOutsideNotes},
		{"절대 파일 없음", filepath.Join(notes, "missing.md"), false, os.ErrNotExist},
		{"절대 notes 밖", filepath.Join(state, "outside.md"), false, ErrPromptOutsideNotes},
		{"홈 파일 없음", "~/notes/missing.md", false, os.ErrNotExist},
		{"홈 notes 밖", "~/outside.md", false, ErrPromptOutsideNotes},
		{"상대 빈 파일", "empty.md", false, ErrBadPrompt},
		{"상대 UTF-8 아님", "invalid.md", false, ErrBadPrompt},
		{"절대 빈 파일", filepath.Join(notes, "empty.md"), false, ErrBadPrompt},
		{"홈 UTF-8 아님", "~/notes/invalid.md", false, ErrBadPrompt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ReadPrompt(notes, tc.path)
			if !errors.Is(err, tc.wantError) {
				t.Fatalf("err=%v, want %v", err, tc.wantError)
			}
			if got := strings.Contains(err.Error(), "찾은 경로:"); got != tc.wantHint {
				t.Errorf("안내 포함=%v, want %v: %v", got, tc.wantHint, err)
			}
			if tc.wantHint && errors.Is(err, ErrPromptOutsideNotes) {
				resolved := filepath.Clean(filepath.Join(notes, tc.path))
				if strings.Count(err.Error(), resolved) != 1 {
					t.Errorf("notes 밖 경로는 한 번만 표시해야 함: %v", err)
				}
			}
		})
	}
}

// TestTabCommand는 탭 명령이 지시문을 인용하지 않고 파일에서 읽으며 worker run으로 감싸는지 확인한다.
func TestTabCommand(t *testing.T) {
	argv, idx, _ := StartArgv("codex", ModeTerminal, "gpt-6.1-sol", "지시문 '본문'\n둘째 줄", nil)
	got, err := TabCommand("/opt/bin/steward", "codex", "/wt/my job", argv, idx, "/state/prompts/job-1.md", false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	want := `/opt/bin/steward worker run --cli codex --dir '/wt/my job' -- codex -m gpt-6.1-sol "$(cat /state/prompts/job-1.md)"`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	got, _ = TabCommand("/opt/bin/steward", "codex", "/wt", argv, idx, "/p.md", true, false, "")
	if want := `/opt/bin/steward worker run --cli codex --dir /wt --writable-dirs -- codex -m gpt-6.1-sol "$(cat /p.md)"`; got != want {
		t.Fatalf("writable-dirs 탭 명령:\ngot  %s\nwant %s", got, want)
	}
	got, _ = TabCommand("/opt/bin/steward", "codex", "/wt", argv, idx, "/p.md", true, true, "")
	if want := `/opt/bin/steward worker run --cli codex --dir /wt --writable-dirs --git-dirs -- codex -m gpt-6.1-sol "$(cat /p.md)"`; got != want {
		t.Fatalf("git-dirs 탭 명령:\ngot  %s\nwant %s", got, want)
	}
	argv, idx, _ = StartArgv("claude", ModeTerminal, "claude-opus-5-5", "x", nil)
	got, _ = TabCommand("/s", "claude", "/wt", argv, idx, "/p/it's.md", false, false, "")
	if !strings.HasSuffix(got, `-- claude --model claude-opus-5-5 "$(cat '/p/it'\''s.md')"`) {
		t.Fatalf("claude 탭 명령: %s", got)
	}
	if _, err := TabCommand("/s", "codex", "/wt\nx", argv, idx, "/p", false, false, ""); !errors.Is(err, ErrStartUnsupported) {
		t.Fatalf("줄바꿈 경로: err = %v", err)
	}
}

func TestTerminalLauncher(t *testing.T) {
	cmd := `/s worker run --cli codex --dir /wt -- codex -m m "$(cat '/p/a\b.md')"`
	gh := TerminalLauncher(TerminalChoice{Name: "ghostty", Preset: config.TerminalPresetGhostty}, "worker:job", "/wt", cmd)
	want := []string{"open", "-na", GhosttyApp, "--args", "--title=worker:job", "--working-directory=/wt", "-e", "/bin/zsh", "-lic", cmd}
	if !reflect.DeepEqual(gh, want) {
		t.Fatalf("ghostty: %q", gh)
	}

	// 기본 프리셋 Terminal.app: 셸 인용(cd·zsh -lic) 뒤에 AppleScript 인용을 한 번 더 한다.
	app := TerminalLauncher(TerminalChoice{Name: "terminal", Preset: config.TerminalPresetApp}, `worker:"j"`, "/w t", cmd)
	if app[0] != "osascript" || app[1] != "-e" || !strings.HasPrefix(app[2], `tell application "Terminal"`) {
		t.Fatalf("terminal: %q", app)
	}
	shell := "cd '/w t' && /bin/zsh -lic " + ShellQuote(cmd)
	if !strings.Contains(app[2], "set t to do script "+appleQuote(shell)+"\n") ||
		!strings.Contains(app[2], `set custom title of t to "worker:\"j\""`) {
		t.Fatalf("Terminal.app AppleScript:\n%s", app[2])
	}

	// 사용자 템플릿: 인자 안의 자리표시자만 바꾸고, 값 안의 자리표시자는 다시 바꾸지 않는다.
	custom := TerminalChoice{Name: TerminalCustomName, Command: []string{
		"wezterm", "start", "--cwd", "{dir}", "--class={title}", "--", "/bin/zsh", "-lic", "{command}",
	}}
	got := TerminalLauncher(custom, "worker:{dir}", "/wt/{command}", "echo {title}")
	want = []string{"wezterm", "start", "--cwd", "/wt/{command}", "--class=worker:{dir}", "--", "/bin/zsh", "-lic", "echo {title}"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("custom:\ngot  %q\nwant %q", got, want)
	}
	if custom.Command[3] != "{dir}" {
		t.Fatal("템플릿 원본이 바뀌었습니다")
	}
}

func TestChooseTerminal(t *testing.T) {
	both := func(string) bool { return true }
	onlyGhostty := func(p string) bool { return p == GhosttyApp }
	none := func(string) bool { return false }
	tmpl := config.Terminal{Command: []string{"kitty", "-d", "{dir}", "/bin/zsh", "-lic", "{command}"}}
	for _, tc := range []struct {
		name   string
		env    string
		cfg    config.Terminal
		exists func(string) bool
		want   string
	}{
		{"기본값은 Terminal.app(앱 확인 없음)", "", config.Terminal{}, none, config.TerminalPresetApp},
		{"설정 프리셋", "", config.Terminal{Preset: "ghostty"}, onlyGhostty, config.TerminalPresetGhostty},
		{"env가 설정보다 우선", "terminal", config.Terminal{Preset: "rex"}, none, config.TerminalPresetApp},
		{"env가 템플릿보다 우선", "ghostty", tmpl, both, config.TerminalPresetGhostty},
		{"템플릿", "", tmpl, none, TerminalCustomName},
	} {
		got, err := ChooseTerminal("", tc.env, tc.cfg, nil, tc.exists)
		if err != nil || got.Name != tc.want {
			t.Errorf("%s: got %+v err %v", tc.name, got, err)
		}
	}
	got, _ := ChooseTerminal("", "", tmpl, nil, none)
	if !reflect.DeepEqual(got.Command, tmpl.Command) || got.MacOnly() {
		t.Errorf("템플릿 선택: %+v", got)
	}
	if got, _ := ChooseTerminal("", "", config.Terminal{}, nil, none); !got.MacOnly() {
		t.Error("프리셋은 macOS 전용이어야 함")
	}
	if _, err := ChooseTerminal("", "ghostty", config.Terminal{}, nil, none); err == nil {
		t.Error("ghostty 앱이 없으면 오류여야 함")
	}
	if _, err := ChooseTerminal("", "iterm", config.Terminal{}, nil, both); !errors.Is(err, ErrStartUnsupported) {
		t.Errorf("모르는 터미널: %v", err)
	}
}

func TestResolveLauncher(t *testing.T) {
	trusted := t.TempDir()
	untrusted := t.TempDir()
	look := func(dir string) func(string) (string, error) {
		return func(name string) (string, error) { return filepath.Join(dir, name), nil }
	}
	got, err := ResolveLauncher([]string{"osascript", "-e", "x"}, []string{untrusted}, look(trusted))
	if err != nil || got[0] != filepath.Join(trusted, "osascript") || got[2] != "x" {
		t.Fatalf("PATH에서 찾기: %q %v", got, err)
	}
	if _, err := ResolveLauncher([]string{"osascript"}, []string{untrusted}, look(untrusted)); !errors.Is(err, ErrCommandNotAllowed) {
		t.Errorf("쓸 수 있는 폴더의 실행 파일은 거부해야 함: %v", err)
	}
	abs := filepath.Join(untrusted, "term")
	if _, err := ResolveLauncher([]string{abs}, []string{untrusted}, look(trusted)); !errors.Is(err, ErrCommandNotAllowed) {
		t.Errorf("쓸 수 있는 폴더의 절대 경로는 거부해야 함: %v", err)
	}
	abs = filepath.Join(trusted, "term")
	if got, err := ResolveLauncher([]string{abs, "{x}"}, []string{untrusted}, nil); err != nil || got[0] != abs {
		t.Errorf("절대 경로는 그대로: %q %v", got, err)
	}
	for _, bad := range [][]string{nil, {""}, {"bin/term"}} {
		if _, err := ResolveLauncher(bad, nil, look(trusted)); err == nil {
			t.Errorf("%q: 거부해야 함", bad)
		}
	}
}

func TestStartArgvCursor(t *testing.T) {
	argv, idx, err := StartArgv("cursor", ModeHeadless, "gpt-6.2-sol-high", "do it", DefaultClaudeAllowedTools)
	want := "cursor-agent -p do it --model gpt-6.2-sol-high --sandbox enabled --trust --output-format text"
	if err != nil || strings.Join(argv, " ") != want || argv[idx] != "do it" {
		t.Fatalf("headless = %q %d %v", argv, idx, err)
	}
	argv, idx, err = StartArgv("cursor", ModeTerminal, "claude-opus-5-5-high", "do it", nil)
	if err != nil || strings.Join(argv, " ") != "cursor-agent --model claude-opus-5-5-high do it" || argv[idx] != "do it" {
		t.Fatalf("terminal = %q %d %v", argv, idx, err)
	}
	if err := CheckCommand("cursor", argv, nil); err != nil {
		t.Fatalf("조립한 명령은 worker run 검사를 통과해야 함: %v", err)
	}
}

// TestStartArgvClaudeAllowedTools는 claude headless에 --allowedTools가 지시문 뒤에 붙고(지시문은 인덱스 2),
// 설정 목록이 기본값을 대체하며, 쓰기 허용 --add-dir와 함께 써도 서로의 값을 먹지 않는 순서인지 확인한다.
func TestStartArgvClaudeAllowedTools(t *testing.T) {
	prompt := "여러 줄\n지시문"
	defaults := strings.Join(DefaultClaudeAllowedTools, ",")

	tools, src := WorkerAllowedTools("claude", ModeHeadless, nil)
	if src != ToolsSourceDefault || !reflect.DeepEqual(tools, DefaultClaudeAllowedTools) {
		t.Fatalf("기본값: %q %q", tools, src)
	}
	// 기본 목록도 설정 형식 검증을 통과하고, 넓은 권한 경고(셸 전체·git push·셸·네트워크·앞·중간 와일드카드)가 없어야 한다.
	if err := config.ValidateWorkerAllowedTools(map[string][]string{"claude": DefaultClaudeAllowedTools}); err != nil {
		t.Fatalf("기본 목록이 설정 검증을 통과하지 못함: %v", err)
	}
	if w := config.WorkerAllowedToolsWarnings("claude", DefaultClaudeAllowedTools); len(w) != 0 {
		t.Fatalf("기본 목록에 경고: %q", w)
	}
	argv, idx, err := StartArgv("claude", ModeHeadless, "m1", prompt, tools)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"claude", "-p", prompt, "--model", "m1", "--permission-mode", "acceptEdits", "--allowedTools", defaults}
	if !reflect.DeepEqual(argv, want) || idx != 2 || argv[idx] != prompt {
		t.Fatalf("argv = %q (%d)\nwant  %q", argv, idx, want)
	}
	if err := CheckCommand("claude", argv, nil); err != nil {
		t.Fatal(err)
	}

	// 설정 목록은 기본값을 통째로 바꾼다.
	custom := map[string][]string{"claude": {"Bash(make test)", "Bash(git commit:*)"}}
	tools, src = WorkerAllowedTools("claude", ModeHeadless, custom)
	if src != ToolsSourceConfig || !reflect.DeepEqual(tools, custom["claude"]) {
		t.Fatalf("설정: %q %q", tools, src)
	}
	argv, idx, _ = StartArgv("claude", ModeHeadless, "m1", prompt, tools)
	if got := argv[len(argv)-2:]; !reflect.DeepEqual(got, []string{"--allowedTools", "Bash(make test),Bash(git commit:*)"}) || idx != 2 {
		t.Fatalf("설정 목록: %q", argv)
	}
	// 돌려준 목록을 고쳐도 설정·기본값은 바뀌지 않는다.
	tools[0] = "X"
	if custom["claude"][0] != "Bash(make test)" {
		t.Fatal("설정 목록이 바뀜")
	}

	// --add-dir는 맨 끝에 붙어 --allowedTools 값 다음에 온다.
	argv, idx, _ = StartArgv("claude", ModeHeadless, "m1", prompt, DefaultClaudeAllowedTools)
	got, gotIdx := AddWritableDirs("claude", argv, idx, []string{"/state/tool"})
	want = []string{"claude", "-p", prompt, "--model", "m1", "--permission-mode", "acceptEdits",
		"--allowedTools", defaults, "--add-dir", "/state/tool"}
	if !reflect.DeepEqual(got, want) || gotIdx != 2 || got[gotIdx] != prompt {
		t.Fatalf("--add-dir와 함께: %q (%d)", got, gotIdx)
	}

	// claude terminal·codex·cursor에는 덧붙이지 않는다.
	for _, tc := range []struct{ cli, mode string }{
		{"claude", ModeTerminal}, {"codex", ModeHeadless}, {"codex", ModeTerminal}, {"cursor", ModeHeadless},
	} {
		if tools, src := WorkerAllowedTools(tc.cli, tc.mode, custom); tools != nil || src != "" {
			t.Errorf("%s/%s: %q %q", tc.cli, tc.mode, tools, src)
		}
	}
}

// TestDefaultClaudeAllowedToolsFixedArgs는 기본 목록이 좁게 유지되는지 확인한다. 끝 와일드카드(`:*`)는
// `Bash(git commit -m:*)` 하나에만 두고, 나머지(git 조회·add, make·go·gofmt)는 `*`가 없는 고정 인자다.
// git diff·log·show에 임의 인자를 열면 `--output=<경로>`로 worktree 밖에 쓸 수 있다.
//
// 알려진 한계(이 테스트가 막지 않음): `Bash(git commit -m:*)`는 뒤에 `--no-verify`를 붙이는 것을 막지 못하고,
// 전역 옵션이 앞에 붙은 `git -c k=v commit -m ...`와는 매칭되지 않는다(그 형태는 승인 대기). 실제 claude CLI의
// 규칙 매칭은 여기서 검증하지 않는다.
func TestDefaultClaudeAllowedToolsFixedArgs(t *testing.T) {
	const onlyWild = "Bash(git commit -m:*)"
	if !slices.Contains(DefaultClaudeAllowedTools, onlyWild) {
		t.Fatalf("기본 목록에 %q가 있어야 함", onlyWild)
	}
	for _, item := range DefaultClaudeAllowedTools {
		cmd, ok := strings.CutPrefix(item, "Bash(")
		if !ok || !strings.HasSuffix(cmd, ")") {
			t.Fatalf("기본 목록은 Bash(<명령>) 형태만 둔다: %q", item)
		}
		if item == onlyWild {
			continue
		}
		if strings.Contains(cmd, ":*") || strings.Contains(cmd, "*") {
			t.Errorf("와일드카드가 있는 기본 항목(%s만 예외): %q", onlyWild, item)
		}
	}
	for _, gone := range []string{
		"Bash(make fmt)", "Bash(gofmt:*)", "Bash(go test:*)", "Bash(go vet:*)", "Bash(go build:*)",
		"Bash(git commit:*)", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)", "Bash(git add:*)",
	} {
		if slices.Contains(DefaultClaudeAllowedTools, gone) {
			t.Errorf("기본 목록에서 빠져야 함: %q", gone)
		}
	}
}

// TestAddWritableDirsOne은 codex·claude × headless·terminal 명령에 --add-dir <경로>가 정확히 한 번 들어가고
// 지시문 위치(인덱스·앞뒤 인자)가 바뀌지 않는지 확인한다.
func TestAddWritableDirsOne(t *testing.T) {
	const dir = "/state/tool/repo-abc"
	one := func(cli string, argv []string, idx int, d string) ([]string, int) {
		return AddWritableDirs(cli, argv, idx, []string{d})
	}
	prompt := "여러 줄\n지시문"
	cases := []struct {
		cli, mode string
		want      []string
	}{
		{"codex", ModeHeadless, []string{"codex", "exec", "--add-dir", dir, "-m", "m1", "--sandbox", "workspace-write", prompt}},
		{"codex", ModeTerminal, []string{"codex", "--add-dir", dir, "-m", "m1", prompt}},
		{"claude", ModeHeadless, []string{"claude", "-p", prompt, "--model", "m1", "--permission-mode", "acceptEdits", "--add-dir", dir}},
		{"claude", ModeTerminal, []string{"claude", "--model", "m1", prompt, "--add-dir", dir}},
	}
	for _, tc := range cases {
		t.Run(tc.cli+"/"+tc.mode, func(t *testing.T) {
			base, idx, err := StartArgv(tc.cli, tc.mode, "m1", prompt, nil)
			if err != nil {
				t.Fatal(err)
			}
			orig := append([]string{}, base...)
			got, gotIdx := one(tc.cli, base, idx, dir)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("argv = %q\nwant  %q", got, tc.want)
			}
			if !reflect.DeepEqual(base, orig) {
				t.Fatalf("원래 argv가 바뀜: %q", base)
			}
			if got[gotIdx] != prompt {
				t.Fatalf("지시문 위치가 틀림: %d %q", gotIdx, got)
			}
			// 지시문 바로 앞 인자는 그대로여야 한다(claude는 -p·--model, codex는 원래 앞 인자).
			if got[gotIdx-1] != base[idx-1] {
				t.Fatalf("지시문 앞 인자가 바뀜: %q → %q", base[idx-1], got[gotIdx-1])
			}
			n := 0
			for i, a := range got {
				if a == "--add-dir" {
					n++
					if got[i+1] != dir {
						t.Fatalf("--add-dir 값: %q", got[i+1])
					}
				}
			}
			if n != 1 {
				t.Fatalf("--add-dir가 %d번: %q", n, got)
			}
			// 사용자 인자 검사는 그대로 --add-dir를 막는다.
			if err := CheckCommand(tc.cli, got, nil); !errors.Is(err, ErrCommandNotAllowed) {
				t.Fatalf("CheckCommand가 --add-dir를 막아야 함: %v", err)
			}
		})
	}
	// 경로가 비었거나 지원하지 않는 CLI면 그대로다.
	base, idx, _ := StartArgv("codex", ModeHeadless, "m1", prompt, nil)
	if got, gotIdx := one("codex", base, idx, ""); !reflect.DeepEqual(got, base) || gotIdx != idx {
		t.Fatalf("빈 경로: %q %d", got, gotIdx)
	}
	base, idx, _ = StartArgv("cursor", ModeHeadless, "m1", prompt, nil)
	if got, gotIdx := one("cursor", base, idx, dir); !reflect.DeepEqual(got, base) || gotIdx != idx {
		t.Fatalf("cursor: %q %d", got, gotIdx)
	}
	// 지시문 위치를 모르면(-1, worker run) 위치는 그대로 두고 경로만 넣는다.
	if got, gotIdx := one("codex", []string{"/bin/codex", "-m", "m1", "x"}, -1, dir); gotIdx != -1 ||
		strings.Join(got, " ") != "/bin/codex --add-dir "+dir+" -m m1 x" {
		t.Fatalf("위치 모름: %q %d", got, gotIdx)
	}
}

// TestWritableDirs는 설정 workerWritableDirs의 path·command가 쓸 수 있을 때만 경로를 돌려주고,
// 쓸 수 없는 항목은 이유와 함께 건너뛰는지 확인한다(실제 명령 없이).
func TestWritableDirs(t *testing.T) {
	wt := t.TempDir()
	stateDir := t.TempDir()
	fixedDir := t.TempDir()
	fixed := func(out string, err error) DirCommandFunc {
		return func(dir string, argv []string) (string, error) {
			if dir != wt {
				t.Errorf("명령을 실행한 폴더 = %q, want %q", dir, wt)
			}
			if strings.Join(argv, " ") != "tool state path" {
				t.Errorf("명령 = %q", argv)
			}
			return out, err
		}
	}
	cmdEntry := config.WorkerWritableDir{Command: []string{"tool", "state", "path"}}
	got, warns := WritableDirs(wt, []config.WorkerWritableDir{cmdEntry, {Path: fixedDir}}, fixed("\n"+stateDir+"/\n\n", nil), nil)
	if len(warns) != 0 || !reflect.DeepEqual(got, []string{stateDir, fixedDir}) {
		t.Fatalf("정상: got %q warns %q", got, warns)
	}
	for name, run := range map[string]DirCommandFunc{
		"명령 실패":       fixed("", errors.New("exit status 1")),
		"명령 미설치":      fixed("", errors.New("PATH에서 tool을 찾을 수 없습니다")),
		"빈 출력":        fixed("\n  \n", nil),
		"상대 경로":       fixed("state/tool\n", nil),
		"없는 경로":       fixed(filepath.Join(stateDir, "none")+"\n", nil),
		"파일":          fixed(write(t, filepath.Join(stateDir, "f"), "x")+"\n", nil),
		"worktree 자신": fixed(wt+"\n", nil),
		"루트":          fixed("/\n", nil),
	} {
		if got, warns := WritableDirs(wt, []config.WorkerWritableDir{cmdEntry}, run, nil); len(got) != 0 || len(warns) != 1 {
			t.Errorf("%s: got %q warns %q", name, got, warns)
		}
	}
	// check가 거부하면 그 항목만 뺀다.
	reject := func(p string) error {
		if p == fixedDir {
			return errors.New("겹칩니다")
		}
		return nil
	}
	got, warns = WritableDirs(wt, []config.WorkerWritableDir{{Path: fixedDir}, cmdEntry}, fixed(stateDir, nil), reject)
	if !reflect.DeepEqual(got, []string{stateDir}) || len(warns) != 1 || !strings.Contains(warns[0], "workerWritableDirs[0]: 겹칩니다") {
		t.Fatalf("check 거부: got %q warns %q", got, warns)
	}
	// run이 없으면 command 항목은 건너뛴다.
	if got, warns := WritableDirs(wt, []config.WorkerWritableDir{cmdEntry}, nil, nil); len(got) != 0 || len(warns) != 1 {
		t.Fatalf("run 없음: got %q warns %q", got, warns)
	}
}

// TestOverlaps는 같은 경로·상위·하위만 겹친다고 보는지 확인한다(접두사 함정 제외).
func TestOverlaps(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"/a/b", "/a/b", true}, {"/a", "/a/b", true}, {"/a/b/c", "/a/b", true},
		{"/a/b", "/a/bc", false}, {"/x", "/y", false}, {"", "/a", false}, {"/a", "", false},
	} {
		if got := Overlaps(tc.a, tc.b); got != tc.want {
			t.Errorf("Overlaps(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// gitRepoWithWorktree는 커밋 하나가 있는 임시 저장소와 `git worktree add`로 만든 worktree를 돌려준다.
func gitRepoWithWorktree(t *testing.T) (repo, wt string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, wt = filepath.Join(base, "repo"), filepath.Join(base, "wt", "job")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", repo, "worktree", "add", "-q", "-b", "job", wt},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return repo, wt
}

func realGitDirs(t *testing.T) GitDirsFunc {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	return func(dir string) (string, string, error) { return RunGitDirs(git, dir) }
}

// TestGitWritableDirs는 실제 worktree에서 gitdir·objects·refs·logs만 돌려주고 공통 디렉터리 자체·hooks·config·info는
// 넣지 않으며, 메인 체크아웃이나 git 실패면 넣지 않는지 확인한다.
func TestGitWritableDirs(t *testing.T) {
	repo, wt := gitRepoWithWorktree(t)
	common := filepath.Join(repo, ".git")
	got, err := GitWritableDirs(wt, repo, realGitDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(common, "worktrees", "job"), filepath.Join(common, "objects"),
		filepath.Join(common, "refs"), filepath.Join(common, "logs")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	for _, bad := range []string{common, filepath.Join(common, "hooks"), filepath.Join(common, "config"),
		filepath.Join(common, "info")} {
		for _, d := range got {
			if d == bad {
				t.Fatalf("넣지 않아야 할 경로 %s", bad)
			}
		}
	}

	// 하위 폴더에서 실행해도 같은 결과다.
	sub := filepath.Join(wt, "pkg")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got2, err := GitWritableDirs(sub, repo, realGitDirs(t)); err != nil || !reflect.DeepEqual(got2, want) {
		t.Fatalf("하위 폴더: %q %v", got2, err)
	}

	// 없는 하위 폴더(logs)는 넣지 않는다.
	if err := os.RemoveAll(filepath.Join(common, "logs")); err != nil {
		t.Fatal(err)
	}
	if got3, err := GitWritableDirs(wt, repo, realGitDirs(t)); err != nil || !reflect.DeepEqual(got3, want[:3]) {
		t.Fatalf("logs 없음: %q %v", got3, err)
	}

	// 메인 체크아웃은 .git이 worktree 안이라 이미 쓸 수 있으므로 넣지 않는다(경고 없음).
	if got, err := GitWritableDirs(repo, repo, realGitDirs(t)); err != nil || got != nil {
		t.Fatalf("메인 체크아웃: %q %v", got, err)
	}

	// git 실패·이상한 출력·worktree를 포함하는 경로는 넣지 않고 이유를 돌려준다.
	for name, run := range map[string]GitDirsFunc{
		"git 실패":      func(string) (string, string, error) { return "", "", errors.New("exit status 128") },
		"상대 경로":       func(string) (string, string, error) { return ".git", ".git", nil },
		"없는 gitdir":   func(string) (string, string, error) { return filepath.Join(common, "nope"), common, nil },
		"worktree 포함": func(string) (string, string, error) { return "/", "/", nil },
	} {
		if got, err := GitWritableDirs(wt, repo, run); err == nil || got != nil {
			t.Errorf("%s: got %q err %v", name, got, err)
		}
	}
	// git 밖 폴더에서는 실제 git이 실패한다.
	if got, err := GitWritableDirs(t.TempDir(), repo, realGitDirs(t)); err == nil || got != nil {
		t.Errorf("git 밖: got %q err %v", got, err)
	}
}

// TestGitWritableDirsForged는 워커가 worktree의 .git 파일이나 gitdir 안의 commondir·gitdir을 고쳐
// 엉뚱한 폴더(다른 저장소, 홈 아래 폴더 등)를 쓰기 허용 경로로 받게 하는 경우를 거부하는지 확인한다(#38).
func TestGitWritableDirsForged(t *testing.T) {
	repo, wt := gitRepoWithWorktree(t)
	common := filepath.Join(repo, ".git")
	wtGitDir := filepath.Join(common, "worktrees", "job")
	base := filepath.Dir(repo)
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(p string) string {
		t.Helper()
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	reject := func(name, wantErr string) {
		t.Helper()
		got, err := GitWritableDirs(wt, repo, realGitDirs(t))
		if err == nil || got != nil || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("%s: got %q err %v", name, got, err)
		}
	}

	// 다른 저장소와 그 worktree: .git 파일을 그쪽 gitdir로 바꾸면 공통 디렉터리가 다르다.
	other, otherWt := filepath.Join(base, "other"), filepath.Join(base, "wt", "other-job")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", other},
		{"-C", other, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", other, "worktree", "add", "-q", "-b", "other-job", otherWt},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	dotGit := filepath.Join(wt, ".git")
	orig := read(dotGit)
	write(dotGit, "gitdir: "+filepath.Join(other, ".git", "worktrees", "other-job")+"\n")
	reject("다른 저장소 gitdir", "공통 git 디렉터리")
	write(dotGit, orig)

	// 이슈 원문 사례: .git 파일을 `gitdir: <main>/.git`으로 바꾸면 메인 .git(config·hooks 포함)이 열리면 안 된다.
	write(dotGit, "gitdir: "+common+"\n")
	reject("메인 .git gitdir", "worktrees 아래가 아닙니다")
	write(dotGit, orig)

	// 같은 저장소의 다른 worktree gitdir을 빌려 쓰면 gitdir 파일이 이 worktree를 가리키지 않는다.
	sibling := filepath.Join(base, "wt", "sibling")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-q", "-b", "sibling", sibling).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v %s", err, out)
	}
	write(dotGit, "gitdir: "+filepath.Join(common, "worktrees", "sibling")+"\n")
	reject("다른 worktree gitdir", "이 worktree")
	write(dotGit, orig)

	// worktrees 밖의 가짜 gitdir(commondir로 진짜 저장소를 가리킴)은 쓰기 허용하지 않는다.
	fake := filepath.Join(base, "secret")
	if err := os.MkdirAll(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"HEAD", "commondir", "gitdir"} {
		write(filepath.Join(fake, f), read(filepath.Join(wtGitDir, f)))
	}
	write(filepath.Join(fake, "commondir"), common+"\n")
	write(dotGit, "gitdir: "+fake+"\n")
	reject("worktrees 밖 gitdir", "worktrees 아래가 아닙니다")
	write(dotGit, orig)

	// gitdir 안의 commondir을 다른 저장소로 바꾸면 공통 디렉터리가 달라진다.
	commondir := filepath.Join(wtGitDir, "commondir")
	origCommon := read(commondir)
	write(commondir, filepath.Join(other, ".git")+"\n")
	reject("commondir 변조", "공통 git 디렉터리")
	write(commondir, origCommon)

	// commondir·gitdir을 FIFO·큰 파일·여러 줄로 바꿔도 멈추지 않고 거부한다. 실제 git은 FIFO에서 멈출 수 있어
	// 변조 전에 받은 rev-parse 결과를 그대로 돌려주는 run으로 steward 쪽 확인만 본다.
	gd, cd, err := realGitDirs(t)(wt)
	if err != nil {
		t.Fatal(err)
	}
	fixed := func(string) (string, string, error) { return gd, cd, nil }
	reject = func(name, wantErr string) {
		t.Helper()
		got, err := GitWritableDirs(wt, repo, fixed)
		if err == nil || got != nil || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("%s: got %q err %v", name, got, err)
		}
	}
	for _, meta := range []string{"commondir", "gitdir"} {
		p := filepath.Join(wtGitDir, meta)
		origMeta := read(p)
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(p, 0o644); err != nil {
			t.Fatal(err)
		}
		rejectWithin(t, meta+" FIFO", func() error {
			got, err := GitWritableDirs(wt, repo, fixed)
			if err == nil && got != nil {
				return nil
			}
			return err
		})
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		write(p, strings.TrimSpace(origMeta)+"\n"+strings.Repeat(" ", 4<<10))
		reject(meta+" 4KiB 초과", meta)
		write(p, strings.TrimSpace(origMeta)+"\n"+strings.TrimSpace(origMeta)+"\n")
		reject(meta+" 여러 줄", meta)
		write(p, origMeta)
	}

	// 기록된 메인 저장소가 다르면(다른 저장소 기록) 거부한다.
	if got, err := GitWritableDirs(wt, other, realGitDirs(t)); err == nil || got != nil {
		t.Fatalf("다른 기록 저장소: got %q err %v", got, err)
	}
	// 기록 저장소를 모르면 거부한다.
	if got, err := GitWritableDirs(wt, "", realGitDirs(t)); err == nil || got != nil {
		t.Fatalf("기록 저장소 없음: got %q err %v", got, err)
	}
	// 되돌리면 다시 정상이다.
	if got, err := GitWritableDirs(wt, repo, realGitDirs(t)); err != nil || len(got) == 0 {
		t.Fatalf("복구 후: got %q err %v", got, err)
	}
}

// rejectWithin은 fn이 5초 안에 오류를 돌려주는지 본다(FIFO에서 멈추지 않는지).
func rejectWithin(t *testing.T, name string, fn func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("%s: 거부해야 함", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: 5초 안에 끝나지 않음", name)
	}
}

// TestReadMetaFile은 git 메타데이터 파일을 작은 일반 파일의 한 줄일 때만 읽는지 확인한다(#38).
func TestReadMetaFile(t *testing.T) {
	dir := t.TempDir()
	if got, err := readMetaFile(write(t, filepath.Join(dir, "ok"), "  /a/b/.git \n")); err != nil || got != "/a/b/.git" {
		t.Fatalf("정상: got %q err %v", got, err)
	}
	// 정확히 4KiB인 한 줄은 읽는다.
	exact := "/" + strings.Repeat("a", 4<<10-1)
	if got, err := readMetaFile(write(t, filepath.Join(dir, "exact"), exact)); err != nil || got != exact {
		t.Fatalf("4KiB: len %d err %v", len(got), err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	rejectWithin(t, "FIFO", func() error { _, err := readMetaFile(fifo); return err })
	for _, tc := range []struct{ name, content string }{
		{"4KiB 초과", exact + "a"},
		{"4KiB 초과 공백", "/a\n" + strings.Repeat(" ", 4<<10)},
		{"여러 줄", "/a\n/b\n"},
		{"CR", "/a\r/b"},
		{"NUL", "/a\x00b"},
		{"빈 파일", ""},
		{"공백만", " \n\t"},
	} {
		if got, err := readMetaFile(write(t, filepath.Join(dir, "case"), tc.content)); err == nil {
			t.Errorf("%s: 거부해야 함, got %q", tc.name, got)
		}
	}
	if _, err := readMetaFile(dir); err == nil {
		t.Error("디렉터리: 거부해야 함")
	}
	if _, err := readMetaFile(filepath.Join(dir, "missing")); err == nil {
		t.Error("없는 파일: 거부해야 함")
	}
}

// TestAddWritableDirs는 같은 경로를 한 번만, 지시문 앞에 넣는지 확인한다.
func TestAddWritableDirs(t *testing.T) {
	prompt := "지시문"
	base, idx, _ := StartArgv("codex", ModeHeadless, "m1", prompt, nil)
	got, gotIdx := AddWritableDirs("codex", base, idx, []string{"/f", "", "/g", "/f", "/h"})
	want := []string{"codex", "exec", "--add-dir", "/f", "--add-dir", "/g", "--add-dir", "/h",
		"-m", "m1", "--sandbox", "workspace-write", prompt}
	if !reflect.DeepEqual(got, want) || got[gotIdx] != prompt {
		t.Fatalf("got %q %d", got, gotIdx)
	}
	if got, gotIdx := AddWritableDirs("codex", base, idx, []string{"", ""}); !reflect.DeepEqual(got, base) || gotIdx != idx {
		t.Fatalf("빈 목록: %q %d", got, gotIdx)
	}
}

// TestRunDirCommand는 실제 실행 파일을 dir에서 인자와 함께 실행하고 stdout만 돌려주는지 확인한다.
func TestRunDirCommand(t *testing.T) {
	bin, dir := t.TempDir(), t.TempDir()
	exe := write(t, filepath.Join(bin, "tool"), "#!/bin/sh\necho \"$1 $2\" >&2\npwd\necho \"$1-$2\"\n")
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := RunDirCommand(exe, []string{"state", "path"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !samePathT(lines[0], dir) || lines[1] != "state-path" {
		t.Fatalf("out=%q", out)
	}
	if LastLine(out) != "state-path" {
		t.Fatalf("LastLine=%q", LastLine(out))
	}
	fail := write(t, filepath.Join(bin, "fail"), "#!/bin/sh\nexit 3\n")
	if err := os.Chmod(fail, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := RunDirCommand(fail, nil, dir); err == nil {
		t.Fatal("실패한 명령은 오류여야 함")
	}
}

func samePathT(a, b string) bool {
	ra, _ := filepath.EvalSymlinks(a)
	rb, _ := filepath.EvalSymlinks(b)
	return ra == rb
}

func TestAddAllowedTools(t *testing.T) {
	argv := []string{"claude", "-p", "x", "--allowedTools", "Bash(ls)"}
	if got := AddAllowedTools(config.CLIClaude, argv, []string{"Read(//a/**)"}); got[4] != "Bash(ls),Read(//a/**)" || argv[4] != "Bash(ls)" {
		t.Fatalf("AddAllowedTools = %v (원본 %v)", got, argv)
	}
	// --allowedTools가 없으면 끝에 붙인다.
	if got := AddAllowedTools(config.CLIClaude, []string{"claude", "-p", "x"}, []string{"Read(//a)"}); strings.Join(got, " ") != "claude -p x --allowedTools Read(//a)" {
		t.Fatalf("없을 때 = %v", got)
	}
	if got := AddAllowedTools(config.CLICodex, argv, []string{"Read(//a)"}); len(got) != len(argv) {
		t.Fatal("codex에 더함")
	}
	if got := AddAllowedTools(config.CLIClaude, []string{"claude", "--allowedTools=Bash(ls)"}, []string{"Read(//a)"}); got[1] != "--allowedTools=Bash(ls),Read(//a)" {
		t.Fatalf("= 형태 = %v", got)
	}
	if got := AddAllowedTools(config.CLIClaude, []string{"claude", "--allowedTools", ""}, []string{"Read(//a)"}); got[2] != "Read(//a)" {
		t.Fatalf("빈 값 = %v", got)
	}
	if got := AddAllowedTools(config.CLIClaude, argv, nil); len(got) != len(argv) {
		t.Fatal("규칙이 없는데 바꿈")
	}
}

func TestAddAllowedToolsEdgeCases(t *testing.T) {
	rules := []string{"Read(//a)"}
	cases := []struct {
		name string
		argv []string
		want string
	}{
		{"-- 앞에 넣음", []string{"claude", "-p", "--", "지시"}, "claude -p --allowedTools Read(//a) -- 지시"},
		{"-- 뒤 옵션 모양은 무시", []string{"claude", "-p", "--", "--allowedTools", "x"}, "claude -p --allowedTools Read(//a) -- --allowedTools x"},
		{"-- 앞 기존 옵션에 더함", []string{"claude", "--allowedTools", "Bash(ls)", "--", "지시"}, "claude --allowedTools Bash(ls),Read(//a) -- 지시"},
		{"--allowed-tools 별칭", []string{"claude", "-p", "x", "--allowed-tools", "Bash(ls)"}, "claude -p x --allowed-tools Bash(ls),Read(//a)"},
		{"--allowed-tools= 별칭", []string{"claude", "--allowed-tools=Bash(ls)"}, "claude --allowed-tools=Bash(ls),Read(//a)"},
		{"끝의 값 없는 --allowedTools", []string{"claude", "-p", "x", "--allowedTools"}, "claude -p x --allowedTools Read(//a)"},
		{"끝의 값 없는 --allowed-tools", []string{"claude", "-p", "x", "--allowed-tools"}, "claude -p x --allowed-tools Read(//a)"},
	}
	for _, c := range cases {
		orig := strings.Join(c.argv, " ")
		got := AddAllowedTools(config.CLIClaude, c.argv, rules)
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: got %q, want %q", c.name, strings.Join(got, " "), c.want)
		}
		if strings.Join(c.argv, " ") != orig {
			t.Errorf("%s: 원본을 바꿈 %v", c.name, c.argv)
		}
	}
}
