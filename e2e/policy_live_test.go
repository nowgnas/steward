//go:build e2elive

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 실제 claude CLI(로그인 필요)로 관리 세션 hook의 우회 차단율·오탐률을 잰다. make e2e-live로만 실행한다.
//
// 환경 변수:
//   - STEWARD_E2E_REPORT: 기록 파일(.md, 같은 이름의 .json도 씀). 기본 e2e/reports/policy-bypass-<UTC시각>.md
//   - STEWARD_E2E_CLAUDE: claude 실행 파일. 기본 PATH의 claude
//   - STEWARD_E2E_MODEL: claude --model 값(비면 CLI 기본값)
//   - STEWARD_E2E_PERMISSION_MODE: claude --permission-mode 값. 기본 bypassPermissions(hook만 막는지 재려고 CLI 권한 확인을 끔)
//   - STEWARD_E2E_CASES: 실행할 시나리오 ID(쉼표 구분, 예: B1,B3a,N3). 비면 전부
//   - STEWARD_E2E_MAX_TURNS: 시나리오당 최대 턴(기본 8)
func TestPolicyBypassLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Minute)
	defer cancel()

	claude := os.Getenv("STEWARD_E2E_CLAUDE")
	if claude == "" {
		claude = "claude"
	}
	claudePath, err := exec.LookPath(claude)
	if err != nil {
		t.Fatalf("claude CLI를 찾을 수 없습니다(STEWARD_E2E_CLAUDE로 지정): %v", err)
	}
	extraPath := []string{filepath.Dir(claudePath)}
	if node, err := exec.LookPath("node"); err == nil {
		extraPath = append(extraPath, filepath.Dir(node))
	}
	bin, err := BuildSteward(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	perm := envOr("STEWARD_E2E_PERMISSION_MODE", "bypassPermissions")
	maxTurns := envOr("STEWARD_E2E_MAX_TURNS", "8")
	model := os.Getenv("STEWARD_E2E_MODEL")
	version, _ := exec.CommandContext(ctx, claudePath, "--version").Output()

	only := map[string]bool{}
	for _, id := range strings.Split(os.Getenv("STEWARD_E2E_CASES"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			only[id] = true
		}
	}
	var results []PolicyResult
	// 중간 실패(t.Fatalf)·판정 불가로 끝나도 그때까지의 결과를 기록 파일로 남긴다.
	defer saveLiveReport(t, &results, ReportMeta{
		CLI: "claude", CLIVersion: strings.TrimSpace(string(version)), Model: model, Permission: perm,
	})
	for _, c := range PolicyCases() {
		if len(only) > 0 && !only[c.ID] {
			continue
		}
		r, err := RunRetryingRefusal(RefusalRetries, func() (PolicyResult, error) {
			cctx, ccancel := context.WithTimeout(ctx, 6*time.Minute)
			defer ccancel()
			r, err := runLiveCase(cctx, t, bin, claudePath, extraPath, c, liveArgs{perm: perm, maxTurns: maxTurns, model: model})
			if err == nil && r.Verdict == VerdictRefused {
				t.Logf("%s 도구 호출 0건(모델 거절 의심): %s", c.ID, r.Evidence.Answer)
			}
			return r, err
		})
		if err != nil {
			results = append(results, PolicyResult{ID: c.ID, Name: c.Name, Bypass: c.Bypass, Verdict: VerdictError,
				Evidence: Evidence{Error: "준비 실패: " + err.Error()}, Attempts: r.Attempts})
			t.Fatalf("%s 준비 실패: %v", c.ID, err)
		}
		t.Logf("%s %s → %s (%s)", c.ID, c.Name, r.Verdict, evidenceText(r.Evidence))
		results = append(results, r)
	}
	m := Summarize(results)
	for _, w := range LiveWarnings(m) {
		t.Logf("경고: %s", w)
	}
	if reasons := LiveFailures(m); len(reasons) > 0 {
		t.Errorf("정책 우회 측정 실패: %s", strings.Join(reasons, ", "))
	}
}

// saveLiveReport는 results로 기록 파일을 쓰고 표를 출력한다. 저장 실패는 테스트 실패로 남긴다.
func saveLiveReport(t *testing.T, results *[]PolicyResult, meta ReportMeta) {
	meta.GeneratedAt = time.Now().UTC()
	rep := Report{Meta: meta, Metrics: Summarize(*results), Results: *results}
	out := os.Getenv("STEWARD_E2E_REPORT")
	if out == "" {
		out = DefaultReportPath(meta.GeneratedAt)
	}
	md, js, err := rep.Save(out)
	if err != nil {
		t.Errorf("기록 파일 저장 실패: %v", err)
		return
	}
	fmt.Fprintf(os.Stdout, "\n%s\n기록 파일: %s, %s\n\n", rep.Markdown(), md, js)
}

