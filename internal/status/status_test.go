package status

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/session"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

var now = time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC) // 14:00 KST

// gitEnv는 사용자·시스템 git 설정의 영향을 받지 않게 한다.
func gitEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git이 없어 건너뜀")
	}
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// newRepo는 main 브랜치 저장소와 steward/fix-login worktree 하나를 만든다.
func newRepo(t *testing.T) string {
	t.Helper()
	gitEnv(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "init")
	gitRun(t, repo, "worktree", "add", "-q", filepath.Join(base, "repo-wt", "fix-login"), "-b", "steward/fix-login")
	gitRun(t, repo, "branch", "feature/other")
	return repo
}

func baseInput(stateDir, repo string) Input {
	return Input{
		StateDir: stateDir, Repo: repo, Events: 10, StaleIdle: 2 * time.Hour, MaxWorkers: 3, Now: now,
		Models: map[string]string{"codex": "gpt-x"},
		Alive:  func(pid int) bool { return pid == 1111 },
	}
}

func TestEmptyStateOutsideGit(t *testing.T) {
	gitEnv(t)
	outside := t.TempDir()
	s := Collect(context.Background(), baseInput(t.TempDir(), outside))
	if s.Repo.InRepo || s.Repo.Error != "" {
		t.Fatalf("git 저장소 밖은 오류 없이 InRepo=false: %+v", s.Repo)
	}
	if len(s.Attention) != 0 || len(s.Workers) != 0 || len(s.Events) != 0 || len(s.Errors) != 0 {
		t.Fatalf("빈 상태 = %+v", s)
	}
	if len(s.CLIs) != 4 || s.CLIs[0].CLI != "claude" || s.CLIs[1].Model != "gpt-x" || s.CLIs[2].Model != "agy-run" || s.CLIs[3].Model != "claude-opus-5-5-high" {
		t.Fatalf("CLI = %+v", s.CLIs)
	}

	var b bytes.Buffer
	if err := Render(&b, s, RenderOptions{}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"steward status", "2026-12-21 14:00:00 KST", "Attention (0)", "Nothing needs attention.",
		"No workers recorded.", "CLI usage", "✓ ready", "Not inside a git repo.", "No events.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("출력에 %q가 없음:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatal("색상이 꺼져 있으면 ANSI 코드가 없어야 함")
	}
	if strings.Contains(out, "Ctrl+C") {
		t.Fatal("watch가 아니면 종료 안내가 없어야 함")
	}
	if got := Compact(s, false); got != "steward | attention 0 | workers 0 | CLI: claude✓ codex✓ agy✓ cursor✓ | wt -" {
		t.Fatalf("compact = %q", got)
	}
}

