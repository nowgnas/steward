package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runStart(appExists func(string) bool, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr,
		now: func() time.Time { return fixedNow }, appExists: appExists}
	code := a.run(append([]string{"worker", "start"}, args...))
	return code, stdout.String(), stderr.String()
}

// startEnv는 worktree "job"(codex, 모델 없음)·"job2"(claude, 모델 기록)의 워커 기록과 notes/ 아래 지시문을 만든다.
func startEnv(t *testing.T) (wt, bin, prompt string) {
	t.Helper()
	wt, bin = workerEnv(t)
	repo := filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	if code, _, stderr := runApp("", "wt", "create", "job2", "--repo", repo); code != exitOK {
		t.Fatalf("wt create job2: %s", stderr)
	}
	for _, args := range [][]string{
		{"worker", "add", "job", "--cli", "codex"},
		{"worker", "add", "job2", "--cli", "claude", "--model", "claude-sonnet-5-5"},
	} {
		if code, _, stderr := runAt(fixedNow, args...); code != exitOK {
			t.Fatalf("%v: %s", args, stderr)
		}
	}
	notes := filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	prompt = filepath.Join(notes, "job.md")
	if err := os.WriteFile(prompt, []byte("# 작업\n'인용' \"따옴표\" $(rm -rf /) 줄바꿈\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return wt, bin, prompt
}

// TestWorkerStartDryRun은 codex·claude × headless·terminal 조립 결과와 모델 폴백, 실행하지 않음을 확인한다.
func TestWorkerStartDryRun(t *testing.T) {
	_, _, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	onlyGhostty := func(p string) bool { return strings.Contains(p, "Ghostty") }
	all := func(string) bool { return true }

	cases := []struct {
		name   string
		exists func(string) bool
		args   []string
		want   []string
	}{
		{"codex headless 모델 폴백", nil, []string{"job", "--prompt-file", prompt, "--dry-run"}, []string{
			"모델:     gpt-6.1-sol (출처: route 추천(default))",
			"명령:     codex exec -m gpt-6.1-sol --sandbox workspace-write '# 작업\n'\\''인용'\\'' \"따옴표\" $(rm -rf /) 줄바꿈'",
			"로그:     " + filepath.Join(stateDir, "logs", "job.log"),
		}},
		{"claude headless 기록 모델", nil, []string{"job2", "--prompt-file", prompt, "--mode", "headless", "--dry-run"}, []string{
			"모델:     claude-sonnet-5-5 (출처: 워커 기록)",
			"명령:     claude -p '# 작업",
			"줄바꿈' --model claude-sonnet-5-5 --permission-mode acceptEdits",
		}},
		{"codex terminal Rex", all, []string{"job", "--prompt-file", prompt, "--mode", "terminal", "--dry-run"}, []string{
			"모드:     terminal (rex)",
			"worker run --cli codex --dir ",
			`-- codex -m gpt-6.1-sol "$(cat '` + filepath.Join(stateDir, "prompts", "job-<실행 시각>.md") + `')"`,
			"실행기:   osascript -e ",
			"Rex Beta",
		}},
		{"claude terminal Ghostty 폴백", onlyGhostty, []string{"job2", "--dry-run", "--prompt-file", prompt, "--mode", "terminal"}, []string{
			"모드:     terminal (ghostty)",
			`-- claude --model claude-sonnet-5-5 "$(cat '`,
			"실행기:   open -na /Applications/Ghostty.app --args --title=worker:job2",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runStart(tc.exists, tc.args...)
			if code != exitOK {
				t.Fatalf("code=%d stderr=%q", code, stderr)
			}
			t.Logf("dry-run 출력:\n%s", out)
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("출력에 %q 없음:\n%s", w, out)
				}
			}
		})
	}
	// dry-run은 로그·지시문 사본을 만들지 않는다.
	for _, d := range []string{"logs", "prompts"} {
		if _, err := os.Stat(filepath.Join(stateDir, d)); !os.IsNotExist(err) {
			t.Errorf("dry-run이 %s를 만들었습니다: %v", d, err)
		}
	}
}

