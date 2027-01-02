package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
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
