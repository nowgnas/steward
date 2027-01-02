package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

// TestWorkerEffort는 worker add·update --effort가 기록되고, claude 헤드리스 worker start가 여러 줄 지시문과 함께
// --effort를 --allowedTools 앞에 넘기며, 지원하지 않는 CLI·모드는 dry-run과 실행 전에 경고하고, 잘못된 값은 거부하는지 본다.
func TestWorkerEffort(t *testing.T) {
	_, _, prompt := startEnv(t)

	// 지정하지 않은 기록은 지금과 같은 명령이다.
	code, before, stderr := runStart(nil, "job2", "--prompt-file", prompt, "--dry-run")
	if code != exitOK || strings.Contains(before, "--effort") || strings.Contains(before, "effort:") {
		t.Fatalf("effort 없는 기록: code=%d stderr=%q\n%s", code, stderr, before)
	}

	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--effort", "high"); code != exitOK {
		t.Fatalf("update --effort high: %s", stderr)
	}
	code, out, stderr := runStart(nil, "job2", "--prompt-file", prompt, "--dry-run")
	if code != exitOK || stderr != "" || !strings.Contains(out, "effort:    high (워커 기록, --effort)\n") {
		t.Fatalf("code=%d stderr=%q\n%s", code, stderr, out)
	}
	if !regexp.MustCompile(`' --model claude-sonnet-5-5 --permission-mode acceptEdits (--session-id \S+ )?--effort high (--session-id \S+ )?--allowedTools `).MatchString(out) {
		t.Fatalf("--effort가 --allowedTools 앞에 없음:\n%s", out)
	}
	if strings.Replace(strings.Replace(out, "effort:    high (워커 기록, --effort)\n", "", 1), "--effort high ", "", 1) != before {
		t.Fatalf("effort 말고 다른 부분이 바뀜:\nbefore:\n%s\nafter:\n%s", before, out)
	}

	// 기록을 지우면 원래 명령으로 돌아간다.
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--effort", "default", "--json"); code != exitOK {
		t.Fatalf("update --effort default: %s", stderr)
	}
	if code, out, _ := runStart(nil, "job2", "--prompt-file", prompt, "--dry-run"); code != exitOK || out != before {
		t.Fatalf("default로 지운 뒤 명령:\n%s", out)
	}

	// codex와 claude terminal은 넘기지 않고 경고한다.
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job", "--effort", "max"); code != exitOK {
		t.Fatalf("codex update --effort: %s", stderr)
	}
	code, out, _ = runStart(nil, "job", "--prompt-file", prompt, "--dry-run")
	if code != exitOK || !strings.Contains(out, "effort:    경고: effort max는 codex headless에서 넘기지 않습니다") || strings.Contains(out, "--effort") {
		t.Fatalf("codex dry-run 경고:\n%s", out)
	}
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--effort", "low"); code != exitOK {
		t.Fatalf("%s", stderr)
	}
	code, out, _ = runStart(nil, "job2", "--prompt-file", prompt, "--mode", "terminal", "--dry-run")
	if code != exitOK || !strings.Contains(out, "claude terminal에서 넘기지 않습니다") || strings.Contains(out, "--effort") {
		t.Fatalf("claude terminal dry-run 경고:\n%s", out)
	}

	// 잘못된 값은 사용법 오류이고 기록을 바꾸지 않는다.
	for _, args := range [][]string{
		{"worker", "update", "job2", "--effort", "extreme"},
		{"worker", "update", "job2", "--effort", ""},
	} {
		if code, _, _ := runAt(fixedNow, args...); code != exitUsage {
			t.Errorf("%v: code=%d, want %d", args, code, exitUsage)
		}
	}
	code, out, _ = runAt(fixedNow, "worker", "list", "--json")
	if code != exitOK || !strings.Contains(out, `"effort":"low"`) && !strings.Contains(out, `"effort": "low"`) {
		t.Fatalf("잘못된 값이 기록을 바꿈: %s", out)
	}
}

