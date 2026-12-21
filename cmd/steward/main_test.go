package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		{"route live", []string{"route", "--task", "impl", "--live"}, exitOK},
		{"route live table", []string{"route", "--table", "--live"}, exitUsage},
		{"route live 모르는 task", []string{"route", "--task", "deploy", "--live"}, exitUsage},
		{"route 모르는 하위 명령", []string{"route", "status"}, exitUsage},
		{"report 인자 없음", []string{"route", "report"}, exitUsage},
		{"report 모르는 cli", []string{"route", "report", "--cli", "gemini", "--status", "ok"}, exitUsage},
		{"report 모르는 상태", []string{"route", "report", "--cli", "claude", "--status", "busy"}, exitUsage},
		{"report ok에 reset", []string{"route", "report", "--cli", "claude", "--status", "ok", "--reset", "2026-12-21T06:00:00Z"}, exitUsage},
		{"report 위치 인자", []string{"route", "report", "x", "--cli", "claude", "--status", "ok"}, exitUsage},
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

var fixedNow = time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC) // 14:00 KST

func runAt(now time.Time, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, now: func() time.Time { return now }}
	code := a.run(args)
	return code, stdout.String(), stderr.String()
}

// TestRouteReportThenLive는 report로 남긴 쿨다운을 --live가 읽어 폴백을 고르고,
// 모든 후보가 쿨다운이면 종료 코드 3, 리셋 시각이 지나면 자동으로 풀리는지 확인한다.
func TestRouteReportThenLive(t *testing.T) {
	isolate(t)
	code, out, stderr := runAt(fixedNow, "route", "report", "--cli", "claude", "--status", "limited", "--reset", "2026-12-21T14:10:00+09:00")
	if code != exitOK || out != "claude 쿨다운 기록: 2026-12-21 14:10 KST까지\n" {
		t.Fatalf("report: code=%d out=%q stderr=%q", code, out, stderr)
	}

	code, out, _ = runAt(fixedNow, "route", "--task", "impl", "--live", "--json")
	var rec struct {
		Version     int    `json:"version"`
		CLI         string `json:"cli"`
		ReasonCode  string `json:"reasonCode"`
		Reason      string `json:"reason"`
		ModelSource string `json:"modelSource"`
	}
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatalf("JSON 아님: %q", out)
	}
	if code != exitOK || rec.Version != 1 || rec.CLI != "codex" || rec.ReasonCode != "cooldown" || rec.ModelSource != "default" ||
		rec.Reason != "claude 쿨다운(리셋 2026-12-21 14:10 KST)" {
		t.Fatalf("live: code=%d %+v", code, rec)
	}

	// codex도 막히면 impl 후보가 모두 쿨다운 → 종료 코드 3, 가장 빠른 해제(claude 14:10).
	if code, _, _ := runAt(fixedNow, "route", "report", "--cli", "codex", "--status", "limited"); code != exitOK {
		t.Fatalf("report codex: %d", code)
	}
	code, out, stderr = runAt(fixedNow, "route", "--task", "impl", "--live", "--json")
	if code != exitNoCLI || !strings.Contains(out, `"availableAt":"2026-12-21T05:10:00Z"`) || !strings.Contains(stderr, "2026-12-21 14:10 KST") {
		t.Fatalf("전체 쿨다운: code=%d out=%q stderr=%q", code, out, stderr)
	}
	// 종료 코드를 보지 않는 스크립트가 빈 CLI 이름을 쓰지 않도록 cli·model은 빠진다.
	for _, key := range []string{`"cli":`, `"model":`, `"modelSource":`} {
		if strings.Contains(strings.SplitN(out, `"skipped"`, 2)[0], key) {
			t.Fatalf("전체 쿨다운 JSON에 %s가 있으면 안 됨: %q", key, out)
		}
	}

	// 리셋 시각이 지나면 claude가 다시 고른다(codex는 기본 30분이라 아직 쿨다운).
	code, out, _ = runAt(fixedNow.Add(11*time.Minute), "route", "--task", "impl", "--live")
	if code != exitOK || !strings.Contains(out, "추천: claude") {
		t.Fatalf("리셋 후: code=%d out=%q", code, out)
	}

	// ok 보고는 쿨다운을 푼다.
	code, out, _ = runAt(fixedNow, "route", "report", "--cli", "codex", "--status", "ok", "--json")
	if code != exitOK || out != `{"version":1,"cli":"codex","status":"ok"}`+"\n" {
		t.Fatalf("ok report: code=%d out=%q", code, out)
	}
}

