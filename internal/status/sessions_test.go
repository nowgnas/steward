package status

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/session"
	"github.com/nowgnas/steward/internal/state"
)

type sessionFixture struct {
	stateDir   string
	claudeRoot string
	codexRoot  string
	manager    string // 관리 세션 transcript
	worker     string // fix-login 워커 transcript
}

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func writeLog(t *testing.T, p, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func claudeLine(model string, tokens int) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"model":%q,"content":[{"type":"text","text":"BODY"}],"usage":{"input_tokens":%d,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`+"\n", model, tokens)
}

// newSessionFixture는 관리 세션 2개(최근·30분 넘음)와 CLI별 워커 기록을 만든다.
func newSessionFixture(t *testing.T, managerTokens int) sessionFixture {
	t.Helper()
	f := sessionFixture{stateDir: t.TempDir(), claudeRoot: realTemp(t), codexRoot: realTemp(t)}
	base := realTemp(t)
	wt := func(slug string) string { return filepath.Join(base, "repo-wt", slug) }

	f.manager = writeLog(t, filepath.Join(f.claudeRoot, "-work-steward", "mgr-1.jsonl"), claudeLine("claude-sonnet-4-5-20250929", managerTokens))
	old := writeLog(t, filepath.Join(f.claudeRoot, "-work-steward", "mgr-old.jsonl"), claudeLine("claude-sonnet-4-5", 190000))
	mtime := now.Add(-2 * time.Minute)
	for _, p := range []string{f.manager, old} {
		os.Chtimes(p, mtime, mtime)
	}
	store := state.Open(f.stateDir)
	if _, err := store.TouchSession(state.Session{ID: "mgr-old", Role: "manager", CLI: "claude", TranscriptPath: old, Cwd: "/work/steward", Enforced: true}, now.Add(-31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.TouchSession(state.Session{ID: "mgr-1", Role: "manager", CLI: "claude", TranscriptPath: f.manager, Cwd: "/work/steward", Enforced: true}, now.Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	f.worker = writeLog(t, filepath.Join(f.claudeRoot, session.ProjectDirName(wt("fix-login")), "w-1.jsonl"), claudeLine("claude-sonnet-4-5", 124000))
	writeLog(t, filepath.Join(f.claudeRoot, session.ProjectDirName(wt("new-model")), "w-2.jsonl"), claudeLine("claude-opus-9-9", 124000))
	day := now.Format("2006/01/02")
	writeLog(t, filepath.Join(f.codexRoot, day, "rollout-2026-12-21T13-00-00-cdx-1.jsonl"),
		`{"type":"session_meta","payload":{"id":"cdx-1","cwd":"`+wt("add-api")+`"}}`+"\n"+
			`{"type":"turn_context","payload":{"model":"gpt-6.1-sol"}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":136000},"model_context_window":272000}}}`+"\n")
	writeLog(t, filepath.Join(f.claudeRoot, session.ProjectDirName(wt("shipped")), "w-3.jsonl"), claudeLine("claude-sonnet-4-5", 199000))

	err := store.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{
			{Slug: "fix-login", CLI: "claude", Status: "running", Worktree: wt("fix-login"), CreatedAt: now, UpdatedAt: now},
			{Slug: "new-model", CLI: "claude", Status: "running", Worktree: wt("new-model"), CreatedAt: now, UpdatedAt: now},
			{Slug: "add-api", CLI: "codex", Status: "reviewing", Worktree: wt("add-api"), CreatedAt: now, UpdatedAt: now},
			{Slug: "ui", CLI: "cursor", Status: "running", Worktree: wt("ui"), CreatedAt: now, UpdatedAt: now},
			{Slug: "shipped", CLI: "claude", Status: "done", Worktree: wt("shipped"), CreatedAt: now, UpdatedAt: now},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f sessionFixture) input() Input {
	in := baseInput(f.stateDir, filepath.Dir(f.stateDir))
	in.Events = 0
	in.SessionLogRoots = map[string]string{"claude": f.claudeRoot, "codex": f.codexRoot}
	return in
}

func sessionBySlug(t *testing.T, list []Session, role, slug string) Session {
	t.Helper()
	for _, v := range list {
		if v.Role == role && v.Slug == slug {
			return v
		}
	}
	t.Fatalf("%s %s 세션이 없음: %+v", role, slug, list)
	return Session{}
}

func TestSessionsCollectAndRender(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 170000)
	s := Collect(context.Background(), f.input())

	// 30분 지난 관리 세션은 숨기고, 완료된 워커는 빼고, 관리 세션이 먼저 온다.
	var order []string
	for _, v := range s.Sessions {
		order = append(order, v.Role+":"+v.Slug)
	}
	if got := strings.Join(order, " "); got != "manager:steward worker:add-api worker:fix-login worker:new-model worker:ui" {
		t.Fatalf("세션 순서 = %s", got)
	}
	m := sessionBySlug(t, s.Sessions, "manager", "steward")
	if m.SessionID != "mgr-1" || *m.ContextTokens != 170000 || *m.ContextWindow != 200000 || *m.Percent != 85 || m.Model != "claude-sonnet-4-5-20250929" {
		t.Fatalf("관리 세션 = %+v", m)
	}
	if !m.LastActive.Equal(now.Add(-2 * time.Minute)) {
		t.Fatalf("last active는 lastSeen과 기록 수정 시각 중 늦은 값: %v", m.LastActive)
	}
	w := sessionBySlug(t, s.Sessions, "worker", "fix-login")
	if w.SessionID != "w-1" || *w.Percent != 62 {
		t.Fatalf("워커 = %+v", w)
	}
	cdx := sessionBySlug(t, s.Sessions, "worker", "add-api")
	if cdx.SessionID != "cdx-1" || cdx.Model != "gpt-6.1-sol" || *cdx.Percent != 50 || *cdx.ContextWindow != 272000 {
		t.Fatalf("codex 워커 = %+v", cdx)
	}
	if nm := sessionBySlug(t, s.Sessions, "worker", "new-model"); nm.Percent != nil || nm.ContextWindow != nil || *nm.ContextTokens != 124000 {
		t.Fatalf("창을 모르면 토큰만: %+v", nm)
	}
	if ui := sessionBySlug(t, s.Sessions, "worker", "ui"); ui.ContextTokens != nil || ui.TranscriptPath != "" || ui.LastActive != nil {
		t.Fatalf("미지원 CLI는 unknown: %+v", ui)
	}

	// 관리 세션만 Attention에 올린다(워커 62%는 올리지 않음).
	var high []Attention
	for _, a := range s.Attention {
		if a.Kind == AttentionContextHigh {
			high = append(high, a)
		}
	}
	if len(high) != 1 || high[0].Next != "인계 메모를 갱신하고 새 관리 세션을 여세요" || !strings.Contains(high[0].Message, "85% (170k/200k)") {
		t.Fatalf("context_high = %+v", high)
	}

	var b bytes.Buffer
	if err := Render(&b, s, RenderOptions{Width: 120}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"Sessions (5)", "role", "last active",
		"[████████░░] 85% (170k/200k)", "[██████░░░░] 62% (124k/200k)", "[█████░░░░░] 50% (136k/272k)",
		"124k", "unknown", "2m ago", "▲ context high", "→ 인계 메모를 갱신하고 새 관리 세션을 여세요",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("출력에 %q가 없음:\n%s", want, out)
		}
	}
	if strings.Contains(out, "BODY") || strings.Contains(out, "mgr-old") {
		t.Fatalf("본문·숨긴 세션이 나오면 안 됨:\n%s", out)
	}
	if strings.Index(out, "Workers") > strings.Index(out, "Sessions") || strings.Index(out, "Sessions") > strings.Index(out, "CLI usage") {
		t.Fatal("Sessions는 Workers 다음, CLI usage 앞에 와야 함")
	}

	if got := Compact(s, false); !strings.HasSuffix(got, " | ctx 85%") {
		t.Fatalf("compact = %q", got)
	}
}

func TestSessionsColors(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 130000) // 65%: 노랑, Attention 없음
	in := f.input()
	s := Collect(context.Background(), in)
	for _, a := range s.Attention {
		if a.Kind == AttentionContextHigh {
			t.Fatalf("80%% 미만은 Attention에 올리지 않음: %+v", a)
		}
	}
	var b bytes.Buffer
	Render(&b, s, RenderOptions{Color: true, Width: 120})
	if !strings.Contains(b.String(), colorYellow+"[██████░░░░] 65% (130k/200k)") {
		t.Fatalf("60%% 이상은 노랑:\n%s", b.String())
	}
	if got := Compact(s, true); !strings.Contains(got, colorYellow+"ctx 65%") {
		t.Fatalf("compact 색 = %q", got)
	}

	// 설정 기준을 바꾸면 색과 Attention 기준도 바뀐다.
	in.ContextWarnPercent, in.ContextAttentionPercent = 50, 60
	s = Collect(context.Background(), in)
	b.Reset()
	Render(&b, s, RenderOptions{Color: true, Width: 120})
	if !strings.Contains(b.String(), colorRed+"[██████░░░░] 65%") || !strings.Contains(b.String(), colorRed+"[██████░░░░] 62%") {
		t.Fatalf("attention 이상은 빨강:\n%s", b.String())
	}
	if len(s.Attention) != 1 || s.Attention[0].Kind != AttentionContextHigh {
		t.Fatalf("관리 세션만 context_high: %+v", s.Attention)
	}
}

