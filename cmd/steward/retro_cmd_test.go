package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/retro"
	"github.com/nowgnas/steward/internal/state"
)

var retroNow = time.Date(2026, 12, 30, 3, 0, 0, 0, time.UTC) // KST 12:00

// stubRunner는 로컬에서 되는 git 호출은 실제로 실행하고, 네트워크·원격에 닿는 호출(ls-remote·fetch·push·gh)은 기록만 하고
// 정해 둔 값을 돌려준다. push 때 올릴 커밋의 변경 파일을 기록한다.
type stubRunner struct {
	calls      []string
	branchOut  string
	prList     string
	pushedFile []string
}

func (s *stubRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	s.calls = append(s.calls, name+" "+strings.Join(args, " "))
	if name == "gh" {
		if args[1] == "list" {
			return s.prList, nil
		}
		return "https://github.com/me/proj/pull/1\n", nil
	}
	switch args[0] {
	case "ls-remote":
		switch args[1] {
		case "--symref":
			return "ref: refs/heads/main\tHEAD\n", nil
		case "--get-url":
			return retro.ExecRunner{}.Run(ctx, dir, name, args...) // 원격에 닿지 않음(insteadOf만 적용)
		}
		return s.branchOut, nil
	case "fetch":
		// 원격 retro 브랜치를 받는 것은 앞서 push로 기록해 둔 커밋을 그 추적 ref에 놓는 것으로 흉내 낸다.
		_, dst, _ := strings.Cut(args[len(args)-1], ":")
		if strings.HasPrefix(dst, "refs/remotes/origin/retro/") {
			if out, err := exec.Command("git", "-C", dir, "update-ref", dst, "refs/stub/pushed").CombinedOutput(); err != nil {
				return "", fmt.Errorf("%v %s", err, out)
			}
		}
		return "", nil
	case "push":
		out, err := exec.Command("git", "-C", dir, "show", "--name-status", "--format=", "HEAD").Output()
		if err != nil {
			return "", err
		}
		s.pushedFile = strings.Fields(string(out))
		if out, err := exec.Command("git", "-C", dir, "update-ref", "refs/stub/pushed", "HEAD").CombinedOutput(); err != nil {
			return "", fmt.Errorf("%v %s", err, out)
		}
		return "", nil
	}
	return retro.ExecRunner{}.Run(ctx, dir, name, args...)
}

func (s *stubRunner) called(prefix string) bool {
	for _, c := range s.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func runRetroApp(r retro.Runner, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, now: func() time.Time { return retroNow }, retroRunner: r}
	code := a.run(append([]string{"retro"}, args...))
	return code, stdout.String(), stderr.String()
}

