package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestStewardOpenWorker는 scripts/steward-open worker가 steward worker start --mode terminal로 넘기는지 확인한다.
// 실제 steward 대신 받은 인자를 찍는 가짜 steward를 PATH 앞에 둔다(zsh가 없으면 건너뜀).
func TestStewardOpenWorker(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh가 없습니다")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "steward-open"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(zsh, "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("zsh -n: %v %s", err, out)
	}
	bin := t.TempDir()
	writeScript(t, bin, "steward", `for a in "$@"; do printf '[%s]' "$a"; done; echo`)
	run := func(args ...string) (string, error) {
		cmd := exec.Command(zsh, append([]string{script}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+basePath(t), "STEWARD_TERMINAL=")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"worker", "job", "--prompt-file", "/s/notes/a b.md"}, "[worker][start][job][--prompt-file][/s/notes/a b.md][--mode][terminal]\n"},
		{[]string{"worker", "job", "--dry-run", "--prompt-file=/s/notes/x.md"}, "[worker][start][job][--prompt-file][/s/notes/x.md][--mode][terminal][--dry-run]\n"},
		{[]string{"worker", "job", "--prompt-file", "job/task.md"}, "[worker][start][job][--prompt-file][job/task.md][--mode][terminal]\n"},
		{[]string{"worker", "job", "--terminal", "mine", "--prompt-file", "job/task.md"}, "[worker][start][job][--prompt-file][job/task.md][--mode][terminal][--terminal][mine]\n"},
		{[]string{"--terminal=mine", "worker", "job", "--prompt-file", "job/task.md"}, "[worker][start][job][--prompt-file][job/task.md][--mode][terminal][--terminal][mine]\n"},
		{[]string{"worker", "job", "--prompt-file=notes/job/task.md"}, "[worker][start][job][--prompt-file][notes/job/task.md][--mode][terminal]\n"},
		{[]string{"worker", "job", "--prompt-file", "~/notes/job/task.md"}, "[worker][start][job][--prompt-file][~/notes/job/task.md][--mode][terminal]\n"},
	} {
		if out, err := run(tc.args...); err != nil || out != tc.want {
			t.Errorf("%v: err=%v out=%q want %q", tc.args, err, out, tc.want)
		}
	}
	for _, args := range [][]string{
		{"worker", "job"},
		{"worker", "job", "codex"},
		{"worker", "Bad_Slug", "--prompt-file", "/x"},
		{"worker", "job", "--prompt-file"},
		{"worker", "job", "--prompt-file", "job/task.md", "--terminal"},
		{"worker", "job", "--prompt-file", "job/task.md", "--terminal="},
	} {
		out, err := run(args...)
		if err == nil || !strings.Contains(out, "steward-open:") || strings.Contains(out, "[start]") {
			t.Errorf("%v: 거부해야 함 err=%v out=%q", args, err, out)
		}
	}
}

// TestStewardOpenTabs는 steward-open의 관리 세션·대시보드 열기가 steward terminal launcher가 돌려준
// 명령(인자마다 NUL로 끝남)을 인자 그대로 실행하는지 확인한다. 빈 인자와 공백·따옴표도 그대로 넘어가야 한다.
func TestStewardOpenTabs(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh가 없습니다")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "steward-open"))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	rec := filepath.Join(t.TempDir(), "launched")
	term := writeScript(t, bin, "fake-term", `for a in "$@"; do printf '[%s]' "$a"; done >> '`+rec+`'; echo >> '`+rec+`'`)
	// 가짜 steward: terminal launcher --title T --dir D -- CMD 를 받아 fake-term 명령을 NUL로 끝내 돌려준다.
	writeScript(t, bin, "steward", `[ "$1 $2 $3 $5 $7" = "terminal launcher --title --dir --" ] || { echo "bad: $*" >&2; exit 2; }
printf '%s\0' '`+term+`' "$4" "$6" "" "$8"`)
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "my repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		cmd := exec.Command(zsh, append([]string{script}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+basePath(t), "HOME="+home)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(repo); err != nil {
		t.Fatalf("관리 세션 열기: %v %s", err, out)
	}
	if out, err := run("status", repo); err != nil {
		t.Fatalf("대시보드 열기: %v %s", err, out)
	}
	data, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	// steward-open은 ${repo:A}로 심볼릭 링크를 푼 경로를 넘긴다(macOS의 /var → /private/var).
	if repo, err = filepath.EvalSymlinks(repo); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(home, ".config", "steward", "claude-settings.json")
	want := "[steward:my repo][" + repo + "][][claude --settings " + settings + "]\n" +
		"[steward-status:my repo][" + repo + "][][steward status --watch]\n" +
		"[steward-status][" + repo + "][][steward status --watch]\n"
	if string(data) != want {
		t.Fatalf("실행한 명령:\n%s\nwant:\n%s", data, want)
	}
	// 관리 세션·대시보드 경로도 이름을 launcher에 인자로 넘긴다.
	writeScript(t, bin, "steward", `[ "$1 $2 $3 $4 $5 $7 $9" = "terminal launcher --terminal mine --title --dir --" ] || { echo "bad: $*" >&2; exit 2; }
printf '%s\0' '`+term+`' "$6" "$8" "" "${10}"`)
	if out, err := run("status", repo, "--terminal", "mine"); err != nil {
		t.Fatalf("터미널 이름 전달: %v %s", err, out)
	}
	if out, err := run("--terminal=mine", repo); err != nil {
		t.Fatalf("관리 세션 터미널 이름 전달: %v %s", err, out)
	}

	// steward가 실패하면 아무것도 실행하지 않고 멈춘다.
	writeScript(t, bin, "steward", `echo "설정 오류" >&2; exit 1`)
	if out, err := run(repo); err == nil || !strings.Contains(out, "steward-open:") {
		t.Fatalf("steward 실패인데 성공: %s", out)
	}
}
