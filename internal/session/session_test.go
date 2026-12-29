package session

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)

// newRoot는 심볼릭 링크를 푼 임시 로그 루트를 만든다(macOS /var → /private/var).
func newRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// install은 testdata fixture를 root 아래 rel에 복사한다. {{CWD}}는 cwd로 바꾼다.
func install(t *testing.T, root, rel, fixture, cwd string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.ReplaceAll(data, []byte("{{CWD}}"), []byte(cwd))
	return writeFile(t, filepath.Join(root, rel), data)
}

func writeFile(t *testing.T, p string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeUsage(t *testing.T) {
	root := newRoot(t)
	cases := []struct {
		fixture string
		want    Usage
	}{
		// 마지막 실제 assistant 줄: 4000 + 100000 + 20000. 서브에이전트·<synthetic> 줄은 건너뜀.
		{"claude_normal.jsonl", Usage{Known: true, Tokens: 124000, Model: "claude-sonnet-4-5-20250929"}},
		// 깨진 줄·형식이 다른 줄을 건너뛰고 그 앞의 정상 줄을 씀.
		{"claude_broken.jsonl", Usage{Known: true, Tokens: 151000, Model: "claude-opus-4-6"}},
		{"claude_no_usage.jsonl", Usage{}},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			p := install(t, root, filepath.Join("proj", tc.fixture), tc.fixture, "")
			got, err := ClaudeUsage(root, p)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCodexUsage(t *testing.T) {
	root := newRoot(t)
	p := install(t, root, "2026/12/21/rollout-a.jsonl", "codex_normal.jsonl", "/work/app")
	got, err := CodexUsage(root, p)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Usage{Known: true, Tokens: 136000, Model: "gpt-6.1-sol", Window: 272000}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// 최상위 token_count(예전 형식), 모델은 첫 줄 session_meta에서.
	p = install(t, root, "2026/12/21/rollout-b.jsonl", "codex_toplevel.jsonl", "")
	got, err = CodexUsage(root, p)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Usage{Known: true, Tokens: 5000, Model: "gpt-legacy", Window: 128000}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// token_count가 없으면 미확인.
	p = writeFile(t, filepath.Join(root, "2026/12/21/rollout-c.jsonl"), []byte(`{"type":"session_meta","payload":{"cwd":"/x"}}`+"\n"))
	if got, err := CodexUsage(root, p); err != nil || got.Known {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestLargeFileReadsTailOnly(t *testing.T) {
	root := newRoot(t)
	var b bytes.Buffer
	// 앞부분의 사용량 줄은 끝 256KB 밖에 있어 읽히지 않아야 한다.
	b.WriteString(`{"type":"assistant","message":{"model":"claude-opus-4-6","usage":{"input_tokens":999999}}}` + "\n")
	filler := `{"type":"user","message":{"role":"user","content":"` + strings.Repeat("x", 1000) + `"}}` + "\n"
	for b.Len() < TailBytes+64<<10 {
		b.WriteString(filler)
	}
	big := writeFile(t, filepath.Join(root, "proj", "big.jsonl"), b.Bytes())
	got, err := ClaudeUsage(root, big)
	if err != nil {
		t.Fatal(err)
	}
	if got.Known {
		t.Fatalf("끝 256KB 밖의 줄을 읽음: %+v", got)
	}

	b.WriteString(`{"type":"assistant","message":{"model":"claude-opus-4-6","usage":{"input_tokens":7,"cache_read_input_tokens":3}}}` + "\n")
	writeFile(t, big, b.Bytes())
	if got, _ := ClaudeUsage(root, big); !got.Known || got.Tokens != 10 {
		t.Fatalf("끝부분 줄을 읽어야 함: %+v", got)
	}

	// 줄 하나가 256KB보다 길어 잘리면 그 줄은 건너뛴다.
	var c bytes.Buffer
	c.WriteString(`{"type":"assistant","message":{"model":"m","usage":{"input_tokens":1}},"pad":"` + strings.Repeat("y", TailBytes) + `"}` + "\n")
	long := writeFile(t, filepath.Join(root, "proj", "long.jsonl"), c.Bytes())
	if got, err := ClaudeUsage(root, long); err != nil || got.Known {
		t.Fatalf("잘린 줄은 건너뛰어야 함: %+v, %v", got, err)
	}
}

func TestReadTailKeepsLineStartingAtBoundary(t *testing.T) {
	root := newRoot(t)
	head := `{"type":"assistant","message":{"model":"claude-opus-4-6","usage":{"input_tokens":999999}}}` + "\n"
	line := `{"type":"assistant","message":{"model":"claude-opus-4-6","usage":{"input_tokens":42}}}` + "\n"
	// 끝 TailBytes가 정확히 line의 첫 바이트에서 시작하도록 뒤를 user 줄로 채운다.
	prefix := `{"type":"user","message":{"content":"`
	suffix := `"}}` + "\n"
	pad := TailBytes - len(line) - len(prefix) - len(suffix)
	data := head + line + prefix + strings.Repeat("z", pad) + suffix
	if got := len(data) - len(head); got != TailBytes {
		t.Fatalf("fixture 크기 = %d", got)
	}
	p := writeFile(t, filepath.Join(root, "proj", "edge.jsonl"), []byte(data))
	if got, err := ClaudeUsage(root, p); err != nil || !got.Known || got.Tokens != 42 {
		t.Fatalf("경계에서 시작하는 완전한 줄을 읽어야 함: %+v, %v", got, err)
	}

	// 한 바이트 앞에서 잘리면(경계가 줄 중간) 그 줄은 버린다.
	data = head + "x" + line + prefix + strings.Repeat("z", pad-1) + suffix
	p = writeFile(t, filepath.Join(root, "proj", "edge2.jsonl"), []byte(data))
	if got, err := ClaudeUsage(root, p); err != nil || got.Known {
		t.Fatalf("잘린 줄은 버려야 함: %+v, %v", got, err)
	}
}

func TestCodexUsageIgnoresModelAfterTokenCount(t *testing.T) {
	root := newRoot(t)
	meta := `{"type":"session_meta","payload":{"id":"s","cwd":"/w","model":"gpt-meta"}}` + "\n"
	tc := func(m string) string { return `{"type":"turn_context","payload":{"model":"` + m + `"}}` + "\n" }
	count := `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000},"model_context_window":272000}}}` + "\n"

	// token_count 뒤에 새 턴(gpt-new)이 시작됐어도 사용량의 모델은 그 앞 턴(gpt-old)이다.
	p := writeFile(t, filepath.Join(root, "2026/12/21/rollout-a.jsonl"), []byte(meta+tc("gpt-old")+count+tc("gpt-new")))
	if got, err := CodexUsage(root, p); err != nil || got.Model != "gpt-old" || got.Tokens != 1000 {
		t.Fatalf("got %+v, %v", got, err)
	}
	// token_count 앞에 turn_context가 없으면 뒤의 턴 모델이 아니라 session_meta 모델을 쓴다.
	p = writeFile(t, filepath.Join(root, "2026/12/21/rollout-b.jsonl"), []byte(meta+count+tc("gpt-new")))
	if got, err := CodexUsage(root, p); err != nil || got.Model != "gpt-meta" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestResolveRejectsOutsideRoot(t *testing.T) {
	root := newRoot(t)
	outside := newRoot(t)
	secret := writeFile(t, filepath.Join(outside, "secret.jsonl"), []byte(`{"type":"assistant","message":{"model":"m","usage":{"input_tokens":1}}}`+"\n"))
	inside := writeFile(t, filepath.Join(root, "proj", "ok.jsonl"), []byte("{}\n"))

	if _, err := Resolve(root, inside); err != nil {
		t.Fatalf("루트 아래 파일은 허용: %v", err)
	}
	link := filepath.Join(root, "proj", "link.jsonl")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(root, "escape")
	if err := os.Symlink(outside, dirLink); err != nil {
		t.Fatal(err)
	}
	// 루트와 이름 앞부분이 같은 인접 폴더(root-evil)에 실제 파일을 두어, 문자열 접두사 비교로는 통과하는 경로를 거부하는지 본다.
	t.Cleanup(func() { os.RemoveAll(root + "-evil") })
	evil := writeFile(t, root+"-evil/x.jsonl", []byte(`{"type":"assistant","message":{"model":"m","usage":{"input_tokens":1}}}`+"\n"))
	for name, p := range map[string]string{
		"루트 밖":     secret,
		"파일 링크 탈출": link,
		"폴더 링크 탈출": filepath.Join(dirLink, "secret.jsonl"),
		".. 탈출":    filepath.Join(root, "proj", "..", "..", filepath.Base(outside), "secret.jsonl"),
		"루트 자체":    root,
		"상대 경로":    "proj/ok.jsonl",
		"없는 파일":    filepath.Join(root, "proj", "missing.jsonl"),
		"접두사 함정":   evil,
	} {
		if _, err := Resolve(root, p); !errors.Is(err, ErrOutsideRoot) {
			t.Errorf("%s: 거부해야 함, err=%v", name, err)
		}
		if u, err := ClaudeUsage(root, p); err == nil || u.Known {
			t.Errorf("%s: 읽으면 안 됨 %+v", name, u)
		}
	}
	if _, err := Resolve("", inside); !errors.Is(err, ErrOutsideRoot) {
		t.Error("루트가 비면 거부해야 함")
	}

	// 루트 자체가 링크면 실제 경로 기준으로 비교한다.
	rootLink := filepath.Join(newRoot(t), "root-link")
	if err := os.Symlink(root, rootLink); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(rootLink, inside); err != nil {
		t.Fatalf("링크 루트 아래 실제 파일은 허용: %v", err)
	}
}

func TestWindow(t *testing.T) {
	over := map[string]int{"claude-opus-5-5": 500000, "gpt-6.1-sol": 400000}
	cases := []struct {
		name string
		in   WindowInput
		want int
	}{
		{"claude 기본 표", WindowInput{CLI: "claude", Model: "claude-sonnet-4-5"}, 200000},
		{"claude 날짜 접미사", WindowInput{CLI: "claude", Model: "claude-sonnet-4-5-20250929"}, 200000},
		{"claude 3.5", WindowInput{CLI: "claude", Model: "claude-3-5-sonnet-20241022"}, 200000},
		{"claude 5 기본 표", WindowInput{CLI: "claude", Model: "claude-opus-5-5"}, 1000000},
		{"claude 5 sonnet", WindowInput{CLI: "claude", Model: "claude-sonnet-5-5"}, 1000000},
		{"claude 5 haiku", WindowInput{CLI: "claude", Model: "claude-haiku-5-5"}, 1000000},
		{"claude 5 fable", WindowInput{CLI: "claude", Model: "claude-fable-5-2"}, 1000000},
		{"claude 5 opus(소수점 없음)", WindowInput{CLI: "claude", Model: "claude-opus-5"}, 1000000},
		{"claude 5 sonnet(소수점 없음)", WindowInput{CLI: "claude", Model: "claude-sonnet-5"}, 1000000},
		{"모르는 claude 모델", WindowInput{CLI: "claude", Model: "claude-opus-9-9"}, 0},
		{"비슷한 이름은 추정하지 않음", WindowInput{CLI: "claude", Model: "claude-sonnet-4-5-preview"}, 0},
		{"설정 우선", WindowInput{CLI: "claude", Model: "claude-opus-5-5", Overrides: over}, 500000},
		{"[1m] 힌트", WindowInput{CLI: "claude", Model: "claude-opus-4-6", Hint: "claude-opus-4-6[1m]"}, 1000000},
		{"[1M] 대문자", WindowInput{CLI: "claude", Hint: "opus[1M]"}, 1000000},
		{"[1m]이 설정보다 우선", WindowInput{CLI: "claude", Model: "claude-opus-5-5[1m]", Overrides: map[string]int{"claude-opus-5-5[1m]": 500000}}, 1000000}, {"codex 기록 값", WindowInput{CLI: "codex", Model: "gpt-x", Recorded: 272000}, 272000},
		{"codex 설정 우선", WindowInput{CLI: "codex", Model: "gpt-6.1-sol", Recorded: 272000, Overrides: over}, 400000},
		{"codex 기록 없음", WindowInput{CLI: "codex", Model: "gpt-x"}, 0},
		{"모르는 CLI", WindowInput{CLI: "cursor", Model: "claude-sonnet-4-5"}, 0},
	}
	for _, tc := range cases {
		if got := Window(tc.in); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
	if p, ok := Percent(124000, 200000); !ok || p != 62 {
		t.Errorf("Percent = %d %v", p, ok)
	}
	if _, ok := Percent(124000, 0); ok {
		t.Error("창을 모르면 비율 없음")
	}
}

func TestProjectDirName(t *testing.T) {
	if got := ProjectDirName("/Users/me/src/app.wt/fix_login"); got != "-Users-me-src-app-wt-fix-login" {
		t.Fatalf("got %q", got)
	}
}

func TestFindWorkerClaude(t *testing.T) {
	root := newRoot(t)
	wt := filepath.Join(newRoot(t), "repo-wt", "fix-login")
	proj := ProjectDirName(wt)
	old := install(t, root, filepath.Join(proj, "aaaa-1111.jsonl"), "claude_normal.jsonl", "")
	recent := install(t, root, filepath.Join(proj, "bbbb-2222.jsonl"), "claude_broken.jsonl", "")
	agent := install(t, root, filepath.Join(proj, "agent-x.jsonl"), "claude_normal.jsonl", "")
	os.Chtimes(old, now.Add(-time.Hour), now.Add(-time.Hour))
	os.Chtimes(recent, now.Add(-time.Minute), now.Add(-time.Minute))
	os.Chtimes(agent, now, now)

	c := NewCache()
	if got := c.FindWorker("claude", root, wt, "", now); got != recent {
		t.Fatalf("가장 최근 jsonl = %q, want %q", got, recent)
	}
	if got := c.FindWorker("claude", root, wt, "aaaa-1111", now); got != old {
		t.Fatalf("session id 우선 = %q", got)
	}
	if got := c.FindWorker("claude", root, wt, "../../etc/passwd", now); got != recent {
		t.Fatalf("안전하지 않은 id는 무시 = %q", got)
	}
	if got := c.FindWorker("claude", root, filepath.Join(filepath.Dir(wt), "other"), "", now); got != "" {
		t.Fatalf("다른 worktree = %q", got)
	}
	if got := c.FindWorker("cursor", root, wt, "", now); got != "" {
		t.Fatalf("미지원 CLI = %q", got)
	}
}

func TestFindWorkerCodex(t *testing.T) {
	root := newRoot(t)
	wt := filepath.Join(newRoot(t), "repo-wt", "fix-login")
	day := func(d int) string { return now.AddDate(0, 0, -d).Format("2006/01/02") }
	match := install(t, root, filepath.Join(day(1), "rollout-2026-12-20T10-00-00-aaaa.jsonl"), "codex_normal.jsonl", wt)
	install(t, root, filepath.Join(day(0), "rollout-2026-12-21T10-00-00-bbbb.jsonl"), "codex_normal.jsonl", "/elsewhere")
	tooOld := install(t, root, filepath.Join(day(8), "rollout-2026-12-13T10-00-00-cccc.jsonl"), "codex_normal.jsonl", wt)
	os.Chtimes(tooOld, now, now)

	c := NewCache()
	if got := c.FindWorker("codex", root, wt, "", now); got != match {
		t.Fatalf("cwd가 같은 rollout = %q, want %q", got, match)
	}
	if got := c.FindWorker("codex", root, wt, "bbbb", now); !strings.HasSuffix(got, "bbbb.jsonl") {
		t.Fatalf("session id 우선 = %q", got)
	}
	if got := c.FindWorker("codex", root, filepath.Join(wt, "nope"), "", now); got != "" {
		t.Fatalf("맞는 cwd 없음 = %q", got)
	}

	// id가 파일 이름 중간에 들어 있기만 한 rollout(더 최근)은 그 id의 기록이 아니다.
	for _, name := range []string{"rollout-2026-12-21T11-00-00-xbbbb.jsonl", "rollout-2026-12-21T12-00-00-bbbb-2.jsonl"} {
		p := install(t, root, filepath.Join(day(0), name), "codex_normal.jsonl", "/elsewhere")
		os.Chtimes(p, now, now)
	}
	if got := c.FindWorker("codex", root, wt, "bbbb", now); filepath.Base(got) != "rollout-2026-12-21T10-00-00-bbbb.jsonl" {
		t.Fatalf("id는 정확히 일치해야 함 = %q", got)
	}
	// 부분 일치만 있는 id는 id로 찾지 않고 cwd 기준으로 찾는다.
	if got := c.FindWorker("codex", root, wt, "bbb", now); got != match {
		t.Fatalf("부분 일치 id = %q, want %q", got, match)
	}
}

// TestFindWorkerCodexByMetaID는 파일 이름에 id가 없어도 첫 줄 session_meta.id가 같은(cwd도 같은) rollout을
// 더 최근 rollout보다 먼저 고르는지 확인한다.
func TestFindWorkerCodexByMetaID(t *testing.T) {
	root := newRoot(t)
	wt := filepath.Join(newRoot(t), "repo-wt", "fix-login")
	day := now.Format("2006/01/02")
	byMeta := install(t, root, filepath.Join(day, "rollout-2026-12-21T09-00-00-renamed.jsonl"), "codex_normal.jsonl", wt)
	os.Chtimes(byMeta, now.Add(-time.Hour), now.Add(-time.Hour))
	newer := writeFile(t, filepath.Join(root, day, "rollout-2026-12-21T10-00-00-other.jsonl"),
		[]byte(`{"type":"session_meta","payload":{"id":"other","cwd":"`+wt+`"}}`+"\n"))
	os.Chtimes(newer, now, now)

	// 오래된 기록을 먼저 읽으면 meta를 읽으므로 id 일치를 찾는다.
	if got := NewCache().FindWorker("codex", root, wt, "0199-codex-session", now); got != byMeta {
		t.Fatalf("session_meta.id 일치 = %q, want %q", got, byMeta)
	}
	if got := NewCache().FindWorker("codex", root, wt, "", now); got != newer {
		t.Fatalf("id 없으면 최근 = %q, want %q", got, newer)
	}
}

// TestFindWorkerCodexByMetaIDInOlderDay는 오늘 폴더에 같은 worktree의 더 최근 rollout을 먼저 읽어도,
// 어제 폴더에서 파일 이름에 id가 없고 session_meta.id가 같은 rollout을 고르는지 확인한다.
func TestFindWorkerCodexByMetaIDInOlderDay(t *testing.T) {
	root := newRoot(t)
	wt := filepath.Join(newRoot(t), "repo-wt", "fix-login")
	newer := writeFile(t, filepath.Join(root, now.Format("2006/01/02"), "rollout-2026-12-21T10-00-00-other.jsonl"),
		[]byte(`{"type":"session_meta","payload":{"id":"other","cwd":"`+wt+`"}}`+"\n"))
	os.Chtimes(newer, now, now)
	yesterday := now.AddDate(0, 0, -1)
	byMeta := install(t, root, filepath.Join(yesterday.Format("2006/01/02"), "rollout-2026-12-20T09-00-00-renamed.jsonl"), "codex_normal.jsonl", wt)
	os.Chtimes(byMeta, yesterday, yesterday)

	c := NewCache()
	if got := c.FindWorker("codex", root, wt, "0199-codex-session", now); got != byMeta {
		t.Fatalf("어제 폴더의 session_meta.id 일치 = %q, want %q", got, byMeta)
	}
	if got := c.FindWorker("codex", root, wt, "", now); got != newer {
		t.Fatalf("id 없으면 최근 = %q, want %q", got, newer)
	}
}

// TestCodexSnapshotFindNew는 실행 전에 있던 rollout(같은 worktree라도)을 고르지 않고, 스냅샷 뒤에 생긴
// 같은 worktree의 rollout에서 session_meta.id를 읽는지 확인한다.
func TestCodexSnapshotFindNew(t *testing.T) {
	root := newRoot(t)
	wt := filepath.Join(newRoot(t), "repo-wt", "fix-login")
	start := time.Now()
	day := start.Format("2006/01/02")
	meta := func(id, cwd string) []byte {
		return []byte(`{"type":"session_meta","payload":{"id":"` + id + `","cwd":"` + cwd + `"}}` + "\n")
	}
	old := writeFile(t, filepath.Join(root, day, "rollout-a-old.jsonl"), meta("old", wt))

	snap := SnapshotCodex(root, start)
	// 실행 중 이전 세션 파일이 다시 쓰여 수정 시각이 바뀌어도 고르지 않는다.
	os.Chtimes(old, start.Add(time.Minute), start.Add(time.Minute))
	if got := snap.FindNew(wt, start); got != "" {
		t.Fatalf("새 rollout이 없는데 %q", got)
	}
	writeFile(t, filepath.Join(root, day, "rollout-b-other.jsonl"), meta("other", "/elsewhere"))
	writeFile(t, filepath.Join(root, day, "rollout-c-bad.jsonl"), meta("../bad", wt))
	stale := writeFile(t, filepath.Join(root, day, "rollout-d-stale.jsonl"), meta("stale", wt))
	os.Chtimes(stale, start.Add(-time.Hour), start.Add(-time.Hour))
	if got := snap.FindNew(wt, start); got != "" {
		t.Fatalf("다른 cwd·안전하지 않은 id·실행 전 시각 = %q", got)
	}
	writeFile(t, filepath.Join(root, day, "rollout-e-new.jsonl"), meta("new-id", wt))
	if got := snap.FindNew(wt, time.Now()); got != "new-id" {
		t.Fatalf("새 rollout id = %q", got)
	}
	if got := snap.FindNew(filepath.Join(wt, "x"), time.Now()); got != "" {
		t.Fatalf("다른 worktree = %q", got)
	}
	if got := SnapshotCodex("", start).FindNew(wt, start); got != "" {
		t.Fatalf("루트 없음 = %q", got)
	}
}

func TestCachePrune(t *testing.T) {
	root := newRoot(t)
	wt := filepath.Join(newRoot(t), "repo-wt", "fix-login")
	day := now.Format("2006/01/02")
	a := install(t, root, filepath.Join(day, "rollout-2026-12-21T10-00-00-aaaa.jsonl"), "codex_normal.jsonl", wt)
	c := NewCache()
	for i := 0; i < 2; i++ {
		if got := c.FindWorker("codex", root, wt, "", now); got != a {
			t.Fatalf("got %q", got)
		}
		if _, err := c.Read("codex", root, a); err != nil {
			t.Fatal(err)
		}
		c.Prune()
		// 이번 프레임에 쓴 경로는 남는다(첫 줄 값 + 사용량).
		if n := c.entries(); n != 2 {
			t.Fatalf("frame %d: entries = %d", i, n)
		}
	}
	// 기록이 사라지면 다음 프레임 뒤에 버린다.
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	if got := c.FindWorker("codex", root, wt, "", now); got != "" {
		t.Fatalf("got %q", got)
	}
	c.Prune()
	if n := c.entries(); n != 0 {
		t.Fatalf("사라진 경로가 남음: %d", n)
	}
	var nilCache *Cache
	nilCache.Prune()
}

func TestCacheSkipsUnchangedFile(t *testing.T) {
	root := newRoot(t)
	p := install(t, root, "proj/s.jsonl", "claude_normal.jsonl", "")
	c := NewCache()
	first, err := c.Read("claude", root, p)
	if err != nil || first.Usage.Tokens != 124000 {
		t.Fatalf("%+v %v", first, err)
	}
	// 크기·수정 시각이 같으면 내용이 바뀌어도 다시 읽지 않는다.
	info, _ := os.Stat(p)
	data, _ := os.ReadFile(p)
	writeFile(t, p, bytes.Replace(data, []byte(`"input_tokens":4000`), []byte(`"input_tokens":5000`), 1))
	os.Chtimes(p, info.ModTime(), info.ModTime())
	if got, _ := c.Read("claude", root, p); got.Usage.Tokens != 124000 || c.reads != 1 {
		t.Fatalf("캐시를 써야 함: %+v reads=%d", got.Usage, c.reads)
	}
	os.Chtimes(p, info.ModTime().Add(time.Second), info.ModTime().Add(time.Second))
	if got, _ := c.Read("claude", root, p); got.Usage.Tokens != 125000 || c.reads != 2 {
		t.Fatalf("수정 시각이 바뀌면 다시 읽어야 함: %+v reads=%d", got.Usage, c.reads)
	}
	var nilCache *Cache
	if got, err := nilCache.Read("claude", root, p); err != nil || got.Usage.Tokens != 125000 {
		t.Fatalf("nil 캐시도 읽어야 함: %+v %v", got, err)
	}
}

// ResolvePending은 있는 경로는 Resolve와 같게, 아직 없는 경로는 root 아래인지만 판정하고 경로를 돌려주지 않는다.
func TestResolvePending(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "sessions")
	inside := filepath.Join(root, "2026", "a.jsonl")
	if err := os.MkdirAll(filepath.Dir(inside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "other", "b.jsonl")
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// root 안에서 밖을 가리키는 링크
	if err := os.Symlink(filepath.Join(base, "other"), filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	rootLink := filepath.Join(base, "rootlink")
	if err := os.Symlink(root, rootLink); err != nil {
		t.Fatal(err)
	}

	if got, ok, err := ResolvePending(root, inside); err != nil || !ok || got != inside {
		t.Fatalf("있는 안쪽 경로 = %q %v %v", got, ok, err)
	}
	for _, p := range []string{
		filepath.Join(root, "2026", "new.jsonl"),        // 아직 없는 파일
		filepath.Join(root, "2027", "12", "new.jsonl"),  // 아직 없는 폴더 아래
		filepath.Join(rootLink, "2026", "x", "n.jsonl"), // 링크를 거친 root 안
	} {
		if got, ok, err := ResolvePending(root, p); err != nil || ok || got != "" {
			t.Fatalf("아직 없는 안쪽 경로 %s = %q %v %v", p, got, ok, err)
		}
	}
	for _, p := range []string{
		outside, // 있는 바깥 경로
		filepath.Join(base, "other", "new.jsonl"),  // 아직 없는 바깥 경로
		filepath.Join(root, "escape", "new.jsonl"), // 밖을 가리키는 링크 아래 새 파일
		root + "/../other/new.jsonl",               // .. 로 빠져나감
		root + "/escape/../new.jsonl",              // 밖을 가리키는 링크 뒤의 ..(어휘적으로는 root 안)
		root + "/2026/../2026/new.jsonl",           // 아직 없는 경로의 ..는 모두 거부
		root,                                       // root 자체
		"relative/a.jsonl",
	} {
		if _, _, err := ResolvePending(root, p); !errors.Is(err, ErrOutsideRoot) {
			t.Fatalf("바깥 경로 %s: err = %v", p, err)
		}
	}
	if _, _, err := ResolvePending("", inside); !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("빈 root: %v", err)
	}
	// root가 아직 없어도(처음 실행) 그 아래의 새 경로는 안쪽으로, 밖은 바깥으로 본다.
	if got, ok, err := ResolvePending(filepath.Join(base, "none"), filepath.Join(base, "none", "y", "a.jsonl")); err != nil || ok || got != "" {
		t.Fatalf("없는 root 아래: %q %v %v", got, ok, err)
	}
	if _, _, err := ResolvePending(filepath.Join(base, "none"), filepath.Join(base, "other", "new.jsonl")); !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("없는 root 밖: %v", err)
	}
}