// retroEnv는 origin이 github.com/me/proj인 저장소(origin/main 추적 ref 포함)와, 그 저장소로 귀속된 신호 n건·
// 다른 저장소·미귀속 신호를 이벤트 로그에 둔다.
func retroEnv(t *testing.T, n int) string {
	t.Helper()
	isolate(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(t.TempDir(), "repo")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "config", "user.name", "t"},
		{"-C", repo, "config", "user.email", "t@example.com"},
		{"-C", repo, "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", repo, "remote", "add", "origin", "git@github.com:me/proj.git"},
		{"-C", repo, "update-ref", "refs/remotes/origin/main", "HEAD"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	store := state.Open(os.Getenv("STEWARD_STATE_DIR"))
	add := func(e state.Event) {
		if err := store.AppendEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	base := retroNow.Add(-24 * time.Hour)
	for i := 0; i < n; i++ {
		add(state.Event{At: base.Add(time.Duration(i) * time.Minute), Type: state.EventUserFeedback, Slug: "secret-slug-" + string(rune('a'+i)), Kind: "redo", Detail: "category spec", Repo: "github.com/me/proj"})
	}
	add(state.Event{At: base, Type: state.EventUserFeedback, Slug: "other-repo-job", Kind: "wrong", Repo: "github.com/me/other"})
	add(state.Event{At: base, Type: state.EventUserFeedback, Slug: "unattributed-job", Kind: "wrong"})
	add(state.Event{At: base, Type: state.EventWorkerIntervened, Slug: "secret-slug-a", Kind: "fix", Detail: "note with " + repo, Repo: "github.com/me/proj"})
	return repo
}

func writeRetroConfig(t *testing.T, enabled bool, allowed ...string) {
	t.Helper()
	list, _ := json.Marshal(allowed)
	writeTestConfig(t, `{"retro": {"enabled": `+map[bool]string{true: "true", false: "false"}[enabled]+`, "allowedRepos": `+string(list)+`}}`)
}

func TestRetroReport(t *testing.T) {
	retroEnv(t, 3)
	code, out, stderr := runRetroApp(nil, "--json")
	if code != exitOK {
		t.Fatalf("retro --json: %d %s", code, stderr)
	}
	var r retro.Report
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	// 로컬 리포트는 저장소 필터 없이 모든 신호(다른 저장소·미귀속 포함)를 센다.
	if r.Version != 1 || r.Summary.Total != 6 || r.Summary.Explicit.Redo != 3 || r.Summary.Inferred.Wrong != 1 || r.IncompletePeriod != true {
		t.Fatalf("리포트 = %+v", r)
	}
	if !strings.Contains(out, `"incompletePeriod":true`) {
		t.Fatal("incompletePeriod가 JSON에 있어야 함")
	}
	code, out, _ = runRetroApp(nil, "--since", "3d")
	if code != exitOK || !strings.Contains(out, "# steward 회고 리포트") || !strings.Contains(out, "로그 회전") {
		t.Fatalf("한국어 리포트 = %d %s", code, out)
	}
	code, out, _ = runRetroApp(nil, "--from", "2026-12-29", "--to", "2026-12-30", "--json")
	if code != exitOK || !strings.Contains(out, `"from":"2026-12-28T15:00:00Z"`) {
		t.Fatalf("날짜 기간 = %d %s", code, out)
	}

	path := filepath.Join(t.TempDir(), "retro.md")
	if code, out, stderr := runRetroApp(nil, "--output", path); code != exitOK || out != "" {
		t.Fatalf("--output = %d %s %s", code, out, stderr)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "## 원인 후보") {
		t.Fatalf("저장 파일 = %s %v", data, err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("권한 = %v", fi.Mode().Perm())
	}
	// 이미 있는 0644 파일에 덮어써도 0600이 된다.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runRetroApp(nil, "--output", path, "--json"); code != exitOK {
		t.Fatalf("--output 덮어쓰기 = %d %s", code, stderr)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("덮어쓴 파일 권한 = %v", fi.Mode().Perm())
	}
	if data, _ := os.ReadFile(path); !strings.HasPrefix(string(data), "{") {
		t.Fatalf("덮어쓴 내용 = %.40s", data)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("임시 파일이 남음: %v", entries)
	}
}

func TestRetroUsage(t *testing.T) {
	retroEnv(t, 0)
	for _, args := range [][]string{
		{"--create-pr"},
		{"--repo", "."},
		{"--since", "1d", "--from", "2026-12-01"},
		{"--from", "2026-12-30", "--to", "2026-12-01"},
		{"--from", "yesterday"},
		{"--since", "-3h"},
		{"--min-count", "-1"},
		{"--min-count", "0"},
		{"--min-count=0", "--dry-run"},
		{"extra"},
		{"--bogus"},
	} {
		if code, _, _ := runRetroApp(nil, args...); code != exitUsage {
			t.Errorf("%v = %d, want 2", args, code)
		}
	}
}

// TestRetroDryRun은 --dry-run이 PR 없이 브랜치·파일·제목·본문·정책 결과를 보여 주고, 원격에 닿지 않으며,
// 본문에 slug·로컬 경로·detail 원문이 없는지 본다. 정책이 막혀도 미리보기는 0이다.
func TestRetroDryRun(t *testing.T) {
	repo := retroEnv(t, 3)
	writeRetroConfig(t, true, "github.com/me/proj")
	s := &stubRunner{}
	code, out, stderr := runRetroApp(s, "--dry-run", "--repo", repo, "--json")
	if code != exitOK {
		t.Fatalf("dry-run: %d %s", code, stderr)
	}
	var p retroPreview
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	if !p.DryRun || !p.Policy.Allowed || p.Branch != "retro/2026-12-30" || p.File != "docs/retro/2026-12-30.md" || p.Signals != 4 || !p.MeetsMinCount || p.Version != 1 {
		t.Fatalf("미리보기 = %+v", p)
	}
	for _, bad := range []string{"secret-slug", "other-repo-job", "unattributed-job", repo, "note with", "/tmp/"} {
		if strings.Contains(p.Body, bad) {
			t.Fatalf("본문에 %q", bad)
		}
	}
	if s.called("git ls-remote --heads") || s.called("git ls-remote --symref") || s.called("git fetch") || s.called("git push") || s.called("gh ") || s.called("git worktree") {
		t.Fatalf("dry-run이 원격·worktree에 닿음: %v", s.calls)
	}
	code, out, _ = runRetroApp(s, "--dry-run", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "정책 검사: 통과") || !strings.Contains(out, "브랜치: retro/2026-12-30") || !strings.Contains(out, "PR 제목: retro: 회고 개선안 2026-12-30") {
		t.Fatalf("미리보기 = %d %s", code, out)
	}

	writeRetroConfig(t, false, "github.com/me/proj")
	code, out, _ = runRetroApp(s, "--dry-run", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "정책 검사: 차단") || !strings.Contains(out, "retro.enabled") {
		t.Fatalf("막힌 미리보기 = %d %s", code, out)
	}
	if code, out, _ := runRetroApp(s, "--dry-run"); code != exitOK || !strings.Contains(out, "--repo") {
		t.Fatalf("--repo 없는 미리보기 = %d %s", code, out)
	}
}

// TestRetroCreatePRPolicy는 정책 차단이면 종료 코드 5이고 원격·worktree에 닿지 않는지 본다.
func TestRetroCreatePRPolicy(t *testing.T) {
	repo := retroEnv(t, 5)
	cases := []struct {
		name    string
		enabled bool
		allowed []string
	}{
		{"꺼짐", false, []string{"github.com/me/proj"}},
		{"허용 목록 없음", true, nil},
		{"다른 저장소", true, []string{"github.com/me/other"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			writeRetroConfig(t, c.enabled, c.allowed...)
			s := &stubRunner{}
			code, _, stderr := runRetroApp(s, "--create-pr", "--repo", repo)
			if code != exitPolicy || !strings.Contains(stderr, "정책 차단") {
				t.Fatalf("code=%d %s", code, stderr)
			}
			if s.called("git ls-remote --heads") || s.called("git ls-remote --symref") || s.called("git fetch") || s.called("gh ") || s.called("git push") {
				t.Fatalf("차단 뒤 원격에 닿음: %v", s.calls)
			}
		})
	}
	writeRetroConfig(t, true, "github.com/me/proj")
	if code, _, _ := runRetroApp(&stubRunner{}, "--create-pr", "--repo", t.TempDir()); code != exitError {
		t.Fatalf("git 저장소 아님 = %d", code)
	}
}

// TestRetroCreatePR는 minCount 미달이면 건너뛰고(0), 충족하면 임시 worktree에서 문서 1개만 커밋해 올리고 Draft PR을
// 만들며, 원격 브랜치·열린 retro PR이 있으면 중복 생성하지 않는지 본다. gh 호출에 merge가 없어야 한다.
func TestRetroCreatePR(t *testing.T) {
	repo := retroEnv(t, 2) // 대상 저장소 신호: 피드백 2 + 개입 1 = 3
	writeTestConfig(t, `{"retro": {"enabled": true, "allowedRepos": ["github.com/me/proj"], "minCount": 4}}`)
	s := &stubRunner{prList: "[]"}
	code, out, stderr := runRetroApp(s, "--create-pr", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "minCount 4") || s.called("git push") || s.called("git worktree") {
		t.Fatalf("minCount 미달 = %d %s %s %v", code, out, stderr, s.calls)
	}
	// --min-count는 설정의 프라이버시 하한을 낮추지 못한다(높이는 것만 됨). 미리보기도 같다.
	s = &stubRunner{prList: "[]"}
	code, out, stderr = runRetroApp(s, "--create-pr", "--repo", repo, "--min-count", "1")
	if code != exitOK || !strings.Contains(out, "minCount 4") || s.called("git push") || s.called("git worktree") {
		t.Fatalf("--min-count로 하한 낮춤 = %d %s %s %v", code, out, stderr, s.calls)
	}
	code, out, _ = runRetroApp(&stubRunner{}, "--dry-run", "--repo", repo, "--min-count", "1", "--json")
	if code != exitOK || !strings.Contains(out, `"minCount": 4`) && !strings.Contains(out, `"minCount":4`) {
		t.Fatalf("미리보기 하한 = %d %s", code, out)
	}

	writeTestConfig(t, `{"retro": {"enabled": true, "allowedRepos": ["github.com/me/proj"], "minCount": 3}}`)
	s = &stubRunner{prList: "[]"}
	code, out, stderr = runRetroApp(s, "--create-pr", "--repo", repo, "--min-count", "10")
	if code != exitOK || !strings.Contains(out, "minCount 10") || s.called("git push") {
		t.Fatalf("--min-count로 하한 높임 = %d %s %s %v", code, out, stderr, s.calls)
	}

	s = &stubRunner{prList: "[]"}
	code, out, stderr = runRetroApp(s, "--create-pr", "--repo", repo, "--json")
	if code != exitOK {
		t.Fatalf("create-pr: %d %s %s", code, out, stderr)
	}
	var res retroPROutput
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Status != retro.PRCreated || res.URL == "" || res.Branch != "retro/2026-12-30" {
		t.Fatalf("결과 = %s %v", out, err)
	}
	if strings.Join(s.pushedFile, " ") != "A docs/retro/2026-12-30.md" {
		t.Fatalf("올린 커밋의 변경 = %v", s.pushedFile)
	}
	if !s.called("gh pr create --draft --repo me/proj --base main --head retro/2026-12-30") || !s.called("git push origin HEAD:refs/heads/retro/2026-12-30") {
		t.Fatalf("호출 = %v", s.calls)
	}
	for _, c := range s.calls {
		if strings.HasPrefix(c, "gh ") && strings.Contains(c, "merge") {
			t.Fatalf("gh 머지 호출: %s", c)
		}
	}
	if out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output(); strings.Count(string(out), "\n") != 1 {
		t.Fatalf("임시 worktree가 남음: %s", out)
	}
	if out, _ := exec.Command("git", "-C", repo, "status", "--porcelain").Output(); len(out) != 0 {
		t.Fatalf("원래 저장소가 바뀜: %s", out)
	}

	// push 뒤 PR 생성이 실패해 원격 브랜치만 남은 경우: 다시 실행하면 push 없이 PR만 다시 만든다.
	s = &stubRunner{prList: "[]", branchOut: "abc\trefs/heads/retro/2026-12-30\n"}
	code, out, stderr = runRetroApp(s, "--create-pr", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "다시 만들었습니다") || s.called("git push") || s.called("git worktree") ||
		!s.called("gh pr create --draft --repo me/proj --base main --head retro/2026-12-30") {
		t.Fatalf("복구 = %d %s %s %v", code, out, stderr, s.calls)
	}

	s = &stubRunner{prList: `[{"headRefName":"retro/2026-12-23"}]`}
	code, out, stderr = runRetroApp(s, "--create-pr", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "건너뜀") || s.called("git push") || s.called("gh pr create") {
		t.Fatalf("열린 retro PR = %d %s %s %v", code, out, stderr, s.calls)
	}
}

// runRetroPatchApp은 가짜 Patcher·Verifier를 주입해 retro를 실행한다.
func runRetroPatchApp(r retro.Runner, p retro.Patcher, v retro.Verifier, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, now: func() time.Time { return retroNow },
		retroRunner: r, retroPatcher: p, retroVerifier: v}
	code := a.run(append([]string{"retro"}, args...))
	return code, stdout.String(), stderr.String()
}

// recordPatcher는 호출 여부를 남기고 edit으로 worktree를 고친다.
type recordPatcher struct {
	called bool
	edit   func(dir string) error
}

func (r *recordPatcher) patch(_ context.Context, dir string, _ retro.PatchPlan) error {
	r.called = true
	if r.edit == nil {
		return nil
	}
	return r.edit(dir)
}

func writeSkill(dir string) error {
	p := filepath.Join(dir, "skills", "cos", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte("# cos\n\n지시문 예시\n"), 0o644)
}

func noVet(context.Context, string) error { return nil }

// commitPatchTargets는 task-spec 후보의 대상 파일을 기본 브랜치(origin/main)에 커밋한다.
func commitPatchTargets(t *testing.T, repo string) {
	t.Helper()
	for f, body := range map[string]string{"skills/cos/SKILL.md": "# cos\n", "internal/worker/task_check.go": "package worker\n"} {
		p := filepath.Join(repo, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "targets"}, {"update-ref", "refs/remotes/origin/main", "HEAD"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func TestRetroPatchUsage(t *testing.T) {
	retroEnv(t, 0)
	for _, args := range [][]string{{"--patch"}, {"--patch", "--repo", "."}, {"--patch", "--json"}} {
		if code, _, stderr := runRetroApp(nil, args...); code != exitUsage || !strings.Contains(stderr, "--patch") && !strings.Contains(stderr, "--repo") {
			t.Errorf("%v = %d %s, want 2", args, code, stderr)
		}
	}
}

// transcriptSecrets는 세션 기록에만 있고 어떤 출력에도 나오면 안 되는 값이다(발화 원문·비밀값·세션 ID·브랜치).
var transcriptSecrets = []string{"ghp_SECRETTOKEN1234567890", "utterance-secret-xyz", "session-id-secret", "branch-secret-slug", "assistant-secret"}

// transcriptEnv는 HOME 기준 기본 세션 기록 루트에 세 세션을 둔다: 대상 저장소(repo, Claude) 세션은 redo 1·reject 1·wrong 1,
// 다른 허용 저장소(github.com/me/other, Codex) 세션은 reject 1, git 저장소가 아닌 폴더의 세션은 wrong 1(제외 대상).
// 돌려주는 값은 제외되어야 할 세션의 cwd다.
func transcriptEnv(t *testing.T, repo string) string {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	for _, args := range [][]string{{"init", "-q", other}, {"-C", other, "remote", "add", "origin", "https://github.com/me/other.git"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	plain := filepath.Join(t.TempDir(), "plain-dir-secret")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	at := retroNow.Add(-2 * time.Hour).Format(time.RFC3339Nano)
	line := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	claude := func(cwd, typ, role string, content any) string {
		return line(map[string]any{"type": typ, "sessionId": "session-id-secret", "cwd": cwd, "gitBranch": "branch-secret-slug", "timestamp": at,
			"message": map[string]any{"role": role, "content": content}})
	}
	home := os.Getenv("HOME")
	write := func(rel, data string) {
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := retroNow.Add(-time.Hour)
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude/projects/-proj/session-id-secret.jsonl",
		claude(repo, "user", "user", "다시 해줘 ghp_SECRETTOKEN1234567890 utterance-secret-xyz")+
			claude(repo, "user", "user", []any{map[string]any{"type": "text", "text": "테스트가 깨졌어"}})+
			claude(repo, "user", "user", "그 파일은 손대지 마, 되돌려")+
			claude(repo, "assistant", "assistant", []any{map[string]any{"type": "text", "text": "wrong assistant-secret"}}))
	write(".claude/projects/-plain/s.jsonl", claude(plain, "user", "user", "wrong utterance-secret-xyz"))
	write(".codex/sessions/2026/12/30/rollout-session-id-secret.jsonl",
		line(map[string]any{"timestamp": at, "type": "session_meta", "payload": map[string]any{"id": "session-id-secret", "cwd": other}})+
			line(map[string]any{"timestamp": at, "type": "event_msg", "payload": map[string]any{"type": "user_message", "message": "revert that utterance-secret-xyz"}}))
	return plain
}

func assertNoTranscriptLeak(t *testing.T, name, out string, extra ...string) {
	t.Helper()
	for _, bad := range append(append([]string{}, transcriptSecrets...), extra...) {
		if strings.Contains(out, bad) {
			t.Errorf("%s에 %q:\n%s", name, bad, out)
		}
	}
}

// TestRetroPatchDryRun은 --patch --dry-run이 로컬 CLI·원격 없이 후보·허용 범위·브랜치·프롬프트만 보이는지 본다.
func TestRetroPatchDryRun(t *testing.T) {
	repo := retroEnv(t, 3)
	writeRetroConfig(t, true, "github.com/me/proj")
	s := &stubRunner{}
	p := &recordPatcher{}
	// 대상 파일이 없는 저장소: 미리보기에서 빠진 대상을 보이고 후보가 없다고 알린다.
	code, out, stderr := runRetroPatchApp(s, p.patch, noVet, "--patch", "--dry-run", "--repo", repo, "--json")
	var missing retroPatchPreview
	if code != exitOK || json.Unmarshal([]byte(out), &missing) != nil || len(missing.Plan.Causes) != 0 || missing.TargetsRef != "HEAD" ||
		!slices.Contains(missing.MissingTargets, "skills/cos/SKILL.md") || strings.Contains(missing.Prompt, "- skills/cos/SKILL.md") {
		t.Fatalf("대상 없음 미리보기 = %d %s %s", code, out, stderr)
	}
	code, out, _ = runRetroPatchApp(s, p.patch, noVet, "--patch", "--dry-run", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "일반 파일로 없어 뺀 대상") || !strings.Contains(out, "패치 대상 원인 후보: 없음") {
		t.Fatalf("대상 없음 미리보기 = %d %s", code, out)
	}

	commitPatchTargets(t, repo)
	code, out, stderr = runRetroPatchApp(s, p.patch, noVet, "--patch", "--dry-run", "--repo", repo, "--json")
	if code != exitOK {
		t.Fatalf("dry-run: %d %s", code, stderr)
	}
	var pv retroPatchPreview
	if err := json.Unmarshal([]byte(out), &pv); err != nil {
		t.Fatal(err)
	}
	if !pv.DryRun || !pv.Patch || !pv.Policy.Allowed || pv.Branch != "retro/patch-2026-12-30" || !pv.MeetsMinCount || pv.MaxFiles != retro.MaxPatchFiles ||
		len(pv.Plan.Causes) != 1 || pv.Plan.Causes[0].ID != retro.CauseTaskSpec || !strings.Contains(pv.Prompt, "skills/cos/SKILL.md") {
		t.Fatalf("미리보기 = %+v", pv)
	}
	for _, bad := range []string{"secret-slug", repo, "note with"} {
		if strings.Contains(pv.Prompt, bad) {
			t.Fatalf("프롬프트에 %q", bad)
		}
	}
	if p.called || s.called("git ls-remote --heads") || s.called("git ls-remote --symref") || s.called("git fetch") || s.called("git push") || s.called("gh ") || s.called("git worktree") {
		t.Fatalf("dry-run이 CLI·원격·worktree에 닿음: patcher=%v %v", p.called, s.calls)
	}
	code, out, _ = runRetroPatchApp(s, p.patch, noVet, "--patch", "--dry-run", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "브랜치: retro/patch-2026-12-30") || !strings.Contains(out, "허용 파일 범위") ||
		!strings.Contains(out, "internal/worker/task_check_test.go") || !strings.Contains(out, "--- CLI 프롬프트 ---") || p.called {
		t.Fatalf("미리보기 = %d %s", code, out)
	}
}

// TestRetroPatchPolicy는 정책 차단이면 종료 코드 5이고 CLI·원격에 닿지 않는지 본다.
func TestRetroPatchPolicy(t *testing.T) {
	repo := retroEnv(t, 5)
	writeRetroConfig(t, false, "github.com/me/proj")
	s := &stubRunner{}
	p := &recordPatcher{edit: writeSkill}
	code, out, stderr := runRetroPatchApp(s, p.patch, noVet, "--patch", "--create-pr", "--repo", repo, "--json")
	if code != exitPolicy || !strings.Contains(stderr, "정책 차단") || !strings.Contains(out, `"status":"blocked"`) {
		t.Fatalf("code=%d %s %s", code, out, stderr)
	}
	if p.called || s.called("git ls-remote --heads") || s.called("git fetch") || s.called("gh ") || s.called("git push") || s.called("git worktree") {
		t.Fatalf("차단 뒤 CLI·원격에 닿음: %v", s.calls)
	}
}

// TestRetroPatchCreatePR는 minCount 미달·귀속 불가뿐이면 CLI 없이 건너뛰고, 정상이면 패치 1건을 Draft PR로 올리며,
// go vet이 실패하면 PR을 만들지 않는지 본다.
func TestRetroPatchCreatePR(t *testing.T) {
	repo := retroEnv(t, 3) // 대상 저장소 신호: spec 피드백 3 + 개입 1 = 4
	commitPatchTargets(t, repo)
	writeTestConfig(t, `{"retro": {"enabled": true, "allowedRepos": ["github.com/me/proj"], "minCount": 5}}`)
	s := &stubRunner{prList: "[]"}
	p := &recordPatcher{edit: writeSkill}
	code, out, stderr := runRetroPatchApp(s, p.patch, noVet, "--patch", "--create-pr", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "minCount 5") || p.called || s.called("git worktree") || s.called("gh ") {
		t.Fatalf("minCount 미달 = %d %s %s %v", code, out, stderr, s.calls)
	}

	writeTestConfig(t, `{"retro": {"enabled": true, "allowedRepos": ["github.com/me/proj"], "minCount": 3}}`)
	s = &stubRunner{prList: "[]"}
	p = &recordPatcher{edit: writeSkill}
	code, out, stderr = runRetroPatchApp(s, p.patch, noVet, "--patch", "--create-pr", "--repo", repo, "--json")
	if code != exitOK {
		t.Fatalf("create-pr: %d %s %s", code, out, stderr)
	}
	var res retroPatchOutput
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Status != retro.PRCreated || res.Skipped || res.URL == "" || res.Branch != "retro/patch-2026-12-30" {
		t.Fatalf("결과 = %s %v", out, err)
	}
	if !p.called || strings.Join(s.pushedFile, " ") != "M skills/cos/SKILL.md" {
		t.Fatalf("올린 커밋의 변경 = %v", s.pushedFile)
	}
	if !s.called("gh pr create --draft --repo me/proj --base main --head retro/patch-2026-12-30") || !s.called("git push origin HEAD:refs/heads/retro/patch-2026-12-30") {
		t.Fatalf("호출 = %v", s.calls)
	}
	for _, c := range s.calls {
		if strings.HasPrefix(c, "gh ") && strings.Contains(c, "merge") {
			t.Fatalf("gh 머지 호출: %s", c)
		}
		if strings.HasPrefix(c, "gh pr create") && (strings.Contains(c, "secret-slug") || strings.Contains(c, repo)) {
			t.Fatalf("PR에 slug·경로: %s", c)
		}
	}
	if out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output(); strings.Count(string(out), "\n") != 1 {
		t.Fatalf("임시 worktree가 남음: %s", out)
	}

	// Go 파일을 바꿨는데 go vet이 실패하면 push·PR을 하지 않는다(종료 코드 1).
	s = &stubRunner{prList: "[]"}
	p = &recordPatcher{edit: func(dir string) error {
		f := filepath.Join(dir, "internal", "worker", "task_check.go")
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			return err
		}
		return os.WriteFile(f, []byte("package worker\n\nfunc x( {\n"), 0o644)
	}}
	failVet := func(context.Context, string) error { return fmt.Errorf("go 실패(종료 코드 1)") }
	code, _, stderr = runRetroPatchApp(s, p.patch, failVet, "--patch", "--create-pr", "--repo", repo)
	if code != exitError || !strings.Contains(stderr, "go vet") || s.called("git push") || s.called("gh pr create") {
		t.Fatalf("go vet 실패 = %d %s %v", code, stderr, s.calls)
	}

	// 범위 밖 파일을 바꾸면 PR을 만들지 않는다.
	s = &stubRunner{prList: "[]"}
	p = &recordPatcher{edit: func(dir string) error { return os.WriteFile(filepath.Join(dir, "evil.sh"), []byte("x"), 0o644) }}
	code, _, stderr = runRetroPatchApp(s, p.patch, noVet, "--patch", "--create-pr", "--repo", repo)
	if code != exitError || !strings.Contains(stderr, "허용 대상 밖") || s.called("git push") || s.called("gh pr create") {
		t.Fatalf("범위 밖 = %d %s %v", code, stderr, s.calls)
	}
}

// TestRetroPatchUnattributedOnly는 대상 파일이 있는 원인 후보가 없으면 CLI를 실행하지 않고 건너뛰는지(0) 본다.
func TestRetroPatchUnattributedOnly(t *testing.T) {
	repo := retroEnv(t, 1) // spec 피드백 1 + 개입 1 = 2건, 어느 후보 기준에도 못 미쳐 귀속 불가
	writeTestConfig(t, `{"retro": {"enabled": true, "allowedRepos": ["github.com/me/proj"], "minCount": 2}}`)
	s := &stubRunner{prList: "[]"}
	p := &recordPatcher{edit: writeSkill}
	code, out, stderr := runRetroPatchApp(s, p.patch, noVet, "--patch", "--create-pr", "--repo", repo, "--json")
	var res retroPatchOutput
	if code != exitOK || json.Unmarshal([]byte(out), &res) != nil || res.Status != retro.PatchSkippedNoTargets || !res.Skipped {
		t.Fatalf("귀속 불가뿐 = %d %s %s", code, out, stderr)
	}
	if p.called || s.called("git worktree") || s.called("gh ") || s.called("git push") {
		t.Fatalf("CLI·원격에 닿음: %v", s.calls)
	}
}

// TestRetroPatchMissingTargets는 대상 파일이 기본 브랜치에 하나도 없으면 CLI를 실행하지 않고 건너뛰는지(0) 본다.
func TestRetroPatchMissingTargets(t *testing.T) {
	repo := retroEnv(t, 3)
	writeTestConfig(t, `{"retro": {"enabled": true, "allowedRepos": ["github.com/me/proj"], "minCount": 3}}`)
	s := &stubRunner{prList: "[]"}
	p := &recordPatcher{edit: writeSkill}
	code, out, stderr := runRetroPatchApp(s, p.patch, noVet, "--patch", "--create-pr", "--repo", repo, "--json")
	var res retroPatchOutput
	if code != exitOK || json.Unmarshal([]byte(out), &res) != nil || res.Status != retro.PatchSkippedMissingTargets || !res.Skipped ||
		!slices.Contains(res.MissingTargets, "skills/cos/SKILL.md") {
		t.Fatalf("대상 없음 = %d %s %s", code, out, stderr)
	}
	if p.called || s.called("git worktree") || s.called("git push") || s.called("gh pr create") {
		t.Fatalf("CLI·worktree·push에 닿음: %v", s.calls)
	}
	code, out, _ = runRetroPatchApp(s, p.patch, noVet, "--patch", "--create-pr", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "일반 파일로 없습니다") || p.called {
		t.Fatalf("대상 없음 = %d %s", code, out)
	}
}

// TestRetroIncludeTranscripts는 --include-transcripts가 허용 저장소로 귀속된 세션만 transcript 보조 분류로 세고
// (확인하지 못한 세션은 제외 수로만), 신호 합계·minCount에 넣지 않으며, 로컬 리포트에는 저장소별 표를, 미리보기(외부
// 산출물)에는 대상 저장소 개수만 내는지 본다. 어떤 출력에도 발화 원문·비밀값·세션 ID·로컬 경로가 없어야 한다.
func TestRetroIncludeTranscripts(t *testing.T) {
	repo := retroEnv(t, 3)
	writeRetroConfig(t, true, "github.com/me/proj", "github.com/me/other")
	plain := transcriptEnv(t, repo)

	code, out, stderr := runRetroApp(nil, "--json")
	if code != exitOK || strings.Contains(out, `"transcript"`) {
		t.Fatalf("플래그 없이 transcript가 나옴 = %d %s %s", code, out, stderr)
	}

	code, out, stderr = runRetroApp(nil, "--json", "--include-transcripts")
	if code != exitOK {
		t.Fatalf("--json --include-transcripts: %d %s", code, stderr)
	}
	var r retro.Report
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	ts := r.Summary.Transcript
	if r.Summary.Total != 6 || ts == nil || ts.Confidence != retro.Transcript || ts.SessionsScanned != 3 || ts.SessionsMatched != 2 || ts.SessionsExcluded != 1 ||
		ts.Messages != 4 || ts.Kinds != (retro.KindCounts{Redo: 1, Reject: 2, Wrong: 1}) || ts.ByCategory["verify"] != 1 || ts.ByCategory["scope"] != 1 {
		t.Fatalf("로컬 집계 = total %d %+v", r.Summary.Total, ts)
	}
	if p, o := ts.ByRepo["github.com/me/proj"], ts.ByRepo["github.com/me/other"]; len(ts.ByRepo) != 2 || p.Sessions != 1 || p.Kinds != (retro.KindCounts{Redo: 1, Reject: 1, Wrong: 1}) || o.Kinds != (retro.KindCounts{Reject: 1}) {
		t.Fatalf("저장소별 = %+v", ts.ByRepo)
	}
	assertNoTranscriptLeak(t, "로컬 JSON", out, plain)

	code, out, _ = runRetroApp(nil, "--include-transcripts")
	if code != exitOK || !strings.Contains(out, "## 대화 로그 보조 분류 (transcript)") || !strings.Contains(out, "세션 3개 중 허용 저장소로 귀속 2개, 제외 1개") ||
		!strings.Contains(out, "| github.com/me/proj | 1 | 3 | 1/1/1 |") || !strings.Contains(out, "| github.com/me/other | 1 | 1 | 0/1/0 |") {
		t.Fatalf("로컬 리포트 = %d %s", code, out)
	}
	assertNoTranscriptLeak(t, "로컬 리포트", out, plain)

	code, out, stderr = runRetroApp(&stubRunner{}, "--dry-run", "--repo", repo, "--json", "--include-transcripts")
	if code != exitOK {
		t.Fatalf("dry-run: %d %s", code, stderr)
	}
	var p retroPreview
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	pt := p.Summary.Transcript
	if p.Signals != 4 || p.Summary.Total != 4 || pt == nil || pt.Omitted || pt.Kinds != (retro.KindCounts{Redo: 1, Reject: 1, Wrong: 1}) || pt.ByCategory["scope"] != 1 ||
		pt.SessionsMatched != 0 || pt.Messages != 0 || pt.SessionsScanned != 0 || pt.SessionsExcluded != 0 || pt.ByRepo != nil {
		t.Fatalf("미리보기 집계 = signals %d %+v", p.Signals, pt)
	}
	if !strings.Contains(p.Body, "## 대화 로그 보조 분류 (transcript)") || !strings.Contains(p.Body, "| 1 | 1 | 1 | 3 |") || strings.Contains(p.Body, "세션:") {
		t.Fatalf("본문 transcript 절:\n%s", p.Body)
	}
	assertNoTranscriptLeak(t, "미리보기 JSON", out, plain, repo, "me/other", "byRepo", "sessionsScanned", "sessionsExcluded", "sessionsMatched", `"messages"`)

	code, out, _ = runRetroApp(&stubRunner{}, "--dry-run", "--repo", repo, "--include-transcripts")
	if code != exitOK || !strings.Contains(out, "신호: 4건") ||
		!strings.Contains(out, "대화 로그 보조 분류(transcript): redo 1 · reject 1 · wrong 1 (minCount에 넣지 않음)") {
		t.Fatalf("미리보기 = %d %s", code, out)
	}
	assertNoTranscriptLeak(t, "미리보기", out, plain, "me/other", "제외 1", "세션 1개", "세션:")

	// 대상 저장소의 transcript 합계(3)가 유효 minCount(4) 미만이면 외부 산출물에 개수를 싣지 않는다.
	code, out, stderr = runRetroApp(&stubRunner{}, "--dry-run", "--repo", repo, "--json", "--include-transcripts", "--min-count", "4")
	if code != exitOK {
		t.Fatalf("dry-run --min-count 4: %d %s", code, stderr)
	}
	p = retroPreview{}
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	if pt := p.Summary.Transcript; pt == nil || !pt.Omitted || pt.Kinds.Total() != 0 || !strings.Contains(out, `"transcript":{"confidence":"transcript","omitted":true}`) {
		t.Fatalf("minCount 미만 미리보기 JSON = %s", out)
	}
	if !strings.Contains(p.Body, "minCount 미만으로 생략") || strings.Contains(p.Body, "| 1 | 1 | 1 | 3 |") {
		t.Fatalf("minCount 미만 본문:\n%s", p.Body)
	}
	code, out, _ = runRetroApp(&stubRunner{}, "--dry-run", "--repo", repo, "--include-transcripts", "--min-count", "4")
	if code != exitOK || !strings.Contains(out, "대화 로그 보조 분류(transcript): minCount 미만으로 생략") || strings.Contains(out, "redo 1 · reject 1") {
		t.Fatalf("minCount 미만 미리보기 = %d %s", code, out)
	}

	// 허용 목록이 비면 모든 세션을 뺀다(fail-closed).
	writeRetroConfig(t, true)
	code, out, _ = runRetroApp(nil, "--json", "--include-transcripts")
	r = retro.Report{}
	if err := json.Unmarshal([]byte(out), &r); code != exitOK || err != nil || r.Summary.Transcript == nil ||
		r.Summary.Transcript.SessionsScanned != 0 || r.Summary.Transcript.SessionsMatched != 0 || r.Summary.Transcript.SessionsExcluded != 0 || r.Summary.Transcript.Kinds.Total() != 0 {
		t.Fatalf("허용 목록 없음 = %d %s", code, out)
	}
}

// TestTranscriptScanError는 스캔 실패 문구가 원인(시간 제한·취소·그 밖)에 맞고 원래 오류 문자열(경로)을 싣지 않는지 본다.
func TestTranscriptScanError(t *testing.T) {
	cases := map[string]struct {
		err        error
		want, deny string
	}{
		"시간 제한": {fmt.Errorf("walk /home/u/.codex: %w", context.DeadlineExceeded), "시간 제한", "취소"},
		"취소":    {fmt.Errorf("walk /home/u/.codex: %w", context.Canceled), "취소됨", "시간"},
		"그 밖":   {fmt.Errorf("open /home/u/.codex/x.jsonl: denied"), "끝내지 못했습니다", "시간"},
	}
	for name, c := range cases {
		msg := transcriptScanError(c.err).Error()
		if !strings.Contains(msg, c.want) || strings.Contains(msg, c.deny) || strings.Contains(msg, "/home/u") {
			t.Errorf("%s: %q", name, msg)
		}
	}
}

// wtConfigStub은 toplevel이 아닌 폴더(임시 worktree)에서 config --list를 부를 때만 저장소 범위 원격 설정을 보인다.
type wtConfigStub struct {
	*stubRunner
	toplevel string
	readErr  bool // 참이면 설정을 보이는 대신 읽기에 실패한다
}

func (w wtConfigStub) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	if name == "git" && len(args) > 1 && args[0] == "config" && args[1] == "--list" && dir != w.toplevel {
		w.calls = append(w.calls, name+" "+strings.Join(args, " "))
		if w.readErr {
			return "", errors.New("git config 실패(종료 코드 128)")
		}
		return "worktree\x00core.sshcommand\x00", nil
	}
	return w.stubRunner.Run(ctx, dir, name, args...)
}

// TestRetroRepoRemoteConfig는 대상 저장소 local 범위의 원격 인증·전송 설정이 있으면 문서 PR·패치 PR 모두 종료 코드 5로
// 막고(키 이름·범위만 알리고 값은 싣지 않음), 미리보기는 차단을 보이되 0이며, 같은 설정이 전역 범위에만 있으면 막지 않고,
// push 직전 재확인에서 발견해도 종료 코드 5인지 본다(실제 git, 격리된 임시 저장소).
func TestRetroRepoRemoteConfig(t *testing.T) {
	const value = "ssh -i VALUE-MUST-NOT-LEAK"
	repo := retroEnv(t, 5)
	commitPatchTargets(t, repo)
	writeRetroConfig(t, true, "github.com/me/proj")
	gitConfig := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", repo, "config"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git config %v: %v %s", args, err, out)
		}
	}
	remote := func(s *stubRunner) bool {
		return s.called("git ls-remote --heads") || s.called("git ls-remote --symref") || s.called("git fetch") ||
			s.called("git push") || s.called("gh ") || s.called("git worktree")
	}

	gitConfig("core.sshCommand", value)
	s := &stubRunner{prList: "[]"}
	code, out, stderr := runRetroApp(s, "--create-pr", "--repo", repo, "--json")
	if code != exitPolicy || !strings.Contains(stderr, "정책 차단") || !strings.Contains(stderr, "local core.sshCommand") ||
		!strings.Contains(out, `"status":"blocked"`) {
		t.Fatalf("문서 PR = %d %s %s", code, out, stderr)
	}
	if strings.Contains(stderr+out, "VALUE-MUST-NOT-LEAK") || strings.Contains(stderr+out, repo) || remote(s) {
		t.Fatalf("값·경로 노출 또는 원격 호출: %s %s %v", stderr, out, s.calls)
	}
	s = &stubRunner{prList: "[]"}
	p := &recordPatcher{edit: writeSkill}
	code, out, stderr = runRetroPatchApp(s, p.patch, noVet, "--patch", "--create-pr", "--repo", repo)
	if code != exitPolicy || !strings.Contains(stderr, "local core.sshCommand") || p.called || remote(s) {
		t.Fatalf("패치 PR = %d %s %s patcher=%v %v", code, out, stderr, p.called, s.calls)
	}
	code, out, _ = runRetroApp(&stubRunner{}, "--dry-run", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "정책 검사: 차단") || !strings.Contains(out, "local core.sshCommand") || strings.Contains(out, "VALUE-MUST-NOT-LEAK") {
		t.Fatalf("미리보기 = %d %s", code, out)
	}

	// 같은 설정이 전역 범위에만 있으면 정상 인증이므로 막지 않는다.
	gitConfig("--unset", "core.sshCommand")
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[core]\n\tsshCommand = "+value+"\n[credential]\n\thelper = store\n[http]\n\tproxy = http://proxy.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	s = &stubRunner{prList: "[]"}
	code, out, stderr = runRetroApp(s, "--create-pr", "--repo", repo)
	if code != exitOK || !s.called("git push") || !s.called("gh pr create") {
		t.Fatalf("전역 설정만 있을 때 = %d %s %s %v", code, out, stderr, s.calls)
	}

	// 정책 검사 뒤 임시 worktree에서 생긴 설정은 push 직전 재확인이 막는다(종료 코드 5). JSON은 처음부터 막힌 경우와
	// 같게 policy.allowed false와 차단 사유를 싣는다.
	w := wtConfigStub{stubRunner: &stubRunner{prList: "[]"}, toplevel: repo}
	code, out, stderr = runRetroPatchApp(w, p.patch, noVet, "--patch", "--create-pr", "--repo", repo, "--json")
	if code != exitPolicy || !strings.Contains(stderr, "worktree core.sshCommand") || w.called("git push") || w.called("gh pr create") {
		t.Fatalf("push 직전 재확인 = %d %s %v", code, stderr, w.calls)
	}
	checkBlockedJSON(t, out, "worktree core.sshCommand")

	// push 직전 재확인에서 설정을 읽지 못해도 fail-closed 정책 차단이다(종료 코드 5).
	w = wtConfigStub{stubRunner: &stubRunner{prList: "[]"}, toplevel: repo, readErr: true}
	code, out, stderr = runRetroPatchApp(w, p.patch, noVet, "--patch", "--create-pr", "--repo", repo, "--json")
	if code != exitPolicy || !strings.Contains(stderr, "정책 차단") || !strings.Contains(stderr, "읽지 못해") || w.called("git push") || w.called("gh pr create") {
		t.Fatalf("push 직전 재확인 읽기 실패 = %d %s %v", code, stderr, w.calls)
	}
	checkBlockedJSON(t, out, "읽지 못해")
	w = wtConfigStub{stubRunner: &stubRunner{prList: "[]"}, toplevel: repo, readErr: true}
	code, out, stderr = runRetroApp(w, "--create-pr", "--repo", repo, "--json")
	if code != exitPolicy || !strings.Contains(stderr, "읽지 못해") || w.called("git push") || w.called("gh pr create") {
		t.Fatalf("문서 PR push 직전 재확인 읽기 실패 = %d %s %v", code, stderr, w.calls)
	}
	checkBlockedJSON(t, out, "읽지 못해")
}

// checkBlockedJSON은 차단 JSON의 status·policy.allowed·policy.reasons가 서로 맞는지 본다.
func checkBlockedJSON(t *testing.T, out, reason string) {
	t.Helper()
	var got struct {
		Status string `json:"status"`
		Policy struct {
			Allowed bool     `json:"allowed"`
			Reasons []string `json:"reasons"`
		} `json:"policy"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("JSON: %v %s", err, out)
	}
	if got.Status != "blocked" || got.Policy.Allowed || len(got.Policy.Reasons) != 1 || !strings.Contains(got.Policy.Reasons[0], reason) {
		t.Fatalf("차단 JSON = %+v", got)
	}
}
