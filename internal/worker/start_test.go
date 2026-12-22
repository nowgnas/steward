package worker

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
			argv, idx, err := StartArgv(tc.cli, tc.mode, "gpt-6.1-sol", prompt)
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
	argv, idx, _ := StartArgv("claude", ModeHeadless, "opus", "x")
	if idx != 2 || argv[1] != "-p" {
		t.Fatalf("claude 지시문 위치: %q", argv)
	}
	for _, bad := range []struct{ cli, mode, model string }{
		{"agy", ModeHeadless, "agy-run"},
		{"codex", "background", "gpt-6.1-sol"},
		{"codex", ModeHeadless, "gpt 6; rm -rf"},
		{"codex", ModeHeadless, "-m"},
		{"codex", ModeHeadless, ""},
	} {
		if _, _, err := StartArgv(bad.cli, bad.mode, bad.model, "x"); !errors.Is(err, ErrStartUnsupported) {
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

// TestTabCommand는 탭 명령이 지시문을 인용하지 않고 파일에서 읽으며 worker run으로 감싸는지 확인한다.
func TestTabCommand(t *testing.T) {
	argv, idx, _ := StartArgv("codex", ModeTerminal, "gpt-6.1-sol", "지시문 '본문'\n둘째 줄")
	got, err := TabCommand("/opt/bin/steward", "codex", "/wt/my job", argv, idx, "/state/prompts/job-1.md")
	if err != nil {
		t.Fatal(err)
	}
	want := `/opt/bin/steward worker run --cli codex --dir '/wt/my job' -- codex -m gpt-6.1-sol "$(cat /state/prompts/job-1.md)"`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	argv, idx, _ = StartArgv("claude", ModeTerminal, "claude-opus-5-5", "x")
	got, _ = TabCommand("/s", "claude", "/wt", argv, idx, "/p/it's.md")
	if !strings.HasSuffix(got, `-- claude --model claude-opus-5-5 "$(cat '/p/it'\''s.md')"`) {
		t.Fatalf("claude 탭 명령: %s", got)
	}
	if _, err := TabCommand("/s", "codex", "/wt\nx", argv, idx, "/p"); !errors.Is(err, ErrStartUnsupported) {
		t.Fatalf("줄바꿈 경로: err = %v", err)
	}
}

func TestTerminalLauncher(t *testing.T) {
	cmd := `/s worker run --cli codex --dir /wt -- codex -m m "$(cat '/p/a\b.md')"`
	rex := TerminalLauncher(TerminalRex, "worker:job", "/wt", cmd)
	if rex[0] != "osascript" || rex[1] != "-e" {
		t.Fatalf("rex: %q", rex)
	}
	wantLine := `set s to new session named "worker:job" at "/wt" running "/s worker run --cli codex --dir /wt -- codex -m m \"$(cat '/p/a\\b.md')\""`
	if !strings.Contains(rex[2], wantLine) || !strings.HasPrefix(rex[2], `tell application "Rex Beta"`) {
		t.Fatalf("AppleScript:\n%s", rex[2])
	}
	gh := TerminalLauncher(TerminalGhostty, "worker:job", "/wt", cmd)
	want := []string{"open", "-na", GhosttyApp, "--args", "--title=worker:job", "--working-directory=/wt", "-e", "/bin/zsh", "-lic", cmd}
	if !reflect.DeepEqual(gh, want) {
		t.Fatalf("ghostty: %q", gh)
	}
}

func TestChooseTerminal(t *testing.T) {
	both := func(string) bool { return true }
	onlyGhostty := func(p string) bool { return p == GhosttyApp }
	none := func(string) bool { return false }
	for _, tc := range []struct {
		env    string
		exists func(string) bool
		want   string
	}{
		{"", both, TerminalRex},
		{"rex", onlyGhostty, TerminalGhostty},
		{"ghostty", both, TerminalGhostty},
	} {
		if got, err := ChooseTerminal(tc.env, tc.exists); err != nil || got != tc.want {
			t.Errorf("env=%q: got %q err %v", tc.env, got, err)
		}
	}
	if _, err := ChooseTerminal("", none); err == nil {
		t.Error("앱이 없으면 오류여야 함")
	}
	if _, err := ChooseTerminal("iterm", both); !errors.Is(err, ErrStartUnsupported) {
		t.Errorf("모르는 터미널: %v", err)
	}
}

func TestStartArgvCursor(t *testing.T) {
	argv, idx, err := StartArgv("cursor", ModeHeadless, "gpt-6.2-sol-high", "do it")
	want := "cursor-agent -p do it --model gpt-6.2-sol-high --force --sandbox enabled --trust --output-format text"
	if err != nil || strings.Join(argv, " ") != want || argv[idx] != "do it" {
		t.Fatalf("headless = %q %d %v", argv, idx, err)
	}
	argv, idx, err = StartArgv("cursor", ModeTerminal, "claude-opus-5-5-high", "do it")
	if err != nil || strings.Join(argv, " ") != "cursor-agent --model claude-opus-5-5-high do it" || argv[idx] != "do it" {
		t.Fatalf("terminal = %q %d %v", argv, idx, err)
	}
	if err := CheckCommand("cursor", argv, nil); err != nil {
		t.Fatalf("조립한 명령은 worker run 검사를 통과해야 함: %v", err)
	}
}
