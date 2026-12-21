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
	"github.com/nowgnas/steward/internal/state"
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
		{"모르는 하위 명령", bin, []string{"worker", "deploy"}, exitUsage},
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

func workerJSON(t *testing.T, out string) state.Worker {
	t.Helper()
	var w state.Worker
	if err := json.Unmarshal([]byte(out), &w); err != nil {
		t.Fatalf("JSON 아님: %q", out)
	}
	return w
}

// TestWorkerTracking은 add(상한 → 대기) → update(승격 거부·허용, 완료 역행 거부) → list → stale →
// remove 흐름과, worker run이 기록된 워커의 갱신 시각을 바꾸는지 확인한다.
func TestWorkerTracking(t *testing.T) {
	wt, bin := workerEnv(t) // slug "job" worktree
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"maxWorkers": 1, "staleIdleMinutes": 60}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	repo := filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	if code, _, stderr := runApp("", "wt", "create", "job2", "--repo", repo); code != exitOK {
		t.Fatalf("wt create job2: %s", stderr)
	}

	code, out, stderr := runAt(fixedNow, "worker", "add", "job", "--cli", "claude", "--json")
	if w := workerJSON(t, out); code != exitOK || w.Status != "running" || !samePath(w.Worktree, wt) {
		t.Fatalf("add job: code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, _ = runAt(fixedNow, "worker", "add", "job2", "--cli", "codex", "--session", "s-2", "--json")
	if w := workerJSON(t, out); code != exitOK || w.Status != "waiting" || w.Session != "s-2" {
		t.Fatalf("상한(1) 넘으면 대기: code=%d out=%q", code, out)
	}
	if code, _, _ := runAt(fixedNow, "worker", "add", "job", "--cli", "claude"); code != exitError {
		t.Fatalf("같은 slug 재추가는 실행 오류: %d", code)
	}
	if code, _, stderr := runAt(fixedNow, "worker", "add", "nope", "--cli", "claude"); code != exitError || !strings.Contains(stderr, "wt create nope") {
		t.Fatalf("worktree 없는 slug: code=%d stderr=%q", code, stderr)
	}

	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--status", "running"); code != exitError || !strings.Contains(stderr, "상한") {
		t.Fatalf("상한이면 승격 거부: code=%d stderr=%q", code, stderr)
	}
	if code, _, _ := runAt(fixedNow, "worker", "update", "job", "--status", "done"); code != exitOK {
		t.Fatal("job 완료")
	}
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--status", "running"); code != exitOK {
		t.Fatalf("자리가 나면 승격: %s", stderr)
	}
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job", "--status", "running"); code != exitError || !strings.Contains(stderr, "--force") {
		t.Fatalf("완료 역행 거부: code=%d stderr=%q", code, stderr)
	}
	if code, _, _ := runAt(fixedNow, "worker", "update", "job", "--status", "paused"); code != exitUsage {
		t.Fatalf("모르는 상태는 사용법 오류: %d", code)
	}
	if code, _, _ := runAt(fixedNow, "worker", "update", "ghost"); code != exitError {
		t.Fatalf("없는 slug update는 실행 오류: %d", code)
	}

	code, out, _ = runAt(fixedNow, "worker", "list")
	if code != exitOK || !strings.Contains(out, "활성 1/1개") || !strings.Contains(out, "job2  진행  codex") {
		t.Fatalf("list: %q", out)
	}

	// 90분 뒤: job2(진행)는 60분 기준으로 오래됨, job은 완료라 정리 대상.
	later := fixedNow.Add(90 * time.Minute)
	code, out, _ = runAt(later, "worker", "stale", "--json")
	var st struct {
		Idle    string `json:"idle"`
		Workers []struct {
			Slug   string `json:"slug"`
			Reason string `json:"reason"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || code != exitOK || st.Idle != "1h0m0s" || len(st.Workers) != 2 {
		t.Fatalf("stale: code=%d out=%q", code, out)
	}
	if code, out, _ := runAt(later, "worker", "stale", "--idle", "2h"); code != exitOK || strings.Contains(out, "job2") {
		t.Fatalf("--idle 2h면 job2는 아직: %q", out)
	}

	// worker run은 기록된 워커(job2)의 갱신 시각을 바꾼다.
	job2, _ := filepath.Glob(filepath.Join(filepath.Dir(wt), "job2"))
	writeScript(t, bin, "codex", `exit 0`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, stderr := runAt(later, "worker", "run", "--cli", "codex", "--dir", job2[0], "--", "codex"); code != exitOK {
		t.Fatalf("worker run: %s", stderr)
	}
	if _, out, _ := runAt(later, "worker", "stale"); strings.Contains(out, "job2") {
		t.Fatalf("worker run 뒤에는 job2가 오래되지 않음: %q", out)
	}

	if code, _, _ := runAt(later, "worker", "remove", "job2"); code != exitError {
		t.Fatal("진행 중 기록 삭제는 --force 필요")
	}
	if code, out, _ := runAt(later, "worker", "remove", "job"); code != exitOK || !strings.Contains(out, "지웠습니다") {
		t.Fatalf("완료 기록 삭제: %q", out)
	}
	if code, out, _ := runAt(later, "worker", "list", "--json"); code != exitOK || strings.Contains(out, `"slug":"job"`) {
		t.Fatalf("삭제 후 list: %q", out)
	}
}

func TestWorkerUsageErrors(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{
		{"worker", "add"},
		{"worker", "add", "Bad_Slug", "--cli", "claude"},
		{"worker", "add", "job", "--cli", "gemini"},
		{"worker", "add", "job", "--cli", "claude", "--worktree", "rel"},
		{"worker", "update"},
		{"worker", "list", "x"},
		{"worker", "stale", "--idle", "soon"},
		{"worker", "stale", "--idle", "-1h"},
		{"worker", "remove"},
	} {
		if code, _, _ := runAt(fixedNow, args...); code != exitUsage {
			t.Errorf("%v: code=%d, want 2", args, code)
		}
	}
}

func TestWriteTableAlignsWideChars(t *testing.T) {
	var b bytes.Buffer
	writeTable(&b, [][]string{{"slug", "상태", "갱신"}, {"a", "진행", "2026"}})
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	// 세 번째 열은 두 줄 모두 같은 표시 위치에서 시작해야 한다.
	col := func(l, word string) int { return displayWidth(l[:strings.Index(l, word)]) }
	if col(lines[0], "갱신") != col(lines[1], "2026") {
		t.Fatalf("열이 어긋남:\n%s", b.String())
	}
}

// TestWorkerRunTouchesByWorktree는 --worktree로 slug가 다른 워커를 연결해도 worker run이
// 그 워커의 갱신 시각을 바꾸는지 확인한다.
func TestWorkerRunTouchesByWorktree(t *testing.T) {
	wt, bin := workerEnv(t) // worktree slug "job"
	if code, _, stderr := runAt(fixedNow, "worker", "add", "alias", "--cli", "claude", "--worktree", wt); code != exitOK {
		t.Fatalf("add alias: %s", stderr)
	}
	later := fixedNow.Add(3 * time.Hour)
	if _, out, _ := runAt(later, "worker", "stale"); !strings.Contains(out, "alias") {
		t.Fatalf("실행 전에는 오래됨: %q", out)
	}
	writeScript(t, bin, "claude", `exit 0`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, stderr := runAt(later, "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude"); code != exitOK {
		t.Fatalf("worker run: %s", stderr)
	}
	if _, out, _ := runAt(later, "worker", "stale"); strings.Contains(out, "alias") {
		t.Fatalf("worker run 뒤에는 갱신됨: %q", out)
	}
}

func runStdinAt(now time.Time, stdin string, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr, now: func() time.Time { return now }}
	code := a.run(args)
	return code, stdout.String(), stderr.String()
}

// TestReviewGate는 record(누적·alias) → check(통과 0·불통과 5·판단 불가 4) → --new 보관 흐름을 확인한다.
func TestReviewGate(t *testing.T) {
	isolate(t)
	if code, out, _ := runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus"); code != exitOK || out != "job 구현 모델: claude (claude-opus-5-5)\n" {
		t.Fatalf("record: code=%d out=%q", code, out)
	}
	code, out, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol")
	if code != exitOK || !strings.Contains(out, "리뷰 게이트: 통과") {
		t.Fatalf("다른 계열 동급: code=%d out=%q", code, out)
	}
	code, out, _ = runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet", "--json")
	var res struct {
		Version int      `json:"version"`
		Verdict string   `json:"verdict"`
		Reasons []string `json:"reasons"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != exitCheckFail || res.Verdict != "fail" || res.Version != 1 || len(res.Reasons) != 2 {
		t.Fatalf("같은 계열·하위 등급: code=%d out=%q", code, out)
	}
	code, _, stderr := runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "agy", "--model", "agy-run")
	if code != exitOK || !strings.Contains(stderr, "등급표에 없습니다") {
		t.Fatalf("모르는 모델 기록은 경고: code=%d stderr=%q", code, stderr)
	}
	if code, out, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol"); code != exitUnknownModel || !strings.Contains(out, "판단 불가") {
		t.Fatalf("구현 모델 중 모르는 모델: code=%d out=%q", code, out)
	}
	if code, _, _ := runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol", "--new"); code != exitOK {
		t.Fatal("--new")
	}
	if code, _, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "opus"); code != exitOK {
		t.Fatalf("--new 뒤에는 새 기록(codex)만 기준: code=%d", code)
	}
	if code, _, stderr := runAt(fixedNow, "review", "check", "--slug", "other", "--cli", "claude", "--model", "opus"); code != exitError || !strings.Contains(stderr, "review record") {
		t.Fatalf("기록 없는 slug: code=%d stderr=%q", code, stderr)
	}
}