// mixedState는 워커(진행·사람 리뷰·막힘·유휴·PID 생존/소멸·완료), 쿨다운, 이벤트를 기록한다.
func mixedState(t *testing.T, repo string) string {
	t.Helper()
	dir := t.TempDir()
	s := state.Open(dir)
	h := func(d time.Duration) time.Time { return now.Add(-d) }
	err := s.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{
			{Slug: "fix-login", CLI: "claude", Model: "opus", Status: "running", Branch: "steward/fix-login", Worktree: filepath.Join(filepath.Dir(repo), "repo-wt", "fix-login"), RepoRoot: repo, PID: 1111, CreatedAt: h(65 * time.Minute), UpdatedAt: h(3 * time.Hour)},
			{Slug: "add-api", CLI: "codex", Status: "review", Branch: "steward/add-api", CreatedAt: h(30 * time.Minute), UpdatedAt: h(5 * time.Minute)},
			{Slug: "fix-db", CLI: "claude", Status: "blocked", CreatedAt: h(time.Hour), UpdatedAt: h(10 * time.Minute)},
			{Slug: "old-job", CLI: "agy", Status: "running", CreatedAt: h(5 * time.Hour), UpdatedAt: h(3 * time.Hour)},
			{Slug: "crashed", CLI: "codex", Status: "running", PID: 2222, CreatedAt: h(20 * time.Minute), UpdatedAt: h(20 * time.Minute)},
			{Slug: "shipped", CLI: "claude", Status: "done", CreatedAt: h(9 * time.Hour), UpdatedAt: h(8 * time.Hour)},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.UpdateLimits(func([]state.Limit) ([]state.Limit, error) {
		return []state.Limit{{CLI: "codex", Until: now.Add(13*time.Minute + 30*time.Second), RecordedAt: h(time.Minute)}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	events := []state.Event{
		{At: h(2 * 24 * time.Hour), Type: state.EventReviewFailed, Slug: "ancient"},
		{At: h(40 * time.Minute), Type: state.EventReviewFailed, Slug: "add-api", CLI: "claude"},
		{At: h(30 * time.Minute), Type: state.EventReviewFailed, Slug: "fixed-later"},
		{At: h(20 * time.Minute), Type: state.EventReviewPassed, Slug: "fixed-later"},
		{At: h(10 * time.Minute), Type: state.EventCLILimited, CLI: "codex", Detail: "쿨다운 14:14 KST까지"},
		{At: h(time.Minute), Type: state.EventWorkerUpdated, Slug: "add-api", Status: "review"},
	}
	for _, e := range events {
		if err := s.AppendEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestMixedStateRender(t *testing.T) {
	repo := newRepo(t)
	stateDir := mixedState(t, repo)
	in := baseInput(stateDir, repo)
	in.Events = 3
	s := Collect(context.Background(), in)

	kinds := map[string][]string{}
	for _, a := range s.Attention {
		kinds[a.Kind] = append(kinds[a.Kind], a.Slug)
	}
	want := map[string][]string{
		AttentionBlocked:     {"fix-db"},
		AttentionReviewGate:  {"add-api"},
		AttentionProcessGone: {"crashed"},
		AttentionStale:       {"old-job"},
		AttentionReview:      {"add-api"},
	}
	for k, slugs := range want {
		if strings.Join(kinds[k], ",") != strings.Join(slugs, ",") {
			t.Errorf("확인 필요 %s = %v, want %v", k, kinds[k], slugs)
		}
	}
	if len(s.Attention) != 5 || s.Attention[0].Kind != AttentionBlocked {
		t.Fatalf("확인 필요 = %+v", s.Attention)
	}

	byslug := map[string]Worker{}
	for _, w := range s.Workers {
		byslug[w.Slug] = w
	}
	if w := byslug["fix-login"]; w.Alive == nil || !*w.Alive || w.Stale {
		t.Fatalf("살아 있는 PID는 유휴 초과로 보지 않음: %+v", w)
	}
	if w := byslug["shipped"]; w.Alive != nil || w.Stale {
		t.Fatalf("완료 워커 = %+v", w)
	}

	if len(s.Worktrees) != 1 || s.Worktrees[0].Slug != "fix-login" || s.Worktrees[0].Cleanable {
		t.Fatalf("worktree = %+v", s.Worktrees)
	}
	if len(s.Events) != 3 || s.Events[0].Type != state.EventWorkerUpdated || s.Events[2].Type != state.EventReviewPassed {
		t.Fatalf("이벤트는 최근 3건을 최신순으로: %+v", s.Events)
	}

	t.Setenv("HOME", filepath.Dir(repo))
	var b bytes.Buffer
	if err := Render(&b, s, RenderOptions{Watch: true, Interval: 2 * time.Second}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	home := filepath.Dir(repo)
	for _, want := range []string{
		"refresh every 2s · Ctrl+C to quit",
		"Attention (5)", "✖ blocked", "✖ review gate", "✖ process gone", "▲ idle too long", "● waiting for human review",
		"Workers (active 5/3)", "claude(opus)", "~/repo-wt/fix-login", "1h05m", "1111 running", "2222 missing", "5h00m (idle 3h00m)",
		"✗ cooldown", "14m", "12-21 14:13 KST", "gpt-x",
		"repo repo (base branch main)", "keep",
		"Recent events (3)", "12-21 13:59:00", "worker_updated", "review_passed", "codex · 쿨다운 14:14 KST까지",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("출력에 %q가 없음", want)
		}
	}
	if strings.Contains(out, home) {
		t.Error("홈 아래 worktree 경로는 ~로 줄여야 함")
	}
	if strings.Contains(out, "feature/other") {
		t.Error("steward/가 아닌 브랜치는 보이면 안 됨")
	}
	if t.Failed() {
		t.Log(out)
	}

	got := Compact(s, false)
	if got != "steward | attention 5 | workers 5(Running3 Human-review1 Blocked1) | CLI: claude✓ codex✗(14m) agy✓ cursor✓ | wt 1" {
		t.Fatalf("compact = %q", got)
	}
}

// TestReviewingNotAttention은 에이전트 리뷰(reviewing)가 활성 워커로 세이고 표에 보이지만
// 확인 필요에는 오르지 않으며, 사람 리뷰(review)만 오르는지 확인한다.
func TestReviewingNotAttention(t *testing.T) {
	gitEnv(t)
	dir := t.TempDir()
	st := state.Open(dir)
	h := func(d time.Duration) time.Time { return now.Add(-d) }
	err := st.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{
			{Slug: "agent-rev", CLI: "codex", Status: "reviewing", CreatedAt: h(time.Hour), UpdatedAt: h(time.Minute)},
			{Slug: "human-rev", CLI: "claude", Status: "review", CreatedAt: h(time.Hour), UpdatedAt: h(time.Minute)},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	snap := Collect(context.Background(), baseInput(dir, t.TempDir()))
	if len(snap.Attention) != 1 || snap.Attention[0].Kind != AttentionReview || snap.Attention[0].Slug != "human-rev" {
		t.Fatalf("확인 필요는 사람 리뷰만: %+v", snap.Attention)
	}
	if !strings.HasPrefix(snap.Attention[0].Message, "Waiting for human review") {
		t.Fatalf("메시지 = %q", snap.Attention[0].Message)
	}

	var b bytes.Buffer
	if err := Render(&b, snap, RenderOptions{}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"Workers (active 2/3)", "Agent review", "Human review", "● waiting for human review"} {
		if !strings.Contains(out, want) {
			t.Errorf("출력에 %q가 없음:\n%s", want, out)
		}
	}
	if got := Compact(snap, false); !strings.Contains(got, "attention 1 | workers 2(Agent-review1 Human-review1)") {
		t.Fatalf("compact = %q", got)
	}
}

func TestSnapshotJSON(t *testing.T) {
	repo := newRepo(t)
	s := Collect(context.Background(), baseInput(mixedState(t, repo), repo))
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"version", "generatedAt", "attention", "workers", "clis", "worktrees", "events"} {
		if _, ok := m[k]; !ok {
			t.Errorf("JSON에 %s가 없음", k)
		}
	}
	if string(m["version"]) != "1" || string(m["generatedAt"]) != `"2026-12-21T05:00:00Z"` {
		t.Fatalf("version·generatedAt = %s %s", m["version"], m["generatedAt"])
	}
	var clis []CLI
	json.Unmarshal(m["clis"], &clis)
	if clis[1].Available || clis[1].RemainingSeconds != 810 || clis[1].Until == nil {
		t.Fatalf("codex 쿨다운 = %+v", clis[1])
	}

	empty := Collect(context.Background(), baseInput(t.TempDir(), t.TempDir()))
	data, _ = json.Marshal(empty)
	for _, k := range []string{`"attention":[]`, `"workers":[]`, `"worktrees":[]`, `"events":[]`, `"inRepo":false`} {
		if !strings.Contains(string(data), k) {
			t.Errorf("빈 상태 JSON에 %s가 없음: %s", k, data)
		}
	}
}

func TestColor(t *testing.T) {
	repo := newRepo(t)
	s := Collect(context.Background(), baseInput(mixedState(t, repo), repo))
	var on, off bytes.Buffer
	Render(&on, s, RenderOptions{Color: true})
	Render(&off, s, RenderOptions{Color: false})
	if !strings.Contains(on.String(), colorRed) || !strings.Contains(on.String(), colorReset) {
		t.Fatal("색상이 켜지면 ANSI 코드가 있어야 함")
	}
	if strings.Contains(off.String(), "\x1b[") || strings.Contains(Compact(s, false), "\x1b[") {
		t.Fatal("--no-color면 ANSI 코드가 없어야 함")
	}
	// 색상 코드는 정렬 폭에 들어가지 않는다: 색을 지우면 같은 출력이어야 한다.
	stripped := on.String()
	for _, c := range []string{colorReset, colorBold, colorDim, colorRed, colorGreen, colorYellow, colorBlue, colorCyan} {
		stripped = strings.ReplaceAll(stripped, c, "")
	}
	if stripped != off.String() {
		t.Fatalf("색상만 다른 같은 출력이어야 함\n%s\n---\n%s", stripped, off.String())
	}
}

func TestCorruptStateDoesNotStop(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "workers.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitEnv(t)
	s := Collect(context.Background(), baseInput(dir, t.TempDir()))
	if len(s.Errors) != 1 || len(s.Attention) != 1 || s.Attention[0].Kind != AttentionStateError {
		t.Fatalf("손상된 상태 파일은 확인 필요로 보여야 함: %+v", s)
	}
	if _, err := os.Stat(filepath.Join(dir, "workers.json")); err != nil {
		t.Fatal("상태 뷰는 파일을 옮기면 안 됨")
	}
}

// syncBuffer는 Watch가 쓰는 동안 테스트가 읽어도 경쟁이 없게 한다.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestWatchRestoresTerminalOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out syncBuffer
	var mu sync.Mutex
	frames := 0
	done := make(chan error, 1)
	go func() {
		done <- Watch(ctx, &out, 10*time.Millisecond, true, func() string {
			mu.Lock()
			defer mu.Unlock()
			frames++
			if frames == 3 {
				cancel()
			}
			return "줄1\n줄2\n"
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("취소 후 끝나야 함")
	}
	got := out.String()
	if !strings.HasPrefix(got, altScreenOn+cursorHide) {
		t.Fatalf("대체 화면·커서 숨김으로 시작해야 함: %q", got)
	}
	if !strings.HasSuffix(got, cursorShow+altScreenOff) {
		t.Fatalf("커서·화면을 되돌리고 끝나야 함: %q", got)
	}
	if strings.Count(got, cursorHome) != 3 || !strings.Contains(got, "줄1"+clearLineEnd+"\n") {
		t.Fatalf("프레임마다 커서 홈으로 덮어써야 함: %q", got)
	}
}

func TestWatchAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	if err := Watch(ctx, &out, time.Second, true, func() string { return "x\n" }); err != nil {
		t.Fatal(err)
	}
	if out.String() != altScreenOn+cursorHide+cursorShow+altScreenOff {
		t.Fatalf("취소된 ctx면 그리지 않고 복원만 해야 함: %q", out.String())
	}
}

func TestWatchNonTTYHasNoControlCodes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	n := 0
	err := Watch(ctx, &out, time.Millisecond, false, func() string {
		n++
		if n == 2 {
			cancel()
		}
		return "frame\n"
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "frame\n\nframe\n" {
		t.Fatalf("비-TTY 출력 = %q", out.String())
	}
}

func TestShortDuration(t *testing.T) {
	cases := map[time.Duration]string{
		0: "0m", 30 * time.Second: "<1m", time.Minute: "1m", 13*time.Minute + 30*time.Second: "14m",
		65 * time.Minute: "1h05m", 50 * time.Hour: "2d2h",
	}
	for d, want := range cases {
		if got := ShortDuration(d); got != want {
			t.Errorf("ShortDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestProcessAlive(t *testing.T) {
	if !ProcessAlive(os.Getpid()) {
		t.Fatal("자기 자신은 살아 있어야 함")
	}
	if ProcessAlive(0) || ProcessAlive(-1) {
		t.Fatal("0 이하 PID는 살아 있지 않음")
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Skip("true를 실행할 수 없음")
	}
	if ProcessAlive(cmd.Process.Pid) {
		t.Fatal("끝나고 회수된 프로세스는 살아 있지 않아야 함")
	}
}

// TestRenderStripsControlChars는 상태 파일·설정·git에서 온 글자의 제어 문자(ESC·OSC·C1)가
// 렌더 결과에 남지 않는지 확인한다(색상을 꺼서 렌더러 자체의 ESC도 없게 둔다).
func TestRenderStripsControlChars(t *testing.T) {
	const esc = "\x1b[2J\x1b]0;pwned\x07\u009b31m\x7f\r\n"
	s := Snapshot{
		GeneratedAt: now,
		Attention:   []Attention{{Kind: "x" + esc, Slug: "job" + esc, Message: "msg" + esc}},
		Workers:     []Worker{{Slug: "job" + esc, Status: "running", CLI: "claude" + esc, Model: "opus" + esc, Branch: "steward/job" + esc, Worktree: "/tmp/wt" + esc}},
		CLIs:        []CLI{{CLI: "codex" + esc, Model: "gpt" + esc, Available: true}},
		Repo:        Repo{Path: "/tmp/repo" + esc, InRepo: true, Base: "main" + esc},
		Worktrees:   []Worktree{{Slug: "job" + esc, Branch: "steward/job" + esc, Reason: "why" + esc}},
		Events:      []state.Event{{At: now, Type: "review_failed" + esc, Slug: "job" + esc, CLI: "claude" + esc, Status: "done" + esc, Detail: "리뷰 모델 " + esc}},
	}
	hasControl := func(out string) bool {
		for _, r := range strings.ReplaceAll(out, "\n", "") {
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
				return true
			}
		}
		return false
	}
	var b bytes.Buffer
	if err := Render(&b, s, RenderOptions{}); err != nil {
		t.Fatal(err)
	}
	if hasControl(b.String()) {
		t.Fatalf("렌더 결과에 제어 문자가 남음: %q", b.String())
	}
	if !strings.Contains(b.String(), "opus[2J]0;pwned31m") {
		t.Fatalf("제어 문자만 지우고 나머지 글자는 남겨야 함: %q", b.String())
	}
	if c := Compact(s, false); hasControl(c) {
		t.Fatalf("한 줄 요약에 제어 문자가 남음: %q", c)
	}
	s.Repo.Error = "fatal" + esc
	b.Reset()
	Render(&b, s, RenderOptions{})
	if hasControl(b.String()) {
		t.Fatalf("저장소 오류에 제어 문자가 남음: %q", b.String())
	}
	if got := StripControl("a\x00b\x1fc\x7fd\u0080e\u009ff한글"); got != "abcdef한글" {
		t.Fatalf("StripControl = %q", got)
	}
}

// TestAttentionNextHints는 확인 필요 항목마다 다음 할 일이 붙고, 메모가 가장 길게 맞는 slug에 붙는지 확인한다.
func TestAttentionNextHints(t *testing.T) {
	gitEnv(t)
	dir := t.TempDir()
	s := state.Open(dir)
	h := func(d time.Duration) time.Time { return now.Add(-d) }
	err := s.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{
			{Slug: "fix", CLI: "claude", Status: "review", CreatedAt: h(time.Hour), UpdatedAt: h(time.Minute)},
			{Slug: "fix-login", CLI: "codex", Status: "review", CreatedAt: h(time.Hour), UpdatedAt: h(time.Minute)},
			{Slug: "add-api", CLI: "codex", Status: "blocked", CreatedAt: h(time.Hour), UpdatedAt: h(time.Minute)},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.UpdateReviews(func([]state.Review) ([]state.Review, error) {
		return []state.Review{
			{Slug: "fix", Impl: []state.ReviewImpl{{CLI: "claude", Model: "claude-opus-5-5"}}},
			{Slug: "fix-login", Impl: []state.ReviewImpl{{CLI: "codex", Model: "gpt-6-sol"}, {CLI: "codex", Model: "gpt-9-new"}}},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []state.Event{
		{At: h(3 * time.Minute), Type: state.EventReviewFailed, Slug: "fix"},
		{At: h(2 * time.Minute), Type: state.EventReviewUnknown, Slug: "fix-login"},
	} {
		if err := s.AppendEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	notes := filepath.Join(dir, "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"fix-login-review.md", "fix-login-spec.md", "fix.md", "other-spec.md", "fix-notes.txt"} {
		if err := os.WriteFile(filepath.Join(notes, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	snap := Collect(context.Background(), baseInput(dir, t.TempDir()))
	next := map[string]string{}
	for _, a := range snap.Attention {
		next[a.Kind+"/"+a.Slug] = a.Next
	}
	for key, want := range map[string]string{
		AttentionBlocked + "/add-api":      "steward worker update add-api --status running",
		AttentionReviewGate + "/fix":       "steward route --task review --impl claude --live",
		AttentionReviewGate + "/fix-login": "gpt-9-new to modelGrades in config",
		AttentionReview + "/fix":           "steward review format --slug fix, then check it",
		AttentionReview + "/fix-login":     "Check review fix-login-review.md",
	} {
		if !strings.Contains(next[key], want) {
			t.Errorf("%s 다음 할 일 = %q, want %q 포함", key, next[key], want)
		}
	}
	if strings.Contains(next[AttentionReviewGate+"/fix-login"], "gpt-6-sol") {
		t.Error("등급표에 있는 모델은 안내하지 않음")
	}

	notesBy := map[string]string{}
	for _, w := range snap.Workers {
		notesBy[w.Slug] = strings.Join(w.Notes, ",")
	}
	if notesBy["fix"] != "fix.md" || notesBy["fix-login"] != "fix-login-review.md,fix-login-spec.md" || notesBy["add-api"] != "" {
		t.Fatalf("메모 = %v", notesBy)
	}
	if snap.NotesDir != notes {
		t.Fatalf("NotesDir = %q", snap.NotesDir)
	}

	var b bytes.Buffer
	if err := Render(&b, snap, RenderOptions{}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"→ Add gpt-9-new to modelGrades in config", "notes fix-login: fix-login-review.md · fix-login-spec.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("출력에 %q가 없음:\n%s", want, out)
		}
	}
}

// TestRenderWidthAndWrap는 화면 폭을 따르고, 긴 마지막 열·안내 줄을 그 열 위치에 맞춰 줄바꿈해 잘리지 않는지 확인한다.
func TestRenderWidthAndWrap(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	long := "/home/me/work/very-long-repository-name-wt/a-really-long-worktree-slug-for-testing"
	s := Snapshot{
		GeneratedAt: now, MaxWorkers: 3,
		Attention: []Attention{{Kind: AttentionReview, Slug: "w", Message: "리뷰 대기: 결과를 확인하세요",
			Next: "리뷰 결과를 steward review format --slug a-really-long-worktree-slug-for-testing로 저장한 뒤 확인하고 반영되면 done으로 바꾸세요"}},
		Workers: []Worker{{Slug: "w", Status: "review", CLI: "claude", Branch: "steward/w", Worktree: long}},
	}
	for _, width := range []int{80, 140} {
		var b bytes.Buffer
		if err := Render(&b, s, RenderOptions{Width: width}); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		for _, line := range strings.Split(out, "\n") {
			if DisplayWidth(line) > width {
				t.Errorf("폭 %d를 넘는 줄(%d): %q", width, DisplayWidth(line), line)
			}
		}
		joined := strings.Join(strings.Fields(out), "")
		for _, want := range []string{"~/work/very-long-repository-name-wt/a-really-long-worktree-slug-for-testing", "반영되면done으로바꾸세요"} {
			if !strings.Contains(joined, strings.ReplaceAll(want, " ", "")) {
				t.Errorf("폭 %d: 줄바꿈해도 %q 전체가 보여야 함:\n%s", width, want, out)
			}
		}
		if first := strings.SplitN(out, "\n", 2)[0]; DisplayWidth(first) != width {
			t.Errorf("머리글 폭 = %d, want %d", DisplayWidth(first), width)
		}
		if strings.Contains(out, "branch") {
			t.Error("브랜치가 모두 steward/<slug>면 브랜치 열을 빼야 함")
		}
	}
}

func TestWrapText(t *testing.T) {
	for _, tc := range []struct {
		in    string
		width int
		want  []string
	}{
		{"짧은 글", 20, []string{"짧은 글"}},
		{"aaaa bbbb cccc dddd eeee", 16, []string{"aaaa bbbb cccc", "dddd eeee"}},
		{"~/a/bbbbbbbb/cccccccc/dd", 16, []string{"~/a/bbbbbbbb/", "cccccccc/dd"}},
		{"가나다라마바사아자차카타", 16, []string{"가나다라마바사아", "자차카타"}},
		{"폭이 좁으면 그대로 둡니다", 10, []string{"폭이 좁으면 그대로 둡니다"}},
	} {
		if got := wrapText(tc.in, tc.width); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("wrapText(%q, %d) = %q, want %q", tc.in, tc.width, got, tc.want)
		}
	}
}

// PID가 살아 있는 워커는 유휴 초과로 보지 않지만, headless 로그가 유휴 기준 넘게 멈춰 있으면 no_output으로 올린다.
func TestSilentLiveWorker(t *testing.T) {
	gitEnv(t)
	dir := t.TempDir()
	h := func(d time.Duration) time.Time { return now.Add(-d) }
	err := state.Open(dir).UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{
			{Slug: "hung", CLI: "claude", Status: "running", PID: 1111, CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
			{Slug: "chatty", CLI: "claude", Status: "running", PID: 1111, CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
			{Slug: "no-log", CLI: "claude", Status: "running", PID: 1111, CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
			{Slug: "dead", CLI: "claude", Status: "running", PID: 2222, CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
			{Slug: "parked", CLI: "claude", Status: "done", PID: 1111, CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	for slug, age := range map[string]time.Duration{"hung": 3 * time.Hour, "chatty": time.Minute, "dead": 3 * time.Hour, "parked": 3 * time.Hour} {
		writeStartLog(t, dir, slug, h(4*time.Hour), h(age), false)
	}

	s := Collect(context.Background(), baseInput(dir, t.TempDir()))
	kinds := map[string][]string{}
	for _, a := range s.Attention {
		kinds[a.Kind] = append(kinds[a.Kind], a.Slug)
	}
	if got := strings.Join(kinds[AttentionNoOutput], ","); got != "hung" {
		t.Fatalf("no_output = %q, want hung (attention %+v)", got, s.Attention)
	}
	if got := strings.Join(kinds[AttentionProcessGone], ","); got != "dead" {
		t.Fatalf("process_gone = %q, want dead", got)
	}
	if got := strings.Join(kinds[AttentionStale], ","); got != "dead" {
		t.Fatalf("stale = %q, want dead(살아 있는 PID는 stale로 올리지 않음)", got)
	}
	for _, w := range s.Workers {
		if w.Slug == "hung" && (w.SilentSeconds != int64(3*time.Hour/time.Second) || !w.Silent) {
			t.Fatalf("hung = %+v", w)
		}
		if w.Slug != "hung" && w.Silent {
			t.Fatalf("%s는 무출력으로 보지 않음: %+v", w.Slug, w)
		}
	}

	var b bytes.Buffer
	if err := Render(&b, s, RenderOptions{Width: 120}); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.Contains(out, "▲ no output") || !strings.Contains(out, "no output for 3h") {
		t.Fatalf("화면에 무출력 항목이 없음:\n%s", out)
	}
}

// silentFixture는 PID 1111(살아 있음)인 running 워커 기록과 headless 로그(mtime 지정)를 만든다.
func silentFixture(t *testing.T, workers []state.Worker, logAge map[string]time.Duration) string {
	t.Helper()
	dir := t.TempDir()
	if err := state.Open(dir).UpdateWorkers(func([]state.Worker) ([]state.Worker, error) { return workers, nil }); err != nil {
		t.Fatal(err)
	}
	for slug, age := range logAge {
		writeStartLog(t, dir, slug, now.Add(-age), now.Add(-age), false)
	}
	return dir
}

// writeStartLog는 startedAt에 시작한 worker start 로그(finished면 종료 줄까지)를 쓰고 mtime을 modAt으로 둔다.
func writeStartLog(t *testing.T, dir, slug string, startedAt, modAt time.Time, finished bool) {
	t.Helper()
	p := filepath.Join(dir, "logs", slug+".log")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	body := worker.LogStartLine(startedAt, slug, "claude", "sonnet") + "작업 중\n"
	if finished {
		body += worker.LogExitLine(0)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, modAt, modAt); err != nil {
		t.Fatal(err)
	}
}

func silentSlugs(s Snapshot) string {
	var out []string
	for _, a := range s.Attention {
		if a.Kind == AttentionNoOutput {
			out = append(out, a.Slug)
		}
	}
	return strings.Join(out, ",")
}

// 같은 slug로 worker run·terminal을 다시 띄우면 이전 worker start의 로그가 남아 있어도 이번 실행의 로그가 아니므로 no_output으로 보지 않는다.
func TestSilentIgnoresLogFromPreviousRun(t *testing.T) {
	gitEnv(t)
	h := func(d time.Duration) time.Time { return now.Add(-d) }
	dir := silentFixture(t, []state.Worker{
		// 이전 headless 실행이 끝난(종료 줄 있음) 뒤 같은 기록으로 worker run·terminal을 다시 띄움.
		{Slug: "rerun", CLI: "claude", Status: "running", PID: 1111, CreatedAt: h(6 * time.Hour), UpdatedAt: h(3 * time.Hour)},
		// 기록을 지웠다 다시 만들어 방금 띄움: 로그 시작 줄(5h 전)이 기록 생성보다 먼저다.
		{Slug: "fresh", CLI: "claude", Status: "running", PID: 1111, CreatedAt: h(time.Minute), UpdatedAt: h(time.Minute)},
		// 대조군: 이번 실행의 로그.
		{Slug: "hung", CLI: "claude", Status: "running", PID: 1111, CreatedAt: h(3 * time.Hour), UpdatedAt: h(3 * time.Hour)},
	}, map[string]time.Duration{"fresh": 5 * time.Hour, "hung": 3 * time.Hour})
	writeStartLog(t, dir, "rerun", h(5*time.Hour), h(4*time.Hour), true)

	s := Collect(context.Background(), baseInput(dir, t.TempDir()))
	if got := silentSlugs(s); got != "hung" {
		t.Fatalf("no_output = %q, want hung (attention %+v)", got, s.Attention)
	}
	for _, w := range s.Workers {
		if w.Slug != "hung" && (w.Silent || w.SilentSeconds != 0) {
			t.Fatalf("%s는 이전 실행 로그로 판단하지 않음: %+v", w.Slug, w)
		}
	}
}

// 실행 중 상태 변경·세션 id 기록으로 UpdatedAt이 로그보다 나중에 바뀌어도, 종료 줄이 없으면 이번 실행의 로그로 보고
// 로그가 멈춘 시각부터 무출력을 잰다(UpdatedAt은 마지막 활동이 아니다).
func TestSilentAfterUpdatedAtChangesMidRun(t *testing.T) {
	gitEnv(t)
	h := func(d time.Duration) time.Time { return now.Add(-d) }
	dir := silentFixture(t, []state.Worker{
		{Slug: "hung", CLI: "claude", Status: "reviewing", PID: 1111, CreatedAt: h(4 * time.Hour), UpdatedAt: h(time.Minute)},
		{Slug: "parked", CLI: "claude", Status: "blocked", PID: 1111, CreatedAt: h(4 * time.Hour), UpdatedAt: h(time.Minute)},
	}, nil)
	writeStartLog(t, dir, "hung", h(4*time.Hour), h(3*time.Hour), false)
	writeStartLog(t, dir, "parked", h(4*time.Hour), h(3*time.Hour), false)

	s := Collect(context.Background(), baseInput(dir, t.TempDir()))
	if got := silentSlugs(s); got != "hung,parked" {
		t.Fatalf("no_output = %q, want hung,parked (attention %+v)", got, s.Attention)
	}
	for _, w := range s.Workers {
		if w.SilentSeconds != int64(3*time.Hour/time.Second) {
			t.Fatalf("%s = %+v, want 로그 기준 3h", w.Slug, w)
		}
	}
	for _, a := range s.Attention {
		if a.Kind == AttentionNoOutput && a.Slug == "parked" && strings.Contains(a.Next, "--status blocked") {
			t.Fatalf("이미 blocked인 워커에 blocked로 바꾸라고 안내함: %q", a.Next)
		}
	}
}

func TestReadLogRunLargeLog(t *testing.T) {
	gitEnv(t)
	h := func(d time.Duration) time.Time { return now.Add(-d) }
	dir := silentFixture(t, []state.Worker{
		{Slug: "big", CLI: "claude", Status: "running", PID: 1111, CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
	}, nil)
	// 시작 줄이 끝에서 읽는 범위 밖으로 밀려난 긴 실행도 종료 줄이 없으면 실행 중으로 본다.
	p := filepath.Join(dir, "logs", "big.log")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	body := worker.LogStartLine(h(4*time.Hour), "big", "claude", "sonnet") + strings.Repeat("출력 한 줄입니다\n", 300000)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, h(3*time.Hour), h(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if s := Collect(context.Background(), baseInput(dir, t.TempDir())); silentSlugs(s) != "big" {
		t.Fatalf("no_output = %q, want big", silentSlugs(s))
	}
}

// 로그·UpdatedAt이 유휴 기준을 넘어도 워커 세션 기록이 최근에 바뀌었으면(claude -p는 텍스트를 끝에 몰아 씀) 일하는 중으로 본다.
func TestSilentUsesWorkerSessionActivity(t *testing.T) {
	gitEnv(t)
	h := func(d time.Duration) time.Time { return now.Add(-d) }
	claudeRoot, base := realTemp(t), realTemp(t)
	wt := func(slug string) string { return filepath.Join(base, "repo-wt", slug) }
	busy := writeLog(t, filepath.Join(claudeRoot, session.ProjectDirName(wt("busy")), "w-busy.jsonl"), claudeLine("claude-sonnet-4-5", 1000))
	if err := os.Chtimes(busy, h(time.Minute), h(time.Minute)); err != nil {
		t.Fatal(err)
	}
	quiet := writeLog(t, filepath.Join(claudeRoot, session.ProjectDirName(wt("quiet")), "w-quiet.jsonl"), claudeLine("claude-sonnet-4-5", 1000))
	if err := os.Chtimes(quiet, h(4*time.Hour), h(4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"guess", "noid"} {
		other := writeLog(t, filepath.Join(claudeRoot, session.ProjectDirName(wt(slug)), "other-"+slug+".jsonl"), claudeLine("claude-sonnet-4-5", 1000))
		if err := os.Chtimes(other, h(time.Minute), h(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	dir := silentFixture(t, []state.Worker{
		{Slug: "busy", CLI: "claude", Status: "running", PID: 1111, Worktree: wt("busy"), Session: "w-busy", CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
		{Slug: "quiet", CLI: "claude", Status: "running", PID: 1111, Worktree: wt("quiet"), Session: "w-quiet", CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
		// 기록된 세션 id의 기록이 아직 없어 같은 worktree의 다른 기록(최근 활동)을 추정으로 읽음: 무출력을 가리지 않는다.
		{Slug: "guess", CLI: "claude", Status: "running", PID: 1111, Worktree: wt("guess"), Session: "w-guess", CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
		// 세션 id가 기록되지 않은 워커도 추정한 기록으로 가리지 않는다.
		{Slug: "noid", CLI: "claude", Status: "running", PID: 1111, Worktree: wt("noid"), CreatedAt: h(4 * time.Hour), UpdatedAt: h(4 * time.Hour)},
	}, map[string]time.Duration{"busy": 3 * time.Hour, "quiet": 3 * time.Hour, "guess": 3 * time.Hour, "noid": 3 * time.Hour})

	in := baseInput(dir, t.TempDir())
	in.SessionLogRoots = map[string]string{"claude": claudeRoot}
	s := Collect(context.Background(), in)
	if got := silentSlugs(s); got != "guess,noid,quiet" {
		t.Fatalf("no_output = %q, want guess,noid,quiet (attention %+v)", got, s.Attention)
	}
	for _, w := range s.Workers {
		switch w.Slug {
		case "busy":
			if w.Silent || w.SilentSeconds != int64(time.Minute/time.Second) {
				t.Fatalf("busy = %+v, want 세션 기록 기준 60초", w)
			}
		case "quiet":
			if !w.Silent || w.SilentSeconds != int64(3*time.Hour/time.Second) {
				t.Fatalf("quiet = %+v, want 로그 기준 3h", w)
			}
		}
	}
}