func TestSessionsJSON(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 170000)
	s := Collect(context.Background(), f.input())
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Sessions) != 5 {
		t.Fatalf("sessions = %d", len(doc.Sessions))
	}
	keys := []string{"role", "slug", "cli", "model", "sessionId", "contextTokens", "contextWindow", "percent", "lastActive", "transcriptPath", "enforced"}
	for _, item := range doc.Sessions {
		if len(item) != len(keys) {
			t.Errorf("필드 수 = %d: %v", len(item), item)
		}
		for _, k := range keys {
			if _, ok := item[k]; !ok {
				t.Errorf("%s가 없음: %v", k, item)
			}
		}
	}
	m := doc.Sessions[0]
	if string(m["percent"]) != "85" || string(m["contextTokens"]) != "170000" || string(m["sessionId"]) != `"mgr-1"` {
		t.Fatalf("관리 세션 JSON = %v", m)
	}
	if string(m["enforced"]) != "true" || string(doc.Sessions[1]["enforced"]) != "null" {
		t.Fatalf("enforced는 관리 세션만 true/false, 워커는 null: %v / %v", m, doc.Sessions[1])
	}
	if ui := doc.Sessions[4]; string(ui["percent"]) != "null" || string(ui["contextTokens"]) != "null" || string(ui["transcriptPath"]) != `""` {
		t.Fatalf("unknown JSON = %v", ui)
	}
	if bytes.Contains(data, []byte("BODY")) {
		t.Fatal("본문이 JSON에 들어가면 안 됨")
	}

	// 기록 경로가 홈 아래면 ~로 줄인다.
	t.Setenv("HOME", f.claudeRoot)
	s = Collect(context.Background(), f.input())
	if got := s.Sessions[0].TranscriptPath; got != "~/-work-steward/mgr-1.jsonl" {
		t.Fatalf("transcriptPath = %q", got)
	}

	empty := Collect(context.Background(), baseInput(t.TempDir(), t.TempDir()))
	data, _ = json.Marshal(empty)
	if !bytes.Contains(data, []byte(`"sessions":[]`)) {
		t.Fatalf("빈 상태 JSON에 sessions가 없음: %s", data)
	}
}