func TestWorkerStartRejects(t *testing.T) {
	wt, _, prompt := startEnv(t)
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	outside := filepath.Join(t.TempDir(), "p.md")
	os.WriteFile(outside, []byte("x"), 0o600)
	inState := filepath.Join(stateDir, "workers.json")
	inWorktree := filepath.Join(wt, "p.md")
	os.WriteFile(inWorktree, []byte("x"), 0o600)
	if code, _, stderr := runAt(fixedNow, "worker", "add", "agyjob", "--cli", "agy", "--worktree", wt); code != exitOK {
		t.Fatalf("worker add agy: %s", stderr)
	}
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"notes 밖 파일", []string{"job", "--prompt-file", outside, "--dry-run"}, exitUsage},
		{"상태 폴더의 다른 파일", []string{"job", "--prompt-file", inState, "--dry-run"}, exitUsage},
		{"worktree 안 파일", []string{"job", "--prompt-file", inWorktree, "--dry-run"}, exitUsage},
		{"..로 빠져나감", []string{"job", "--prompt-file", filepath.Join(stateDir, "notes", "..", "workers.json"), "--dry-run"}, exitUsage},
		{"--prompt-file 없음", []string{"job", "--dry-run"}, exitUsage},
		{"모르는 모드", []string{"job", "--prompt-file", prompt, "--mode", "bg"}, exitUsage},
		{"agy는 지원 안 함", []string{"agyjob", "--prompt-file", prompt, "--dry-run"}, exitUsage},
		{"기록 없는 워커", []string{"nope", "--prompt-file", prompt, "--dry-run"}, exitError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code, _, stderr := runStart(nil, tc.args...); code != tc.want {
				t.Fatalf("code=%d, want %d (stderr=%q)", code, tc.want, stderr)
			}
		})
	}
}

// TestWorkerStartHeadless는 headless 실행이 worker run 경로로 worktree에서 워커를 돌리고, 출력은 로그에 남기며,
// 모델 미지원 오류를 한도와 구분해 알리는지(쿨다운 기록 없음) 확인한다.
func TestWorkerStartHeadless(t *testing.T) {
	_, bin, prompt := startEnv(t)
	writeScript(t, bin, "codex", `pwd; for a in "$@"; do printf '[%s]\n' "$a"; done
echo "The 'gpt-6.1-sol' model is not supported when using Codex with a ChatGPT account." >&2; exit 1`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	stateDir := os.Getenv("STEWARD_STATE_DIR")

	code, out, stderr := runStart(nil, "job", "--prompt-file", prompt)
	if code != 1 {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "codex 모델 오류") || !strings.Contains(stderr, "steward worker update job --model") || strings.Contains(stderr, "쿨다운을 기록했습니다") {
		t.Fatalf("모델 오류 안내가 없습니다: %q", stderr)
	}
	logPath := filepath.Join(stateDir, "logs", "job.log")
	if !strings.Contains(out, logPath) || !strings.Contains(out, "종료 코드 1") {
		t.Fatalf("stdout=%q", out)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	for _, w := range []string{"[exec]\n[-m]\n[gpt-6.1-sol]\n[--sandbox]\n[workspace-write]\n[# 작업\n'인용' \"따옴표\" $(rm -rf /) 줄바꿈]", "/job\n", "model is not supported", "=== 종료 코드 1 ==="} {
		if !strings.Contains(log, w) {
			t.Errorf("로그에 %q 없음:\n%s", w, log)
		}
	}
	if limits, err := os.ReadFile(filepath.Join(stateDir, "limits.json")); err == nil && strings.Contains(string(limits), "codex") {
		t.Fatalf("모델 미지원은 쿨다운으로 기록하지 않아야 함: %s", limits)
	}
	if ev, _ := readEvents(t); !strings.Contains(ev, "모델 미지원") {
		t.Fatalf("이벤트에 모델 미지원이 없습니다: %s", ev)
	}
}