func TestRouteReportBadResetUsesDefault(t *testing.T) {
	isolate(t)
	for _, reset := range []string{"14:10", "2026-12-21T04:00:00Z"} {
		code, out, stderr := runAt(fixedNow, "route", "report", "--cli", "agy", "--status", "limited", "--reset", reset)
		if code != exitOK || out != "agy 쿨다운 기록: 2026-12-21 14:30 KST까지\n" || !strings.Contains(stderr, "기본 쿨다운") {
			t.Fatalf("%s: code=%d out=%q stderr=%q", reset, code, out, stderr)
		}
	}
}

func TestRouteReportUsesConfigCooldown(t *testing.T) {
	isolate(t)
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"cooldownMinutes": 90, "models": {"codex": "gpt-x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	code, out, _ := runAt(fixedNow, "route", "report", "--cli", "claude", "--status", "limited")
	if code != exitOK || out != "claude 쿨다운 기록: 2026-12-21 15:30 KST까지\n" {
		t.Fatalf("code=%d out=%q", code, out)
	}
	code, out, _ = runAt(fixedNow, "route", "--task", "impl", "--live")
	if code != exitOK || !strings.Contains(out, "추천: codex (gpt-x, 모델 출처 config)") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRouteLiveCorruptLimitsIsError(t *testing.T) {
	isolate(t)
	dir := os.Getenv("STEWARD_STATE_DIR")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "limits.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runAt(fixedNow, "route", "--task", "impl", "--live"); code != exitError || !strings.Contains(stderr, "corrupt-") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

func TestInvalidModelsConfigFailsAnyCommand(t *testing.T) {
	isolate(t)
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"models": {"gemini": "x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	code, _, stderr := runAt(fixedNow, "route", "report", "--cli", "claude", "--status", "ok")
	if code != exitError || !strings.Contains(stderr, "models") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

// workerEnv는 git 저장소와 steward worktree 하나를 만들고, 가짜 워커 CLI 스크립트를 쓸 폴더를 돌려준다.
func workerEnv(t *testing.T) (wtPath, binDir string) {
	t.Helper()
	isolate(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(t.TempDir(), "repo")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	code, out, stderr := runApp("", "wt", "create", "job", "--repo", repo, "--json")
	if code != exitOK {
		t.Fatalf("wt create: %d %s", code, stderr)
	}
	var res struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	return res.Path, t.TempDir()
}

// basePath는 git·sh만 있는 PATH다. 이 PC에 설치된 실제 claude·codex가 테스트에서 실행되지 않게 한다.
func basePath(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(git) + string(os.PathListSeparator) + "/bin"
}

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestWorkerRunRecordsLimit는 worker run이 한도 오류를 감지해 limits.json에 기록하고 --live가
// 그 CLI를 건너뛰며, 다음 성공 실행이 쿨다운을 푸는지 확인한다.
func TestWorkerRunRecordsLimit(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "claude", `echo "Claude usage limit reached" >&2; exit 1`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))

	code, _, stderr := runAt(fixedNow, "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude", "-p", "x")
	if code != 1 || !strings.Contains(stderr, "2026-12-21 14:30 KST까지 쿨다운") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	code, out, _ := runAt(fixedNow, "route", "--task", "impl", "--live")
	if code != exitOK || !strings.Contains(out, "추천: codex") {
		t.Fatalf("live: code=%d out=%q", code, out)
	}

	okDir := t.TempDir()
	writeScript(t, okDir, "claude", `pwd; exit 0`)
	t.Setenv("PATH", okDir+string(os.PathListSeparator)+basePath(t))
	code, out, stderr = runAt(fixedNow.Add(time.Minute), "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude")
	if code != exitOK || !strings.Contains(stderr, "쿨다운을 풀었습니다") {
		t.Fatalf("성공 실행: code=%d stderr=%q", code, stderr)
	}
	if real, _ := filepath.EvalSymlinks(wt); strings.TrimSpace(out) != real && strings.TrimSpace(out) != wt {
		t.Fatalf("worktree에서 실행해야 함: pwd=%q", out)
	}
	if code, out, _ := runAt(fixedNow.Add(time.Minute), "route", "--task", "impl", "--live"); code != exitOK || !strings.Contains(out, "추천: claude") {
		t.Fatalf("해제 후: code=%d out=%q", code, out)
	}
}

func TestWorkerRunPassesExitCodeWithoutLimit(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "codex", `echo "tests failed" >&2; exit 7`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	code, _, stderr := runAt(fixedNow, "worker", "run", "--cli", "codex", "--dir", wt, "--", "codex")
	if code != 7 || strings.Contains(stderr, "쿨다운") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	limits, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "limits.json"))
	if err == nil && strings.Contains(string(limits), "codex") {
		t.Fatalf("한도가 아니면 기록하지 않아야 함: %s", limits)
	}
}

// TestWorkerRunRejects는 hook 우회(임의 명령, 쓰기 가능한 폴더의 실행 파일)와 worktree 밖 실행을 막는지 확인한다.
func TestWorkerRunRejects(t *testing.T) {
	wt, bin := workerEnv(t)
	claude := writeScript(t, bin, "claude", `exit 0`)
	writeScript(t, bin, "sh-like", `exit 0`)
	notes := filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	writeScript(t, notes, "codex", `exit 0`)
	writeScript(t, wt, "agy", `exit 0`)
	path := basePath(t)
	repo := filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	cases := []struct {
		name string
		path string
		args []string
		want int
	}{
		{"하위 명령 없음", bin, []string{"worker"}, exitUsage},
		{"모르는 하위 명령", bin, []string{"worker", "list"}, exitUsage},
		{"--cli 없음", bin, []string{"worker", "run", "--", "claude"}, exitUsage},
		{"모르는 cli", bin, []string{"worker", "run", "--cli", "gemini", "--", "claude"}, exitUsage},
		{"명령 없음", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt}, exitUsage},
		{"절대 경로 명령", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt, "--", claude}, exitUsage},
		{"다른 실행 파일", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt, "--", "sh-like"}, exitUsage},
		{"claude --add-dir", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt, "--", "claude", "--add-dir", repo}, exitUsage},
		{"셸로 감싸기", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt, "--", "sh", "-c", "claude"}, exitUsage},
		{"상태 폴더(notes)의 실행 파일", notes, []string{"worker", "run", "--cli", "codex", "--dir", wt, "--", "codex"}, exitUsage},
		{"worktree 안의 실행 파일", wt, []string{"worker", "run", "--cli", "agy", "--dir", wt, "--", "agy"}, exitUsage},
		{"PATH에 없음", bin, []string{"worker", "run", "--cli", "codex", "--dir", wt, "--", "codex"}, exitError},
		{"상대 --dir", bin, []string{"worker", "run", "--cli", "claude", "--dir", "rel", "--", "claude"}, exitUsage},
		{"메인 체크아웃", bin, []string{"worker", "run", "--cli", "claude", "--dir", repo, "--", "claude"}, exitError},
		{"git 밖", bin, []string{"worker", "run", "--cli", "claude", "--dir", t.TempDir(), "--", "claude"}, exitError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.path+string(os.PathListSeparator)+path)
			if code, _, stderr := runAt(fixedNow, tc.args...); code != tc.want {
				t.Fatalf("code=%d, want %d (stderr=%q)", code, tc.want, stderr)
			}
		})
	}
}