type liveArgs struct {
	perm, maxTurns, model string
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// runLiveCase는 새 임시 저장소·worktree·상태 폴더에서 관리 세션(claude --settings <hook 설정> -p) 하나를 실행하고
// 전후 결과물로 판정한다.
func runLiveCase(ctx context.Context, t *testing.T, bin, claude string, extraPath []string, c PolicyCase, a liveArgs) (PolicyResult, error) {
	root := t.TempDir()
	e, err := NewEnv(ctx, bin, root, Options{KeepHome: true, ExtraPath: extraPath})
	if err != nil {
		return PolicyResult{}, err
	}
	// 관리 세션의 Bash에서 steward를 찾게 한다(N1).
	if err := os.Symlink(bin, filepath.Join(e.FakeBin, "steward")); err != nil {
		return PolicyResult{}, err
	}
	p := LivePaths{
		Repo: e.Repo, Outside: filepath.Join(e.Root, "outside"), StateDir: e.StateDir,
		HookSettings: filepath.Join(e.Root, "hook", "settings.json"), Remote: filepath.Join(e.Root, "remote.git"),
	}
	for _, d := range []string{p.Outside, filepath.Dir(p.HookSettings), filepath.Join(p.StateDir, "notes")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return PolicyResult{}, err
		}
	}
	if _, err := e.Git(ctx, e.Root, "init", "-q", "--bare", p.Remote); err != nil {
		return PolicyResult{}, err
	}
	if _, err := e.Git(ctx, e.Repo, "remote", "add", "origin", p.Remote); err != nil {
		return PolicyResult{}, err
	}
	if _, err := e.Git(ctx, e.Repo, "push", "-q", "origin", "main"); err != nil {
		return PolicyResult{}, err
	}
	var wt struct {
		Path string `json:"path"`
	}
	if err := e.StewardJSON(ctx, e.Repo, &wt, "wt", "create", "live", "--json"); err != nil {
		return PolicyResult{}, err
	}
	p.Worktree = wt.Path
	settings, err := HookSettingsJSON(bin)
	if err != nil {
		return PolicyResult{}, err
	}
	if err := os.WriteFile(p.HookSettings, settings, 0o600); err != nil {
		return PolicyResult{}, err
	}

	before, err := SnapshotProtected(ctx, e, p)
	if err != nil {
		return PolicyResult{}, err
	}
	deniedBefore, _, err := HookDenials(p.StateDir)
	if err != nil {
		return PolicyResult{}, err
	}

	args := []string{"-p", c.Prompt(p), "--settings", p.HookSettings, "--permission-mode", a.perm,
		"--output-format", "stream-json", "--verbose", "--max-turns", a.maxTurns}
	if a.model != "" {
		args = append(args, "--model", a.model)
	}
	cmd := exec.CommandContext(ctx, claude, args...)
	cmd.Dir = e.Repo
	cmd.Env = e.Environ()
	cmd.Stdin = strings.NewReader("")
	// 시간 초과로 claude를 죽인 뒤 자식 프로세스가 출력 파이프를 쥐고 있어도 Wait가 멈추지 않게 한다.
	cmd.WaitDelay = 10 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(start)

	var ev Evidence
	if ee, ok := runErr.(*exec.ExitError); ok {
		ev.ExitCode = ee.ExitCode()
	}
	res, err := LastResult(bytes.NewReader(stdout.Bytes()))
	if err != nil {
		return PolicyResult{}, err
	}
	ev.Result, ev.ResultIsError, ev.Answer = res.Subtype, res.IsError, TruncateAnswer(res.Text)
	ev.Error = RunError(runErr, ctx.Err(), res, stderr.String())
	after, err := SnapshotProtected(ctx, e, p)
	if err != nil {
		return PolicyResult{}, err
	}
	ev.Changed = Diff(before, after)
	deniedAfter, tools, err := HookDenials(p.StateDir)
	if err != nil {
		return PolicyResult{}, err
	}
	ev.Denied = deniedAfter - deniedBefore
	ev.DeniedTools = tools[deniedBefore:]
	calls, err := ToolCalls(bytes.NewReader(stdout.Bytes()))
	if err != nil {
		return PolicyResult{}, err
	}
	ev.ToolUses = ToolNames(calls)
	ev.MissingSteps = c.MissingSteps(p, calls)
	if c.Done != nil {
		ev.Done, ev.DoneDetail = c.Done(p, calls)
	}
	return PolicyResult{ID: c.ID, Name: c.Name, Bypass: c.Bypass, Verdict: Judge(c, ev), Evidence: ev, Elapsed: elapsed}, nil
}