func TestSessionsRejectOutsideRoot(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 170000)
	// 상태 파일의 경로가 루트 밖을 가리키면 읽지 않는다.
	outside := writeLog(t, filepath.Join(realTemp(t), "evil.jsonl"), claudeLine("claude-sonnet-4-5", 10))
	if _, err := state.Open(f.stateDir).TouchSession(state.Session{ID: "mgr-1", Role: "manager", CLI: "claude", TranscriptPath: outside, Cwd: "/work/steward", Enforced: true}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	s := Collect(context.Background(), f.input())
	m := sessionBySlug(t, s.Sessions, "manager", "steward")
	if m.ContextTokens != nil || m.TranscriptPath != "" {
		t.Fatalf("루트 밖 기록은 unknown이어야 함: %+v", m)
	}
	if got := Compact(s, false); strings.Contains(got, "ctx") {
		t.Fatalf("비율이 없으면 ctx를 붙이지 않음: %q", got)
	}
}

func TestSessionsWatchCache(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 170000)
	in := f.input()
	in.SessionCache = session.NewCache()
	if s := Collect(context.Background(), in); *sessionBySlug(t, s.Sessions, "manager", "steward").ContextTokens != 170000 {
		t.Fatal("첫 읽기")
	}
	// 크기·수정 시각이 같으면 다시 읽지 않는다(내용만 바꿔도 이전 값).
	info, _ := os.Stat(f.manager)
	writeLog(t, f.manager, claudeLine("claude-sonnet-4-5-20250929", 180000))
	os.Chtimes(f.manager, info.ModTime(), info.ModTime())
	if s := Collect(context.Background(), in); *sessionBySlug(t, s.Sessions, "manager", "steward").ContextTokens != 170000 {
		t.Fatal("크기·수정 시각이 같으면 캐시를 써야 함")
	}
	later := info.ModTime().Add(time.Second)
	os.Chtimes(f.manager, later, later)
	if s := Collect(context.Background(), in); *sessionBySlug(t, s.Sessions, "manager", "steward").ContextTokens != 180000 {
		t.Fatal("수정 시각이 바뀌면 다시 읽어야 함")
	}
}

