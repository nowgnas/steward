package transcript

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/retro"
)

var (
	from = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	to   = time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
)

const allowedRepo = "github.com/me/proj"

// 결과 어디에도 나오면 안 되는 값.
const (
	secretToken = "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ012345"
	secretText  = "PRIVATE-CONVERSATION-BODY"
	sessionID   = "sess-0199-private-id"
	secretSlug  = "secret-slug-login"
)

func ts(d time.Duration) string { return from.Add(d).Format(time.RFC3339Nano) }

func jsonLine(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func claudeUser(t *testing.T, cwd, at string, content any) string {
	return jsonLine(t, map[string]any{"type": "user", "sessionId": sessionID, "cwd": cwd, "gitBranch": secretSlug, "timestamp": at,
		"message": map[string]any{"role": "user", "content": content}})
}

func claudeAssistant(t *testing.T, cwd, at, text string) string {
	return jsonLine(t, map[string]any{"type": "assistant", "sessionId": sessionID, "cwd": cwd, "timestamp": at,
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
}

func writeFile(t *testing.T, path, data string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeResolver는 cwd → 저장소 표를 쓰고 호출 수를 센다.
type fakeResolver struct {
	repos map[string]string
	calls map[string]int
}

func (f *fakeResolver) resolve(_ context.Context, cwd string) (string, error) {
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[cwd]++
	if r, ok := f.repos[cwd]; ok {
		return r, nil
	}
	return "", errors.New("not a repo")
}

func scan(t *testing.T, claudeRoot, codexRoot string, allowed []string, r Resolver) retro.TranscriptSummary {
	t.Helper()
	s, err := Scan(context.Background(), Options{
		Roots:        map[string]string{config.CLIClaude: claudeRoot, config.CLICodex: codexRoot},
		AllowedRepos: allowed, From: from, To: to, Resolve: r,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestClassify는 kind·카테고리 패턴과 한 발화 안 같은 kind 1회 규칙을 본다.
func TestClassify(t *testing.T) {
	cases := []struct {
		text, kinds, category string
	}{
		{"다시 해줘. 다시 작성하고 처음부터 재작업해", "redo", "other"},
		{"Please try again and redo it", "redo", "other"},
		{"그게 아니라 요구사항대로 해야지", "reject", "spec"},
		{"No, revert that", "reject", "other"},
		{"테스트가 깨졌어, 잘못 고쳤네", "wrong", "verify"},
		{"This is wrong, the build is broken", "wrong", "verify"},
		{"다른 파일은 건드리지 마. 하지 마", "reject", "scope"},
		{"네이밍이 틀렸어", "wrong", "style"},
		{"틀렸어, 다시 해", "redo,wrong", "other"},
		{"좋아요 감사합니다", "", ""},
		{"no-op 함수 추가", "", ""},
		{"the decision is fine", "", ""},          // ci는 단어 경계
		{"token=wrong-value-xyz 넣어줘", "", ""},     // 비밀값 안의 글자는 분류하지 않음
		{"Bearer redo-wrong-token 로 호출해", "", ""}, // 마스킹 뒤 분류
		{"sk-wrongwrongwrongwrong 키 등록", "", ""},
	}
	for _, c := range cases {
		kinds, cat := classify(c.text)
		got := strings.Join(kinds, ",")
		want := c.kinds
		if got != want || (want != "" && cat != c.category) {
			t.Errorf("classify(%q) = %q/%q, want %q/%q", c.text, got, cat, want, c.category)
		}
	}
}

// TestMask는 민감 패턴이 남지 않는지 본다.
func TestMask(t *testing.T) {
	in := strings.Join([]string{
		secretToken, "gho_abcdefghijklmnop1234", "github_pat_11ABCDEFG_abcdefghijklmnop", "sk-proj-abcdefghijklmnop",
		"xoxb-1234-5678-abcdef", "xoxp-1234-5678-abcdef", "AIzaSyA1234567890abcdefghijklmnop", "Authorization: Bearer eyJhbGciOi.abc.def",
		"https://alice:hunter2@example.com/repo.git", "password=hunter2",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEsecretkeybody\n-----END RSA PRIVATE KEY-----",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nunterminated-secret",
	}, " ")
	out := Mask(in)
	for _, bad := range []string{"ghp_", "gho_", "github_pat_", "sk-proj", "xoxb-", "xoxp-", "AIza", "eyJhbGciOi", "alice", "hunter2", "MIIEsecret", "unterminated-secret"} {
		if strings.Contains(out, bad) {
			t.Errorf("마스킹 뒤 %q가 남음: %s", bad, out)
		}
	}
}

// TestScanClaude는 Claude Code 기록에서 user 발화만 세고(assistant·tool_result·메타·사이드체인 제외), 기간 [from, to)
// 밖과 타임스탬프 없는 줄·깨진 줄·초대형 줄을 건너뛰는지 본다.
func TestScanClaude(t *testing.T) {
	root := realTemp(t)
	cwd := "/work/proj"
	var b strings.Builder
	b.WriteString(`{"type":"summary","summary":"x"}` + "\n")
	b.WriteString(claudeUser(t, cwd, ts(time.Hour), "다시 해줘 "+secretText))                                                             // redo
	b.WriteString(claudeAssistant(t, cwd, ts(time.Hour+time.Second), "틀렸어 다시 해 wrong redo"))                                          // assistant 무시
	b.WriteString(claudeUser(t, cwd, ts(2*time.Hour), []any{map[string]any{"type": "tool_result", "content": "test failed, wrong"}})) // tool_result 무시
	b.WriteString(claudeUser(t, cwd, ts(3*time.Hour), []any{map[string]any{"type": "text", "text": "테스트가 깨졌어"}}))                     // wrong/verify
	b.WriteString(jsonLine(t, map[string]any{"type": "user", "isMeta": true, "cwd": cwd, "timestamp": ts(4 * time.Hour), "message": map[string]any{"role": "user", "content": "wrong"}}))
	b.WriteString(jsonLine(t, map[string]any{"type": "user", "isSidechain": true, "cwd": cwd, "timestamp": ts(4 * time.Hour), "message": map[string]any{"role": "user", "content": "wrong"}}))
	b.WriteString(claudeUser(t, cwd, ts(5*time.Hour), "<command-name>/redo</command-name>"))
	b.WriteString(claudeUser(t, cwd, ts(-time.Second), "wrong 기간 앞"))
	b.WriteString(claudeUser(t, cwd, to.Format(time.RFC3339), "wrong 기간 끝(제외)"))
	b.WriteString(claudeUser(t, cwd, "", "wrong 타임스탬프 없음"))
	b.WriteString(claudeUser(t, cwd, "yesterday", "wrong 타임스탬프 깨짐"))
	b.WriteString(`{"type":"user","message":{"role":"user","content":"wrong` + "\n") // 깨진 JSON
	b.WriteString(`{"type":"user","cwd":"/work/proj","timestamp":"` + ts(6*time.Hour) + `","message":{"role":"user","content":"wrong ` + strings.Repeat("x", MaxLineBytes) + `"}}` + "\n")
	b.WriteString(claudeUser(t, cwd, ts(7*time.Hour), "Please don't do that, revert")) // reject
	b.WriteString(claudeUser(t, cwd, ts(8*time.Hour), "고마워"))                          // 신호 아님(발화 수만)
	writeFile(t, filepath.Join(root, "-work-proj", sessionID+".jsonl"), b.String())
	writeFile(t, filepath.Join(root, "-work-proj", "notes.txt"), claudeUser(t, cwd, ts(time.Hour), "wrong"))

	f := &fakeResolver{repos: map[string]string{cwd: allowedRepo}}
	s := scan(t, root, "", []string{allowedRepo}, f.resolve)
	if s.SessionsScanned != 1 || s.SessionsMatched != 1 || s.SessionsExcluded != 0 || s.Messages != 4 {
		t.Fatalf("세션·발화 = %+v", s)
	}
	if s.Kinds != (retro.KindCounts{Redo: 1, Reject: 1, Wrong: 1}) {
		t.Fatalf("kinds = %+v", s.Kinds)
	}
	if s.ByCategory["verify"] != 1 || s.ByCategory["other"] != 2 || s.Confidence != retro.Transcript {
		t.Fatalf("카테고리 = %+v", s)
	}
	if c := s.ByRepo[allowedRepo]; c.Sessions != 1 || c.Kinds.Total() != 3 {
		t.Fatalf("저장소별 = %+v", s.ByRepo)
	}
	assertNoLeak(t, s, root, cwd)
}

// TestScanCodex는 Codex rollout의 session_meta cwd, user_message·response_item 중복 제거, 예전 형식(response_item만),
// developer·assistant·도구 출력 무시를 본다.
func TestScanCodex(t *testing.T) {
	root := realTemp(t)
	cwd := "/work/proj"
	meta := jsonLine(t, map[string]any{"timestamp": ts(0), "type": "session_meta", "payload": map[string]any{"id": sessionID, "cwd": cwd}})
	item := func(at, role, text string) string {
		return jsonLine(t, map[string]any{"timestamp": at, "type": "response_item", "payload": map[string]any{"type": "message", "role": role,
			"content": []any{map[string]any{"type": "input_text", "text": text}}}})
	}
	event := func(at, text string) string {
		return jsonLine(t, map[string]any{"timestamp": at, "type": "event_msg", "payload": map[string]any{"type": "user_message", "message": text}})
	}
	newer := meta +
		item(ts(time.Hour), "user", "<environment_context>wrong</environment_context>") +
		item(ts(time.Hour), "developer", "wrong redo") +
		item(ts(2*time.Hour), "user", "다시 해줘") + event(ts(2*time.Hour), "다시 해줘") +
		item(ts(3*time.Hour), "assistant", "wrong") +
		jsonLine(t, map[string]any{"timestamp": ts(3 * time.Hour), "type": "response_item", "payload": map[string]any{"type": "function_call_output", "output": "wrong failed"}}) +
		item(ts(4*time.Hour), "user", "this is wrong") + event(ts(4*time.Hour), "this is wrong") +
		"broken {\n"
	older := meta + item(ts(time.Hour), "user", "그게 아니야") + item(ts(2*time.Hour), "user", "범위 밖 파일은 손대지 마, 하지 마")
	writeFile(t, filepath.Join(root, "2026/12/20", "rollout-"+sessionID+".jsonl"), newer)
	writeFile(t, filepath.Join(root, "2026/12/21", "rollout-old.jsonl"), older)

	f := &fakeResolver{repos: map[string]string{cwd: allowedRepo}}
	s := scan(t, "", root, []string{allowedRepo}, f.resolve)
	if s.SessionsMatched != 2 || s.Messages != 4 {
		t.Fatalf("세션·발화 = %+v", s)
	}
	if s.Kinds != (retro.KindCounts{Redo: 1, Reject: 2, Wrong: 1}) || s.ByCategory["scope"] != 1 {
		t.Fatalf("kinds = %+v %+v", s.Kinds, s.ByCategory)
	}
	if f.calls[cwd] != 1 {
		t.Fatalf("같은 cwd의 저장소 확인은 스캔 안에서 1번이어야 함: %v", f.calls)
	}
	assertNoLeak(t, s, root, cwd)
}

// TestScanCodexDedup은 Codex 발화 중복 제거가 발화 단위인지 본다: 형식이 섞인 세션은 response_item만 있는 발화도 세고,
// user_message가 기간 밖·noise뿐이어도 기간 안 response_item을 세며, 같은 발화의 두 줄은 한 번, 사용자가 같은 말을
// 두 번 하면 두 번 센다.
func TestScanCodexDedup(t *testing.T) {
	cwd := "/work/proj"
	meta := jsonLine(t, map[string]any{"timestamp": ts(0), "type": "session_meta", "payload": map[string]any{"id": sessionID, "cwd": cwd}})
	item := func(at, text string) string {
		return jsonLine(t, map[string]any{"timestamp": at, "type": "response_item", "payload": map[string]any{"type": "message", "role": "user",
			"content": []any{map[string]any{"type": "input_text", "text": text}}}})
	}
	event := func(at, text string) string {
		return jsonLine(t, map[string]any{"timestamp": at, "type": "event_msg", "payload": map[string]any{"type": "user_message", "message": text}})
	}
	ms := time.Millisecond
	cases := map[string]struct {
		body     string
		messages int
		kinds    retro.KindCounts
	}{
		"섞인 형식": {
			body: item(ts(time.Hour), "그게 아니야") +
				item(ts(2*time.Hour), "다시 해줘") + event(ts(2*time.Hour+ms), "다시   해줘\n"),
			messages: 2, kinds: retro.KindCounts{Redo: 1, Reject: 1},
		},
		"user_message가 기간 밖·noise뿐": {
			body: event(from.Add(-time.Hour).Format(time.RFC3339Nano), "옛날 발화") +
				event(ts(time.Hour), "<environment_context>x</environment_context>") +
				item(ts(2*time.Hour), "this is wrong"),
			messages: 1, kinds: retro.KindCounts{Wrong: 1},
		},
		"정상 중복(두 줄)": {
			body: item(ts(time.Hour), "다시 해줘") + event(ts(time.Hour+ms), "다시 해줘") +
				event(ts(2*time.Hour), "this is wrong") + item(ts(2*time.Hour+ms), "this is wrong"),
			messages: 2, kinds: retro.KindCounts{Redo: 1, Wrong: 1},
		},
		"같은 말 두 번": {
			body: item(ts(time.Hour), "다시 해줘") + event(ts(time.Hour+ms), "다시 해줘") +
				item(ts(time.Hour+2*time.Second), "다시 해줘") + event(ts(time.Hour+2*time.Second+ms), "다시 해줘") +
				item(ts(3*time.Hour), "다시 해줘"),
			messages: 3, kinds: retro.KindCounts{Redo: 3},
		},
		"반복 발화(순서 보존 1:1)": {
			body: event(ts(time.Hour), "다시 해줘") + item(ts(time.Hour+4*time.Second), "다시 해줘") +
				event(ts(time.Hour+5*time.Second), "다시 해줘") + item(ts(time.Hour+6*time.Second), "다시 해줘"),
			messages: 2, kinds: retro.KindCounts{Redo: 2},
		},
		"기간 경계에 걸친 한 발화": {
			body:     event(from.Add(-ms).Format(time.RFC3339Nano), "다시 해줘") + item(ts(ms), "다시 해줘") + item(ts(time.Hour), "this is wrong"),
			messages: 1, kinds: retro.KindCounts{Wrong: 1},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := realTemp(t)
			writeFile(t, filepath.Join(root, "2026/12/20", "rollout.jsonl"), meta+c.body)
			f := &fakeResolver{repos: map[string]string{cwd: allowedRepo}}
			s := scan(t, "", root, []string{allowedRepo}, f.resolve)
			if s.SessionsMatched != 1 || s.Messages != c.messages || s.Kinds != c.kinds {
				t.Fatalf("집계 = %+v", s)
			}
			assertNoLeak(t, s, root, cwd)
		})
	}
}

// TestCodexDedupLongSession은 같은 문구가 많은 긴 세션에서 짝을 순서대로 1:1로 맞추고, 창 밖 발화는 두지 않으며,
// 끝난 ctx면 부분 집계 없이 오류인지 본다.
func TestCodexDedupLongSession(t *testing.T) {
	const n = 50000
	d := newCodexDedup(from, to)
	at := func(i int, off time.Duration) string { return ts(time.Duration(i)*3*time.Second + off) }
	for i := 0; i < n; i++ { // 3초 간격으로 같은 말: event 다음 1초 뒤 item(2초 뒤 다음 event가 더 가까워도 앞 event와 짝)
		d.add(true, "다시 해줘", at(i, 0))
		d.add(false, "다시 해줘", at(i, time.Second))
	}
	for i := 0; i < 10; i++ { // 짝 없는 item만 반복
		d.add(false, "this is wrong", at(i, 0))
	}
	d.add(true, "기간 훨씬 앞", from.Add(-codexPairWindow-time.Millisecond).Format(time.RFC3339Nano))
	d.add(false, "기간 훨씬 뒤", to.Add(codexPairWindow).Format(time.RFC3339Nano))
	d.add(true, "창 안 기간 앞", from.Add(-codexPairWindow).Format(time.RFC3339Nano))
	if len(d.byKey) != 3 {
		t.Fatalf("창 밖 발화는 두지 않아야 함: 키 %d개", len(d.byKey))
	}
	c, err := d.counts(context.Background())
	if err != nil || c.Messages != n+10 || c.Kinds.Redo != n || c.Kinds.Wrong != 10 {
		t.Fatalf("긴 세션 = %+v, %v", c, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c, err := d.counts(ctx); !errors.Is(err, context.Canceled) || c.Messages != 0 || len(c.ByCategory) != 0 {
		t.Fatalf("끝난 ctx = %+v, %v", c, err)
	}
}

// TestScanClaudeCwdOutsidePeriod는 Claude 세션의 cwd가 기간 밖 발화·메타 레코드에서만 달라도 세션을 빼는지(fail-closed) 본다.
func TestScanClaudeCwdOutsidePeriod(t *testing.T) {
	root := realTemp(t)
	in := claudeUser(t, "/w/allowed", ts(time.Hour), "wrong")
	writeFile(t, filepath.Join(root, "outside", "s.jsonl"), in+claudeUser(t, "/w/company", ts(-time.Hour), "다시 해"))
	writeFile(t, filepath.Join(root, "meta", "s.jsonl"), in+jsonLine(t, map[string]any{"type": "user", "isMeta": true, "cwd": "/w/company",
		"timestamp": ts(2 * time.Hour), "message": map[string]any{"role": "user", "content": "x"}}))
	writeFile(t, filepath.Join(root, "assistant", "s.jsonl"), in+claudeAssistant(t, "/w/none", ts(2*time.Hour), "ok"))
	f := &fakeResolver{repos: map[string]string{"/w/allowed": allowedRepo, "/w/company": "github.com/acme-corp/internal"}}
	s := scan(t, root, "", []string{allowedRepo}, f.resolve)
	if s.SessionsScanned != 3 || s.SessionsMatched != 0 || s.SessionsExcluded != 3 || s.Messages != 0 || len(s.ByRepo) != 0 {
		t.Fatalf("기간 밖·메타 cwd가 다르면 제외 = %+v", s)
	}
}

// TestScanFailClosed는 allowedRepos가 비었거나, cwd가 없거나, 확인하지 못하거나, 허용 목록 밖·github.com 밖이거나,
// 한 세션의 cwd가 서로 다른 저장소면 빼는지 본다.
func TestScanFailClosed(t *testing.T) {
	root := realTemp(t)
	sessions := map[string][]string{
		"allowed":    {"/w/allowed"},
		"company":    {"/w/company"},
		"ghe":        {"/w/ghe"},
		"unresolved": {"/w/none"},
		"relative":   {"w/rel"},
		"nocwd":      {""},
		"mixed":      {"/w/allowed", "/w/company"},
		"subdir":     {"/w/allowed", "/w/allowed/sub"},
	}
	for name, cwds := range sessions {
		var b strings.Builder
		for i, cwd := range cwds {
			b.WriteString(claudeUser(t, cwd, ts(time.Duration(i+1)*time.Hour), "wrong"))
		}
		writeFile(t, filepath.Join(root, name, "s.jsonl"), b.String())
	}
	f := &fakeResolver{repos: map[string]string{
		"/w/allowed": allowedRepo, "/w/allowed/sub": "github.com/ME/Proj",
		"/w/company": "github.com/acme-corp/internal", "/w/ghe": "ghe.acme.com/me/proj",
	}}
	s := scan(t, root, "", []string{allowedRepo}, f.resolve)
	if s.SessionsScanned != 8 || s.SessionsMatched != 2 || s.SessionsExcluded != 6 || s.Kinds.Wrong != 3 {
		t.Fatalf("허용 저장소만 = %+v", s)
	}
	if len(s.ByRepo) != 1 || s.ByRepo[allowedRepo].Sessions != 2 {
		t.Fatalf("저장소별 = %+v", s.ByRepo)
	}
	if f.calls["w/rel"] != 0 || f.calls[""] != 0 {
		t.Fatalf("상대·빈 cwd는 git을 부르지 않아야 함: %v", f.calls)
	}

	f = &fakeResolver{repos: f.repos}
	s = scan(t, root, "", nil, f.resolve)
	if s.SessionsScanned != 0 || s.SessionsMatched != 0 || s.SessionsExcluded != 0 || s.Kinds.Total() != 0 || s.Messages != 0 || len(s.ByRepo) != 0 {
		t.Fatalf("allowedRepos 비면 세션 파일을 열지 않고 빈 집계 = %+v", s)
	}
	if len(f.calls) != 0 {
		t.Fatalf("allowedRepos 비면 git을 부르지 않아야 함: %v", f.calls)
	}
}

// TestScanSymlinks는 루트 밖을 가리키는 심볼릭 링크 파일·폴더와 루트 안을 가리키는 링크 파일을 모두 건너뛰는지 본다.
// 루트 자체가 링크면 실제 경로로 풀어 읽는다.
func TestScanSymlinks(t *testing.T) {
	base := realTemp(t)
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	cwd := "/w/allowed"
	writeFile(t, filepath.Join(outside, "o.jsonl"), claudeUser(t, cwd, ts(time.Hour), "wrong"))
	inside := writeFile(t, filepath.Join(root, "p", "in.jsonl"), claudeUser(t, cwd, ts(time.Hour), "다시 해"))
	for link, target := range map[string]string{
		filepath.Join(root, "p", "escape.jsonl"): filepath.Join(outside, "o.jsonl"),
		filepath.Join(root, "dirlink"):           outside,
		filepath.Join(root, "p", "dup.jsonl"):    inside,
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	rootLink := filepath.Join(base, "rootlink")
	if err := os.Symlink(root, rootLink); err != nil {
		t.Fatal(err)
	}
	f := &fakeResolver{repos: map[string]string{cwd: allowedRepo}}
	s := scan(t, rootLink, "", []string{allowedRepo}, f.resolve)
	if s.SessionsScanned != 1 || s.Kinds != (retro.KindCounts{Redo: 1}) {
		t.Fatalf("링크는 건너뛰고 실제 파일 1개만 = %+v", s)
	}
}

// TestScanMissingRootAndCancel은 없는 루트는 빈 집계, 끝난 ctx는 오류인지 본다.
func TestScanMissingRootAndCancel(t *testing.T) {
	s := scan(t, filepath.Join(realTemp(t), "none"), "relative/root", []string{allowedRepo}, nil)
	if s.SessionsScanned != 0 || s.Confidence != retro.Transcript {
		t.Fatalf("없는 루트 = %+v", s)
	}
	root := realTemp(t)
	writeFile(t, filepath.Join(root, "p", "s.jsonl"), claudeUser(t, "/w", ts(time.Hour), "wrong"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Scan(ctx, Options{Roots: map[string]string{config.CLIClaude: root}, AllowedRepos: []string{allowedRepo}, From: from, To: to}); err == nil {
		t.Fatal("끝난 ctx는 오류여야 함")
	}
}

// TestEachLineLongLine은 초대형 줄을 모으지 않고 건너뛴 뒤 다음 줄을 읽는지 본다(개행 없는 마지막 줄 포함).
func TestEachLineLongLine(t *testing.T) {
	data := "a\n" + strings.Repeat("x", 300<<10) + "\nb\n\nc"
	var got []string
	if err := eachLine(context.Background(), strings.NewReader(data), 100<<10, func(l []byte) { got = append(got, string(l)) }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("줄 = %q", got)
	}
}

// TestDefaultResolverRealGit은 실제 git 저장소에서 safegit으로 origin을 정규화하고(하위 폴더 포함), origin 없음·
// git 저장소 아님·없는 폴더는 오류인지, 저장소의 훅·fsmonitor 설정이 실행되지 않는지 본다.
func TestDefaultResolverRealGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 없음")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	base := realTemp(t)
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	repo := filepath.Join(base, "repo")
	git("init", "-q", repo)
	git("-C", repo, "remote", "add", "origin", "git@github.com:Me/Proj.git")
	marker := filepath.Join(base, "ran")
	git("-C", repo, "config", "core.fsmonitor", "touch "+marker)
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, dir := range []string{repo, filepath.Join(repo, "sub")} {
		if id, err := DefaultResolver(ctx, dir); err != nil || id != allowedRepo {
			t.Fatalf("DefaultResolver(%s) = %q, %v", dir, id, err)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("저장소 설정의 fsmonitor가 실행됨")
	}
	noOrigin := filepath.Join(base, "noorigin")
	git("init", "-q", noOrigin)
	plain := filepath.Join(base, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{noOrigin, plain, filepath.Join(base, "missing")} {
		if id, err := DefaultResolver(ctx, dir); err == nil {
			t.Fatalf("DefaultResolver(%s) = %q, 오류여야 함", dir, id)
		}
	}

	// 기본 확인기로 끝까지: 허용 저장소의 세션만 센다.
	root := filepath.Join(base, "claude")
	writeFile(t, filepath.Join(root, "a", "s.jsonl"), claudeUser(t, filepath.Join(repo, "sub"), ts(time.Hour), "wrong"))
	writeFile(t, filepath.Join(root, "b", "s.jsonl"), claudeUser(t, noOrigin, ts(time.Hour), "wrong"))
	writeFile(t, filepath.Join(root, "c", "s.jsonl"), claudeUser(t, plain, ts(time.Hour), "wrong"))
	s := scan(t, root, "", []string{allowedRepo}, nil)
	if s.SessionsMatched != 1 || s.SessionsExcluded != 2 || s.Kinds.Wrong != 1 {
		t.Fatalf("실제 git 스캔 = %+v", s)
	}
}

// assertNoLeak은 결과 JSON에 원문·경로·세션 ID·slug·비밀값이 없는지 본다.
func assertNoLeak(t *testing.T, s retro.TranscriptSummary, paths ...string) {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, bad := range append([]string{secretText, sessionID, secretSlug, secretToken, "다시 해", "wrong ", "/work", "jsonl"}, paths...) {
		if strings.Contains(out, bad) {
			t.Errorf("결과에 %q: %s", bad, out)
		}
	}
}

// TestEachLineMaxBoundary는 개행을 뺀 길이가 정확히 max인 줄은 읽고 max+1인 줄은 버리는지 본다(마지막 줄·버퍼 경계 포함).
func TestEachLineMaxBoundary(t *testing.T) {
	const max = 100 << 10
	exact, over := strings.Repeat("e", max), strings.Repeat("o", max+1)
	for _, data := range []string{exact + "\n" + over + "\nz", over + "\n" + exact, exact + "\n" + over} {
		var got []string
		if err := eachLine(context.Background(), strings.NewReader(data), max, func(l []byte) { got = append(got, string(l)) }); err != nil {
			t.Fatal(err)
		}
		for _, l := range got {
			if len(l) > max {
				t.Fatalf("max를 넘는 줄(%d바이트)을 넘김", len(l))
			}
		}
		if !slices.Contains(got, exact) {
			t.Fatalf("길이가 정확히 max인 줄을 버림: %d줄", len(got))
		}
	}
}

// TestEachLineCancel은 끝난 ctx면 줄을 넘기지 않고 ctx 오류인지, 읽는 도중 끝나면 멈추는지 본다.
func TestEachLineCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n := 0
	if err := eachLine(ctx, strings.NewReader("a\nb\n"), 100, func([]byte) { n++ }); !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatalf("끝난 ctx = %v, %d줄", err, n)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	n = 0
	err := eachLine(ctx, strings.NewReader(strings.Repeat("line\n", 1000)), 100, func([]byte) {
		if n++; n == 3 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || n != 3 {
		t.Fatalf("도중 취소 = %v, %d줄", err, n)
	}
}

// TestReadSessionCancel은 세션 파일을 읽는 도중 ctx가 끝나면 부분 결과 없이 오류인지 본다.
func TestReadSessionCancel(t *testing.T) {
	root := realTemp(t)
	path := writeFile(t, filepath.Join(root, "s.jsonl"), claudeUser(t, "/w", ts(time.Hour), "wrong"))
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s, err := readSession(ctx, path, info, config.CLIClaude, from, to); !errors.Is(err, context.Canceled) || s.counts.Messages != 0 {
		t.Fatalf("끝난 ctx = %v %+v", err, s)
	}
}

// TestReadSessionSwapped는 walk가 본 파일이 열기 전에 심볼릭 링크·FIFO·다른 파일로 바뀌면 열지 않는지(FIFO에서 멈추지
// 않는지) 본다.
func TestReadSessionSwapped(t *testing.T) {
	base := realTemp(t)
	outside := writeFile(t, filepath.Join(base, "outside", "o.jsonl"), claudeUser(t, "/w", ts(time.Hour), "wrong"))
	path := writeFile(t, filepath.Join(base, "root", "s.jsonl"), claudeUser(t, "/w", ts(time.Hour), "다시 해"))
	walked, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) {
		t.Helper()
		done := make(chan session, 1)
		go func() {
			s, _ := readSession(context.Background(), path, walked, config.CLIClaude, from, to)
			done <- s
		}()
		select {
		case s := <-done:
			if s.counts.Messages != 0 {
				t.Fatalf("%s: 바뀐 파일을 읽음 %+v", name, s.counts)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: 열기에서 멈춤", name)
		}
	}
	if s, err := readSession(context.Background(), path, walked, config.CLIClaude, from, to); err != nil || s.counts.Messages != 1 {
		t.Fatalf("바뀌지 않은 파일 = %v %+v", err, s.counts)
	}

	// 원래 파일은 이름만 바꿔 남긴다(지우면 새 파일이 같은 inode를 받을 수 있음).
	if err := os.Rename(path, path+".orig"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	read("루트 밖 심볼릭 링크")

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, claudeUser(t, "/w", ts(time.Hour), "wrong"))
	read("다른 파일로 교체")

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	read("FIFO")
}

// TestScanHeadless는 비대화형 워커 세션(Codex exec: source exec 또는 originator codex_exec, Claude Code: entrypoint
// sdk-cli)을 스캔·귀속·제외 어디에도 세지 않고, 대화형 세션(Codex cli·Claude Code cli)은 세는지 본다.
func TestScanHeadless(t *testing.T) {
	claudeRoot, codexRoot := realTemp(t), realTemp(t)
	cwd := "/work/proj"
	claude := func(entrypoint string) string {
		return jsonLine(t, map[string]any{"type": "user", "entrypoint": entrypoint, "cwd": cwd, "timestamp": ts(time.Hour),
			"message": map[string]any{"role": "user", "content": "wrong"}})
	}
	writeFile(t, filepath.Join(claudeRoot, "p", "interactive.jsonl"), claude("cli"))
	writeFile(t, filepath.Join(claudeRoot, "p", "sdk.jsonl"), claude("sdk-cli"))
	writeFile(t, filepath.Join(claudeRoot, "p", "mixed.jsonl"), claude("cli")+claude("sdk-cli"))

	codex := func(meta map[string]any) string {
		meta["cwd"] = cwd
		return jsonLine(t, map[string]any{"timestamp": ts(0), "type": "session_meta", "payload": meta}) +
			jsonLine(t, map[string]any{"timestamp": ts(time.Hour), "type": "event_msg", "payload": map[string]any{"type": "user_message", "message": "다시 해"}})
	}
	writeFile(t, filepath.Join(codexRoot, "a", "cli.jsonl"), codex(map[string]any{"source": "cli", "originator": "codex_cli_rs"}))
	writeFile(t, filepath.Join(codexRoot, "a", "exec-source.jsonl"), codex(map[string]any{"source": "exec", "originator": "codex_cli_rs"}))
	writeFile(t, filepath.Join(codexRoot, "a", "exec-originator.jsonl"), codex(map[string]any{"originator": "codex_exec"}))
	writeFile(t, filepath.Join(codexRoot, "a", "object-source.jsonl"), codex(map[string]any{"source": map[string]any{"subagent": "review"}, "originator": "codex_cli_rs"}))

	f := &fakeResolver{repos: map[string]string{cwd: allowedRepo}}
	s := scan(t, claudeRoot, codexRoot, []string{allowedRepo}, f.resolve)
	if s.SessionsScanned != 2 || s.SessionsMatched != 2 || s.SessionsExcluded != 0 || s.Kinds != (retro.KindCounts{Redo: 1, Wrong: 1}) {
		t.Fatalf("대화형 세션만 = %+v", s)
	}
}

// TestIsNoiseBashAndTask는 CLI가 넣은 bash 입출력·작업 알림 메시지를 발화로 세지 않는지 본다.
func TestIsNoiseBashAndTask(t *testing.T) {
	for _, text := range []string{"<bash-input>git revert</bash-input>", "<bash-stdout>test failed</bash-stdout>", "<BASH-STDERR>wrong</BASH-STDERR>",
		"<task-notification>build failed</task-notification>"} {
		if !isNoise(text) {
			t.Errorf("isNoise(%q) = false", text)
		}
	}
	if isNoise("bash-stdout가 틀렸어") {
		t.Error("일반 발화는 잡음이 아님")
	}
}