// TestWorkerEffortHeadlessRun은 effort를 기록한 claude 워커를 실제로 띄우면(헤드리스) 여러 줄 지시문과 함께
// --effort가 그대로 넘어가는지 본다.
func TestWorkerEffortHeadlessRun(t *testing.T) {
	_, bin, prompt := startEnv(t)
	writeScript(t, bin, "claude", `for a in "$@"; do printf '[%s]\n' "$a"; done; echo 'STEWARD_RESULT: {"status":"done","reason":"ok","remaining":"","evidence":"none"}'`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--effort", "xhigh"); code != exitOK {
		t.Fatalf("%s", stderr)
	}
	if code, _, stderr := runStart(nil, "job2", "--prompt-file", prompt); code != exitOK {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "logs", "job2.log"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if !strings.Contains(log, "[--permission-mode]\n[acceptEdits]\n[--effort]\n[xhigh]\n") || !strings.Contains(log, "## 목표") {
		t.Fatalf("--effort xhigh가 넘어가지 않음:\n%s", log)
	}
}

// TestWorkerAddEffort는 worker add --effort가 `--effort 값`·`--effort=값` 두 형식 모두에서 허용 값 전부를 기록하고,
// 허용하지 않는 값은 사용법 오류로 거부하며 워커 기록을 만들지 않는지 본다.
func TestWorkerAddEffort(t *testing.T) {
	wt, _, _ := startEnv(t)
	for _, e := range []string{"low", "medium", "high", "xhigh", "max"} {
		for _, form := range []struct {
			name string
			args []string
		}{
			{"sep", []string{"--effort", e}},
			{"eq", []string{"--effort=" + e}},
		} {
			slug := "add-" + e + "-" + form.name
			args := append([]string{"worker", "add", slug, "--cli", "claude", "--worktree", wt}, form.args...)
			if code, _, stderr := runAt(fixedNow, args...); code != exitOK {
				t.Fatalf("%v: code=%d stderr=%q", args, code, stderr)
			}
			if got := workerRecord(t, slug).Effort; got != e {
				t.Fatalf("%v: 기록된 effort=%q, want %q", args, got, e)
			}
		}
	}
	// 지정하지 않으면 기록하지 않는다.
	if code, _, stderr := runAt(fixedNow, "worker", "add", "add-none", "--cli", "claude", "--worktree", wt); code != exitOK {
		t.Fatalf("effort 없는 add: %s", stderr)
	}
	if got := workerRecord(t, "add-none").Effort; got != "" {
		t.Fatalf("effort 없는 add가 %q를 기록함", got)
	}

	for i, args := range [][]string{
		{"--effort", "extreme"},
		{"--effort=extreme"},
		{"--effort", ""},
		{"--effort="},
		{"--effort", "HIGH"},
		{"--effort", "default"}, // default는 update에서 기록을 지울 때만 쓴다
		{"--effort", " low"},
	} {
		slug := fmt.Sprintf("bad%d", i)
		full := append([]string{"worker", "add", slug, "--cli", "claude", "--worktree", wt}, args...)
		code, _, stderr := runAt(fixedNow, full...)
		if code != exitUsage || !strings.Contains(stderr, "--effort 값이 잘못되었습니다") {
			t.Errorf("%v: code=%d stderr=%q, want %d", full, code, stderr, exitUsage)
		}
		list, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorkers()
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range list {
			if w.Slug == slug {
				t.Errorf("%v: 거부했는데 기록이 남음: %+v", full, w)
			}
		}
	}
}

// TestWorkerEffortUnsupportedRunWarns는 effort를 기록한 워커를 effort를 넘길 수 없는 CLI·모드로 실제로 띄우면
// (dry-run 아님) 워커를 실행하기 전에 stderr로 경고하고, 실행 명령에는 --effort를 넣지 않는지 본다.
// agy는 worker start 자체를 받지 않으므로 경고 없이 사용법 오류로 끝나야 한다.
func TestWorkerEffortUnsupportedRunWarns(t *testing.T) {
	const okLine = `echo 'STEWARD_RESULT: {"status":"done","reason":"ok","remaining":"","evidence":"none"}'`
	headless := []struct{ name, cli, bin, slug string }{
		{"codex headless", "codex", "codex", "job"},
		{"cursor headless", "cursor", "cursor-agent", "cur"},
	}
	for _, tc := range headless {
		t.Run(tc.name, func(t *testing.T) {
			wt, bin, prompt := startEnv(t)
			codexRoot(t)
			marker := filepath.Join(t.TempDir(), "ran")
			writeScript(t, bin, tc.bin, `for a in "$@"; do printf '[%s]\n' "$a"; done; : > "`+marker+`"; `+okLine)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
			if tc.slug != "job" {
				if code, _, stderr := runAt(fixedNow, "worker", "add", tc.slug, "--cli", tc.cli, "--model", "auto", "--worktree", wt); code != exitOK {
					t.Fatalf("worker add %s: %s", tc.cli, stderr)
				}
			}
			if code, _, stderr := runAt(fixedNow, "worker", "update", tc.slug, "--effort", "max"); code != exitOK {
				t.Fatalf("update --effort: %s", stderr)
			}
			warnedBeforeRun := false
			stderr := &onWrite{match: "effort max는 " + tc.cli + " headless에서 넘기지 않습니다", fn: func() {
				_, err := os.Stat(marker)
				warnedBeforeRun = os.IsNotExist(err)
			}}
			var stdout bytes.Buffer
			a := startApp(&stdout, nil)
			a.stderr = stderr
			code := a.run([]string{"worker", "start", tc.slug, "--prompt-file", prompt})
			if code != exitOK || !stderr.done {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("가짜 워커가 실행되지 않음: %v", err)
			}
			if !warnedBeforeRun {
				t.Fatalf("경고가 워커 실행 뒤에 나옴: stderr=%q", stderr.String())
			}
			if !strings.Contains(stderr.String(), "steward: 경고: effort max는 "+tc.cli+" headless에서 넘기지 않습니다") {
				t.Fatalf("stderr=%q", stderr.String())
			}
			log, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "logs", tc.slug+".log"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(log), "[--effort]") || strings.Contains(string(log), "[max]") {
				t.Fatalf("지원하지 않는 CLI에 --effort가 넘어감:\n%s", log)
			}
		})
	}

	for _, tc := range []struct{ name, cli, slug string }{
		{"claude terminal", "claude", "job2"},
		{"codex terminal", "codex", "job"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, prompt := startEnv(t)
			codexRoot(t)
			t.Setenv("STEWARD_TERMINAL", "")
			if code, _, stderr := runAt(fixedNow, "worker", "update", tc.slug, "--effort", "low"); code != exitOK {
				t.Fatalf("update --effort: %s", stderr)
			}
			var stdout, stderr bytes.Buffer
			a := startApp(&stdout, &stderr)
			a.appExists = func(string) bool { return true }
			a.sessionWait = 10 * time.Millisecond
			warning := "steward: 경고: effort low는 " + tc.cli + " terminal에서 넘기지 않습니다"
			var launched []string
			warnedBeforeRun := false
			a.launch = func(argv []string) ([]byte, error) {
				launched = argv
				warnedBeforeRun = strings.Contains(stderr.String(), warning)
				return nil, nil
			}
			code := a.run([]string{"worker", "start", tc.slug, "--prompt-file", prompt, "--mode", "terminal"})
			if code != exitOK || launched == nil {
				t.Fatalf("code=%d launched=%v stdout=%q stderr=%q", code, launched, stdout.String(), stderr.String())
			}
			if !warnedBeforeRun {
				t.Fatalf("탭을 열기 전에 경고하지 않음: stderr=%q", stderr.String())
			}
			if strings.Contains(strings.Join(launched, " "), "--effort") {
				t.Fatalf("terminal 탭 명령에 --effort가 들어감: %v", launched)
			}
		})
	}

	t.Run("agy", func(t *testing.T) {
		wt, bin, prompt := startEnv(t)
		marker := filepath.Join(t.TempDir(), "ran")
		writeScript(t, bin, "agy", `: > "`+marker+`"`)
		t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
		if code, _, stderr := runAt(fixedNow, "worker", "add", "agyjob", "--cli", "agy", "--effort", "high", "--worktree", wt); code != exitOK {
			t.Fatalf("worker add agy: %s", stderr)
		}
		code, _, stderr := runStart(nil, "agyjob", "--prompt-file", prompt)
		if code != exitUsage || strings.Contains(stderr, "effort") {
			t.Fatalf("code=%d stderr=%q", code, stderr)
		}
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("agy 워커가 실행됨")
		}
	})
}
