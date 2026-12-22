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
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+basePath(t), "STEWARD_TERMINAL=ghostty")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"worker", "job", "--prompt-file", "/s/notes/a b.md"}, "[worker][start][job][--prompt-file][/s/notes/a b.md][--mode][terminal]\n"},
		{[]string{"worker", "job", "--dry-run", "--prompt-file=/s/notes/x.md"}, "[worker][start][job][--prompt-file][/s/notes/x.md][--mode][terminal][--dry-run]\n"},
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
	} {
		out, err := run(args...)
		if err == nil || !strings.Contains(out, "steward-open:") || strings.Contains(out, "[start]") {
			t.Errorf("%v: 거부해야 함 err=%v out=%q", args, err, out)
		}
	}
}