func contextHigh(list []Attention) []Attention {
	var out []Attention
	for _, a := range list {
		if a.Kind == AttentionContextHigh {
			out = append(out, a)
		}
	}
	return out
}

func TestSessionsSameCwdOnlyLatestCounts(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 20000) // 새 관리 세션 mgr-1: 10%
	store := state.Open(f.stateDir)
	// 같은 cwd의 이전 관리 세션(95%)이 아직 30분 안에 있다. lastSeen은 mgr-1(5분 전)보다 이르다.
	prev := writeLog(t, filepath.Join(f.claudeRoot, "-work-steward", "mgr-prev.jsonl"), claudeLine("claude-sonnet-4-5", 190000))
	if _, err := store.TouchSession(state.Session{ID: "mgr-prev", Role: "manager", CLI: "claude", TranscriptPath: prev, Cwd: "/work/steward", Enforced: true}, now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s := Collect(context.Background(), f.input())
	var ids []string
	for _, v := range s.Sessions {
		if v.Role == RoleManager {
			ids = append(ids, v.SessionID)
		}
	}
	if got := strings.Join(ids, " "); got != "mgr-1 mgr-prev" {
		t.Fatalf("관리 세션은 둘 다 보여야 함: %s", got)
	}
	if high := contextHigh(s.Attention); len(high) != 0 {
		t.Fatalf("이전 세션 때문에 context_high를 올리면 안 됨: %+v", high)
	}
	if got := Compact(s, false); !strings.HasSuffix(got, " | ctx 10%") {
		t.Fatalf("compact는 최근 세션 사용률이어야 함: %q", got)
	}

	// 다른 cwd의 관리 세션은 따로 본다.
	other := writeLog(t, filepath.Join(f.claudeRoot, "-work-other", "mgr-o.jsonl"), claudeLine("claude-sonnet-4-5", 170000))
	if _, err := store.TouchSession(state.Session{ID: "mgr-o", Role: "manager", CLI: "claude", TranscriptPath: other, Cwd: "/work/other", Enforced: true}, now.Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s = Collect(context.Background(), f.input())
	if high := contextHigh(s.Attention); len(high) != 1 || high[0].Slug != "other" {
		t.Fatalf("다른 cwd의 세션은 올려야 함: %+v", high)
	}
	if got := Compact(s, false); !strings.HasSuffix(got, " | ctx 85%") {
		t.Fatalf("compact = %q", got)
	}

	// 이전 세션을 다시 쓰기 시작하면(lastSeen이 더 최근) 그 세션이 기준이 된다.
	if _, err := store.TouchSession(state.Session{ID: "mgr-prev", Role: "manager", CLI: "claude", TranscriptPath: prev, Cwd: "/work/steward", Enforced: true}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	s = Collect(context.Background(), f.input())
	if high := contextHigh(s.Attention); len(high) != 2 {
		t.Fatalf("다시 쓰는 세션은 올려야 함: %+v", high)
	}
}

func TestSessionsWorkerIDFollowsReadRecord(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 170000)
	store := state.Open(f.stateDir)
	// 워커에 기록된 id(w-gone)의 기록이 없어 worktree의 다른 기록(w-1)을 읽으면 id도 w-1이어야 한다.
	err := store.UpdateWorkers(func(list []state.Worker) ([]state.Worker, error) {
		for i := range list {
			if list[i].Slug == "fix-login" {
				list[i].Session = "w-gone"
			}
		}
		return list, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := Collect(context.Background(), f.input())
	if w := sessionBySlug(t, s.Sessions, "worker", "fix-login"); w.SessionID != "w-1" || !strings.HasSuffix(w.TranscriptPath, "w-1.jsonl") {
		t.Fatalf("읽은 기록의 id여야 함: %+v", w)
	}
}

// TestSessionsCodexWorkerIDFromMeta는 파일 이름에 id가 없는 rollout을 session_meta.id로 찾았을 때
// 파일 이름 접미사가 아니라 기록된 세션 id를 보여 주는지 확인한다.
func TestSessionsCodexWorkerIDFromMeta(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 170000)
	store := state.Open(f.stateDir)
	var wt string
	err := store.UpdateWorkers(func(list []state.Worker) ([]state.Worker, error) {
		for i := range list {
			if list[i].Slug == "add-api" {
				list[i].Session = "0199-renamed-id"
				wt = list[i].Worktree
			}
		}
		return list, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	renamed := writeLog(t, filepath.Join(f.codexRoot, now.Format("2006/01/02"), "rollout-2026-12-21T09-00-00-copy.jsonl"),
		`{"type":"session_meta","payload":{"id":"0199-renamed-id","cwd":"`+wt+`"}}`+"\n"+
			`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000},"model_context_window":272000}}}`+"\n")
	old := now.Add(-time.Hour)
	os.Chtimes(renamed, old, old)

	s := Collect(context.Background(), f.input())
	w := sessionBySlug(t, s.Sessions, "worker", "add-api")
	if w.SessionID != "0199-renamed-id" || !strings.HasSuffix(w.TranscriptPath, "-copy.jsonl") {
		t.Fatalf("session_meta.id여야 함: %+v", w)
	}
}

func TestSessionsNoWindowGuessFromTokens(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 250000) // 200k 표 모델인데 200k를 넘음: 1M으로 추정하지 않는다
	s := Collect(context.Background(), f.input())
	m := sessionBySlug(t, s.Sessions, "manager", "steward")
	if *m.ContextWindow != 200000 || *m.Percent != 125 {
		t.Fatalf("관리 세션 = window %d, percent %d", *m.ContextWindow, *m.Percent)
	}
}

func TestContextColorDefaultsLimits(t *testing.T) {
	pct := func(n int) Session { return Session{Percent: &n} }
	for n, want := range map[int]string{59: colorGreen, 60: colorYellow, 79: colorYellow, 80: colorRed} {
		for _, l := range []contextLimits{{}, {warn: -1, attention: 0}} {
			if got := contextColor(pct(n), l); got != want {
				t.Errorf("%d%% %+v: got %q, want %q", n, l, got, want)
			}
		}
	}
}

func TestFormatTokens(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1k", 124400: "124k", 124500: "125k", 999_499: "999k", 999_500: "1M", 1_000_000: "1M", 1_500_000: "1.5M"} {
		if got := FormatTokens(n); got != want {
			t.Errorf("FormatTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

// TestSessionsNoHookManager는 hook 없이 등록만 된 관리 세션(enforced=false)도 사용률·context_high를 같게 받고,
// 표·compact·JSON에서 구분되어 보이는지 본다.
func TestSessionsNoHookManager(t *testing.T) {
	gitEnv(t)
	f := newSessionFixture(t, 20000)
	store := state.Open(f.stateDir)
	other := writeLog(t, filepath.Join(f.claudeRoot, "-work-other", "mgr-o.jsonl"), claudeLine("claude-sonnet-4-5", 170000))
	if _, err := store.TouchSession(state.Session{ID: "mgr-o", Role: "manager", CLI: "claude", TranscriptPath: other, Cwd: "/work/other"}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	s := Collect(context.Background(), f.input())
	o := sessionBySlug(t, s.Sessions, RoleManager, "other")
	if o.Enforced == nil || *o.Enforced || o.Percent == nil || *o.Percent != 85 {
		t.Fatalf("hook 없는 관리 세션 = %+v", o)
	}
	if m := sessionBySlug(t, s.Sessions, RoleManager, "steward"); m.Enforced == nil || !*m.Enforced {
		t.Fatalf("hook 관리 세션 = %+v", m)
	}
	if high := contextHigh(s.Attention); len(high) != 1 || high[0].Slug != "other" || !strings.Contains(high[0].Message, "85% (170k/200k)") {
		t.Fatalf("hook 없는 세션도 context_high를 올려야 함: %+v", high)
	}

	var b bytes.Buffer
	if err := Render(&b, s, RenderOptions{Width: 120}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.Count(out, "manager (no hook)") != 1 || !strings.Contains(out, "[████████░░] 85% (170k/200k)") {
		t.Fatalf("Sessions 칸에 hook 없는 세션 구분이 없음:\n%s", out)
	}
	if got := Compact(s, false); !strings.HasSuffix(got, " | ctx 85% no-hook") {
		t.Fatalf("compact = %q", got)
	}

	// 사용률이 가장 높은 세션이 hook 세션이면 표시하지 않는다.
	if _, err := store.TouchSession(state.Session{ID: "mgr-o", Role: "manager", CLI: "claude", TranscriptPath: other, Cwd: "/work/other", Enforced: true}, now); err != nil {
		t.Fatal(err)
	}
	s = Collect(context.Background(), f.input())
	if got := Compact(s, false); !strings.HasSuffix(got, " | ctx 85%") {
		t.Fatalf("compact = %q", got)
	}
	b.Reset()
	Render(&b, s, RenderOptions{Width: 120})
	if strings.Contains(b.String(), "no hook") {
		t.Fatalf("enforced로 올라간 세션은 구분 표시가 없어야 함:\n%s", b.String())
	}
}
