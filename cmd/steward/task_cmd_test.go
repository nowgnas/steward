package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
)

func writeTaskFile(t *testing.T, slug, body string) string {
	t.Helper()
	dir := filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes", slug)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "task.md")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runTaskCheck(args ...string) (int, string, string) {
	var stdout, stderr strings.Builder
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr}
	code := a.run(append([]string{"task", "check"}, args...))
	return code, stdout.String(), stderr.String()
}

func TestTaskCheckAcceptance(t *testing.T) {
	workerEnv(t)
	body := strings.TrimSpace("# t\n\n## 목표\nx\n\n## 범위\ny\n\n## 완료 기준\nz\n\n## 검증 명령\n`go test ./...`\n\n## 멈출 조건\nask\n")
	writeTaskFile(t, "job", body)
	code, out, stderr := runTaskCheck("job")
	if code != exitOK || stderr != "" || !strings.Contains(out, "경고 없음") {
		t.Fatalf("code=%d stderr=%q\n%s", code, stderr, out)
	}
}

func TestTaskCheckMissingAndJSON(t *testing.T) {
	workerEnv(t)
	writeTaskFile(t, "job", "## 목표\na\n\n## 범위\nb\n\n## 멈출 조건\nc\n")
	code, out, stderr := runTaskCheck("job")
	if code != exitOK || !strings.Contains(out, "완료 기준") || !strings.Contains(out, "검증 명령") {
		t.Fatalf("code=%d stderr=%q\n%s", code, stderr, out)
	}
	code, out, stderr = runTaskCheck("job", "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("json: code=%d stderr=%q", code, stderr)
	}
	var got taskCheckOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || got.Slug != "job" || got.CheckedTools || len(got.Warnings) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestTaskCheckToolWarning(t *testing.T) {
	wt, bin, _ := startEnv(t)
	_ = wt
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	body := strings.TrimSpace("# t\n\n## 목표\nx\n\n## 범위\ny\n\n## 완료 기준\nz\n\n## 검증 명령\n`make e2e`\n\n## 멈출 조건\nask\n")
	writeTaskFile(t, "job2", body)
	code, out, stderr := runTaskCheck("job2", "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(out, `"kind":"tool"`) || !strings.Contains(out, "make e2e") || !strings.Contains(out, `"checkedTools":true`) {
		t.Fatalf("out=%s", out)
	}
}

func TestTaskCheckInvalidSlugAndMissingFile(t *testing.T) {
	workerEnv(t)
	if err := os.MkdirAll(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runTaskCheck("bad slug"); code != exitUsage {
		t.Fatalf("slug code=%d", code)
	}
	if code, _, stderr := runTaskCheck("nope"); code != exitError || !strings.Contains(stderr, "지시문") {
		t.Fatalf("missing code=%d stderr=%q", code, stderr)
	}
}

func TestTaskCheckBadPromptUsage(t *testing.T) {
	workerEnv(t)
	writeTaskFile(t, "job", "")
	if code, _, stderr := runTaskCheck("job"); code != exitUsage || !strings.Contains(stderr, "비어 있습니다") {
		t.Fatalf("empty prompt code=%d stderr=%q", code, stderr)
	}
}

func TestTaskCheckVerificationEndedByRefsLabel(t *testing.T) {
	workerEnv(t)
	body := strings.TrimSpace("## 목표\na\n\n## 범위\nb\n\n## 완료 기준\nc\n\n## 검증 명령\n\nRefs: internal/foo.go\n\n## 멈출 조건\nask")
	writeTaskFile(t, "job", body)
	code, out, stderr := runTaskCheck("job")
	if code != exitOK || stderr != "" || !strings.Contains(out, "검증 명령") {
		t.Fatalf("code=%d stderr=%q\n%s", code, stderr, out)
	}
}

func TestTaskCheckLookupWorkerFailsStillWarns(t *testing.T) {
	_, _, _ = startEnv(t)
	store := state.Open(os.Getenv("STEWARD_STATE_DIR"))
	if err := store.UpdateWorkers(func(ws []state.Worker) ([]state.Worker, error) {
		for i := range ws {
			if ws[i].Slug == "job2" {
				ws[i].Worktree = filepath.Join(t.TempDir(), "gone-worktree")
			}
		}
		return ws, nil
	}); err != nil {
		t.Fatal(err)
	}
	body := strings.TrimSpace("## 목표\na\n\n## 범위\nb\n\n## 멈출 조건\nc")
	writeTaskFile(t, "job2", body)
	code, out, stderr := runTaskCheck("job2")
	if code != exitOK || stderr != "" {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	// 워커 기록은 있으므로 "기록 없음"이 아니라 worktree 확인 실패를 사유로 보인다.
	if !strings.Contains(out, "worktree를 확인하지 못해") || strings.Contains(out, "워커 기록이 없어") {
		t.Fatalf("should skip tool check with worktree reason:\n%s", out)
	}
	if code, js, _ := runApp("", "task", "check", "job2", "--json"); code != exitOK || !strings.Contains(js, `"toolsSkipReason":"worktree_unavailable"`) {
		t.Fatalf("json skip reason: code=%d %s", code, js)
	}
	if !strings.Contains(out, "완료 기준") || !strings.Contains(out, "검증 명령") {
		t.Fatalf("want section warnings:\n%s", out)
	}
}

func TestWorkerStartDryRunTaskCheckNoDuplicateToolWarning(t *testing.T) {
	_, _, prompt := startEnv(t)
	body := strings.TrimSpace("# t\n\n## 목표\nx\n\n## 범위\ny\n\n## 완료 기준\nz\n\n## 검증 명령\n`make e2e`\n\n## 멈출 조건\nask\n")
	if err := os.WriteFile(prompt, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runStart(nil, "job2", "--prompt-file", prompt, "--dry-run")
	if code != exitOK {
		t.Fatalf("code=%d stderr=%s", code, stderr)
	}
	toolWarns := strings.Count(out, "지시문의 검증 명령")
	if toolWarns != 1 {
		t.Fatalf("tool warning count=%d\n%s", toolWarns, out)
	}
	if strings.Count(out, "목표 섹션") != 0 {
		t.Fatalf("unexpected section warning:\n%s", out)
	}
	// incomplete prompt: tool warning only under tools, section warnings under 지시문
	incomplete := strings.TrimSpace("# t\n\n## 목표\nx\n")
	if err := os.WriteFile(prompt, []byte(incomplete), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr = runStart(nil, "job2", "--prompt-file", prompt, "--dry-run")
	if code != exitOK {
		t.Fatalf("code=%d stderr=%s", code, stderr)
	}
	if strings.Count(out, "지시문의 검증 명령") != 0 {
		t.Fatalf("should not duplicate tool warnings when none in prompt:\n%s", out)
	}
	if strings.Count(out, "범위 섹션") == 0 {
		t.Fatalf("want section warnings:\n%s", out)
	}
}

func TestWorkerStartRealStartUnchangedByTaskCheck(t *testing.T) {
	_, bin, prompt := startEnv(t)
	writeScript(t, bin, "claude", "exit 0\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	incomplete := "## 목표\nonly\n"
	if err := os.WriteFile(prompt, []byte(incomplete), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runStart(nil, "job2", "--prompt-file", prompt)
	if code != exitOK {
		t.Fatalf("start should not be blocked: code=%d stderr=%s", code, stderr)
	}
	if strings.Contains(stderr, "목표 섹션") {
		t.Fatalf("task check warnings on real start: %s", stderr)
	}
}
