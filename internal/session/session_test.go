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
	for name, p := range map[string]string{
		"루트 밖":     secret,
		"파일 링크 탈출": link,
		"폴더 링크 탈출": filepath.Join(dirLink, "secret.jsonl"),
		".. 탈출":    filepath.Join(root, "proj", "..", "..", filepath.Base(outside), "secret.jsonl"),
		"루트 자체":    root,
		"상대 경로":    "proj/ok.jsonl",
		"없는 파일":    filepath.Join(root, "proj", "missing.jsonl"),
		"접두사 함정":   root + "-evil/x.jsonl",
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
		{"모르는 claude 모델", WindowInput{CLI: "claude", Model: "claude-opus-5-5"}, 0},
		{"비슷한 이름은 추정하지 않음", WindowInput{CLI: "claude", Model: "claude-sonnet-4-5-preview"}, 0},
		{"설정 우선", WindowInput{CLI: "claude", Model: "claude-opus-5-5", Overrides: over}, 500000},
		{"[1m] 힌트", WindowInput{CLI: "claude", Model: "claude-opus-4-6", Hint: "claude-opus-4-6[1m]"}, 1000000},
		{"[1M] 대문자", WindowInput{CLI: "claude", Hint: "opus[1M]"}, 1000000},
		{"200k 초과면 1M 창", WindowInput{CLI: "claude", Model: "claude-sonnet-4-5", Tokens: 250000}, 1000000},
		{"codex 기록 값", WindowInput{CLI: "codex", Model: "gpt-x", Recorded: 272000}, 272000},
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