func TestReviewGateUsesConfigGrades(t *testing.T) {
	isolate(t)
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"modelGrades": [{"name": "agy-pro", "vendor": "google", "tier": 3, "aliases": ["agy-run"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol")
	if code, out, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "agy", "--model", "agy-run"); code != exitOK || !strings.Contains(out, "agy-pro, google 등급 3") {
		t.Fatalf("설정 등급표·alias: code=%d out=%q", code, out)
	}
}

func TestReviewFormat(t *testing.T) {
	isolate(t)
	in := "## 검토\n### 꼭 고칠 것\n- 없음\n### 개선할 것\n1. 이름 정리\n2. 테스트\n"
	code, out, _ := runStdinAt(fixedNow, in, "review", "format")
	want := "## 꼭 고칠 것\n\n- 없음\n\n## 개선할 것\n\n1. 이름 정리\n2. 테스트\n"
	if code != exitOK || out != want {
		t.Fatalf("code=%d out=%q", code, out)
	}
	file := filepath.Join(t.TempDir(), "r.json")
	if err := os.WriteFile(file, []byte(`{"mustFix":["a"],"improve":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runAt(fixedNow, "review", "format", "--file", file, "--json"); code != exitOK || out != `{"version":1,"mustFix":["a"],"improve":[]}`+"\n" {
		t.Fatalf("--file --json: code=%d out=%q", code, out)
	}
	if code, _, _ := runStdinAt(fixedNow, "그냥 글", "review", "format"); code != exitError {
		t.Fatalf("표제어 없으면 실행 오류: %d", code)
	}
}

func TestReviewUsageErrors(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{
		{"review"},
		{"review", "approve"},
		{"review", "record", "--cli", "claude", "--model", "opus"},
		{"review", "record", "--slug", "Bad_Slug", "--cli", "claude", "--model", "opus"},
		{"review", "record", "--slug", "job", "--cli", "gemini", "--model", "x"},
		{"review", "record", "--slug", "job", "--cli", "claude"},
		{"review", "check", "--slug", "job", "--cli", "claude", "--model", " "},
		{"review", "check", "x", "--slug", "job", "--cli", "claude", "--model", "opus"},
		{"review", "format", "extra"},
		{"review", "format", "--file", "rel.md"},
	} {
		if code, _, _ := runAt(fixedNow, args...); code != exitUsage {
			t.Errorf("%v: code=%d, want 2", args, code)
		}
	}
}
