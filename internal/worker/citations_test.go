package worker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worktree"
)

func TestCitations(t *testing.T) {
	text := "internal/worker/evidence.go:100-145와 docs/workers.md, README.md:12를 봤고 커밋 3532242a·ae9d8cf를 참고. " +
		"README.md만 적은 것, v1.2.3, go1.23, https://github.com/nowgnas/steward/blob/main/x.go, example.com/a.html, " +
		"UUID 123e4567-e89b-42d3-a456-426614174000, 숫자 1234567, 단어 deadbeef, .github/workflows/ci.yml, ../secret.txt, /etc/hosts.conf"
	got := Citations(text)
	want := []Citation{
		{Path: "internal/worker/evidence.go", HasLine: true, Line: 100, EndLine: 145},
		{Path: "docs/workers.md"},
		{Path: "README.md", HasLine: true, Line: 12, EndLine: 12},
		{Path: ".github/workflows/ci.yml"},
		{Path: "../secret.txt"},
		{Path: "/etc/hosts.conf"},
		{Commit: "3532242a"},
		{Commit: "ae9d8cf"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Citations =\n%+v\nwant\n%+v", got, want)
	}
	if got := Citations("같은 파일 a/b.go a/b.go a/b.go:3"); len(got) != 2 {
		t.Fatalf("중복: %+v", got)
	}
}

// TestCitationsNotPaths는 흔한 근거 문장 속 파일이 아닌 표기(Go 식별자, 커밋 범위, 잘린 이름, diff 접두어는
// CheckCitations에서)를 파일 인용으로 읽지 않는지 본다.
func TestCitationsNotPaths(t *testing.T) {
	for _, text := range []string{
		"git diff origin/main...HEAD",
		"git diff origin/main...feature 확인",
		"internal/worktree.CommitExists로 확인",
		"os/exec.Command 호출",
		"crypto/sha256.Sum256(x)",
		"net/url.URL 사용",
		"pkg/x.abcdefghijkl",
		"pkg/a.go-old",
		"pkg/a.go.bak2x/y",
	} {
		if got := Citations(text); len(got) != 0 {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

// TestCitationsRealPaths는 실제 파일 인용이 감싼 문자·문장 부호·줄 범위와 함께여도 그대로 인식되는지 본다.
func TestCitationsRealPaths(t *testing.T) {
	start := Citation{Path: "internal/worker/start.go"}
	at := func(l, e int) Citation {
		return Citation{Path: "internal/worker/start.go", HasLine: true, Line: l, EndLine: e}
	}
	cases := []struct {
		text string
		want Citation
	}{
		{"internal/worker/start.go", start},
		{"internal/worker/start.go:157", at(157, 157)},
		{"internal/worker/start.go:10-20", at(10, 20)},
		{"`internal/worker/start.go`", start},
		{"(internal/worker/start.go:157)", at(157, 157)},
		{"[internal/worker/start.go]", start},
		{"\"internal/worker/start.go\"", start},
		{"internal/worker/start.go를 고쳤다.", start},
		{"internal/worker/start.go.", start},
		{"internal/worker/start.go:157. 다음", at(157, 157)},
		{"internal/worker/start.go:157:3 컬럼", at(157, 157)},
		{"internal/worker/start.go, docs", start},
		{"x.R:3", Citation{Path: "x.R", HasLine: true, Line: 3, EndLine: 3}},
		{"a.go:0", Citation{Path: "a.go", HasLine: true}},
	}
	for _, c := range cases {
		if got := Citations(c.text); !reflect.DeepEqual(got, []Citation{c.want}) {
			t.Errorf("%q: %+v, want %+v", c.text, got, c.want)
		}
	}
}

func citeRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"pkg/a.go": "1\n2\n3\n", "docs/n.md": "한 줄(줄바꿈 없음)"} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "pkg", "link.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "ext")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestCheckCitations는 있는 파일·줄·커밋은 통과, 없는 것은 없음, worktree 밖·심볼릭 링크·조회 실패는 확인 못 함,
// 이번 작업에서 지운 파일은 없음으로 보지 않는지 본다.
func TestCheckCitations(t *testing.T) {
	dir := citeRepo(t)
	commits := func(_ context.Context, _ string, rev string) (bool, error) {
		switch rev {
		case "abc1234":
			return true, nil
		case "def5678":
			return false, nil
		}
		return false, errors.New("조회 실패")
	}
	run := func(text string, changes ...string) CitationResult {
		var ch []worktree.FileChange
		for _, c := range changes {
			ch = append(ch, worktree.FileChange{Path: c, Deletions: 1})
		}
		return CheckCitations(context.Background(), CitationInput{Dir: dir, Text: text, Changes: ch, ChangesKnown: true, CommitExists: commits})
	}
	cases := []struct {
		text    string
		changes []string
		want    CitationResult
	}{
		{"pkg/a.go:3 docs/n.md:1 커밋 abc1234", nil, CitationResult{Checked: 3}},
		{"pkg/a.go:4", nil, CitationResult{Checked: 1, Missing: 1}},
		{"pkg/a.go:2-9", nil, CitationResult{Checked: 1, Missing: 1}},
		{"pkg/none.go 커밋 def5678", nil, CitationResult{Checked: 2, Missing: 2}},
		{"pkg/gone.go", []string{"pkg/gone.go"}, CitationResult{Checked: 1}},
		{"pkg/a.go/x.go", nil, CitationResult{Checked: 1, Missing: 1}},
		{"pkg/link.go ext/outside.go ../a.go /etc/x.conf 커밋 fedcba9", nil, CitationResult{Checked: 5, Unverified: 5}},
		{"README.md만, 일반 문장", nil, CitationResult{}},
		{"pkg/a.go:0", nil, CitationResult{Checked: 1, Missing: 1}},
		{"pkg/a.go:0-2", nil, CitationResult{Checked: 1, Missing: 1}},
		{"pkg/a.go:3-2", nil, CitationResult{Checked: 1, Missing: 1}},
		{"pkg/a.go:1-3", nil, CitationResult{Checked: 1}},
		{"diff --git a/pkg/a.go b/pkg/a.go, a/foo.go b/foo.go", nil, CitationResult{}},
		{"os/exec.Command·internal/worktree.CommitExists·git diff origin/main...HEAD", nil, CitationResult{}},
	}
	for _, c := range cases {
		if got := run(c.text, c.changes...); got != c.want {
			t.Errorf("%q: %+v, want %+v", c.text, got, c.want)
		}
	}
	unknown := CheckCitations(context.Background(), CitationInput{Dir: dir, Text: "pkg/none.go pkg/a.go:9 pkg/a.go:2", CommitExists: commits})
	if unknown != (CitationResult{Checked: 3, Missing: 1, Unverified: 1}) {
		t.Errorf("변경 목록 모름: 없는 파일은 확인 못 함, 있는 파일의 없는 줄은 없음이어야: %+v", unknown)
	}
	gone := CheckCitations(context.Background(), CitationInput{Dir: filepath.Join(dir, "없음"), Text: "pkg/a.go 커밋 abc1234", CommitExists: commits})
	if gone != (CitationResult{Checked: 2, Unverified: 2}) {
		t.Errorf("worktree 없음: %+v", gone)
	}
}

// TestCheckCitationsDiffPrefixDir는 worktree 맨 위에 실제 `a` 폴더가 있으면 `a/…`를 diff 접두어로 빼지 않고 확인하는지 본다.
func TestCheckCitationsDiffPrefixDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "x.go"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := CheckCitations(context.Background(), CitationInput{Dir: dir, Text: "a/x.go a/none.go b/x.go", ChangesKnown: true})
	if got != (CitationResult{Checked: 2, Missing: 1}) {
		t.Fatalf("%+v", got)
	}
}

// TestCheckCitationsDiffPrefix는 diff 접두어(`a/`·`b/`)를 worktree가 있을 때만 빼고, 뺀 것은 인용 수 상한에
// 세지 않으며, `..`·`.git`이 든 경로와 줄 번호가 붙은 인용은 접두어로 빼지 않는지 본다.
func TestCheckCitationsDiffPrefix(t *testing.T) {
	dir := citeRepo(t)
	check := func(d, text string, changes ...string) CitationResult {
		var ch []worktree.FileChange
		for _, c := range changes {
			ch = append(ch, worktree.FileChange{Path: c, Deletions: 1})
		}
		return CheckCitations(context.Background(), CitationInput{Dir: d, Text: text, Changes: ch, ChangesKnown: true})
	}
	for _, d := range []string{"", filepath.Join(dir, "없음")} {
		if got := check(d, "a/foo.go b/foo.go"); got != (CitationResult{Checked: 2, Unverified: 2}) {
			t.Errorf("worktree 없음(%q): a/·b/도 확인 못 함이어야: %+v", d, got)
		}
	}
	var many []string
	for i := 0; i < maxCitations+5; i++ {
		many = append(many, "a/f"+strconv.Itoa(i)+".go")
	}
	if n := len(Citations(strings.Join(many, " "))); n != maxCitations {
		t.Errorf("Citations 상한: %d", n)
	}
	if got := check(dir, strings.Join(many, " ")+" pkg/none.go"); got != (CitationResult{Checked: 1, Missing: 1}) {
		t.Errorf("diff 접두어가 상한을 먼저 쓰면 안 됨: %+v", got)
	}
	if got := check(dir, "a/../secret.txt a/.git/config.bak"); got != (CitationResult{Checked: 2, Unverified: 2}) {
		t.Errorf("`..`·`.git` 경로는 접두어로 빼지 않고 확인 못 함이어야: %+v", got)
	}
	if got := check(dir, "a/foo.go:12 b/pkg/x.go:3-4"); got != (CitationResult{Checked: 2, Unverified: 2}) {
		t.Errorf("줄 번호가 붙은 a/·b/ 인용은 확인 못 함이어야: %+v", got)
	}
	if got := check(dir, "a/foo.go:12", "a/foo.go"); got != (CitationResult{Checked: 1}) {
		t.Errorf("지운 파일의 줄 번호 인용은 통과여야: %+v", got)
	}
}

// TestAddCitations는 없는 인용은 불일치(확인 필요), 확인 못 한 인용은 확인 못 함 항목이 되고 파일 이름이 남지 않는지 본다.
func TestAddCitations(t *testing.T) {
	c := CheckEvidence(EvidenceInput{Result: ResultDone, Evidence: "docs/x.md 확인"})
	AddCitations(c, CitationResult{Checked: 2, Missing: 1, Unverified: 1})
	if !EvidenceMismatch(c) || c.CitationsChecked != 2 || c.CitationsMissing != 1 || c.CitationsUnverified != 1 {
		t.Fatalf("%+v", c)
	}
	only := &state.EvidenceCheck{}
	AddCitations(only, CitationResult{Checked: 1, Unverified: 1})
	if EvidenceMismatch(only) {
		t.Fatalf("확인 못 함만으로는 불일치가 아님: %+v", only)
	}
	none := &state.EvidenceCheck{}
	AddCitations(none, CitationResult{})
	if len(none.Findings) != 0 || none.CitationsChecked != 0 {
		t.Fatalf("인용 없음: %+v", none)
	}
	if strings.Contains(FindingLabel(FindingCitedMissing), "docs/x.md") {
		t.Fatal("라벨에 파일 이름")
	}
}

// TestCommitExistsReal은 실제 git 저장소에서 있는 커밋·없는 커밋·이름이 아닌 값을 구분하는지 본다.
func TestCommitExistsReal(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		out, err := runGit(dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(out)
	}
	git("init", "-q")
	git("-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "--allow-empty", "-m", "x")
	head := git("rev-parse", "HEAD")
	if ok, err := worktree.CommitExists(context.Background(), dir, head[:9]); !ok || err != nil {
		t.Fatalf("있는 커밋: %v %v", ok, err)
	}
	if ok, err := worktree.CommitExists(context.Background(), dir, "0123456789abcdef0123456789abcdef01234567"); ok || err != nil {
		t.Fatalf("없는 커밋: %v %v", ok, err)
	}
	if _, err := worktree.CommitExists(context.Background(), dir, "HEAD"); err == nil {
		t.Fatal("16진수가 아닌 이름은 오류")
	}
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestCountLinesSwapped는 확인(Lstat)과 열기 사이에 파일이 심볼릭 링크·FIFO·다른 파일로 바뀌면
// 줄을 세지 않고 오류를 내며, FIFO에서 멈추지 않는지 본다.
func TestCountLinesSwapped(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.md")
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("1\n2\n3\n4\n5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write := func() os.FileInfo {
		t.Helper()
		_ = os.Remove(p)
		if err := os.WriteFile(p, []byte("a\nb\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}

	want := write()
	if n, err := countLines(p, want); err != nil || n != 2 {
		t.Fatalf("그대로: n=%d err=%v", n, err)
	}

	want = write()
	_ = os.Remove(p)
	if err := os.Symlink(outside, p); err != nil {
		t.Fatal(err)
	}
	if n, err := countLines(p, want); err == nil {
		t.Fatalf("심볼릭 링크로 바뀐 파일을 셈: n=%d", n)
	}

	want = write()
	_ = os.Remove(p)
	if err := syscall.Mkfifo(p, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := countLines(p, want); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO로 바뀐 파일을 셈")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("FIFO에서 멈춤")
	}

	// 새 파일을 먼저 만든 뒤 덮어써서, 지운 파일의 inode 번호가 다시 쓰이지 않게 한다.
	want = write()
	if err := os.WriteFile(p+".new", []byte("x\ny\nz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p+".new", p); err != nil {
		t.Fatal(err)
	}
	if n, err := countLines(p, want); err == nil {
		t.Fatalf("다른 파일로 바뀐 파일을 셈: n=%d", n)
	}
}

// TestCitationsReview135는 재리뷰 지적을 본다: 호스트:포트는 파일 인용이 아니고, `=`·`**`·`|` 뒤 경로는 찾으며,
// 지운 파일도 잘못된 줄 번호는 없음이고, 커밋 조회는 전체 기한을 넘기면 확인 못 함이다.
func TestCitationsReview135(t *testing.T) {
	for _, text := range []string{"api.example.com:443에 연결", "example.com:8080", "db.internal:5432", "svc.local:80"} {
		if got := Citations(text); len(got) != 0 {
			t.Errorf("%q: 호스트:포트를 인용으로 봄: %+v", text, got)
		}
	}
	if got := Citations("config.local.json:3"); len(got) != 1 {
		t.Errorf("점이 여러 개인 파일 인용을 놓침: %+v", got)
	}
	for _, text := range []string{"file=internal/worker/a.go", "**internal/worker/a.go**", "|internal/worker/a.go|", "> internal/worker/a.go"} {
		got := Citations(text)
		if len(got) != 1 || got[0].Path != "internal/worker/a.go" {
			t.Errorf("%q: %+v", text, got)
		}
	}

	dir := t.TempDir()
	deleted := []worktree.FileChange{{Path: "gone.go"}}
	for _, text := range []string{"gone.go:0", "gone.go:5-3"} {
		r := CheckCitations(context.Background(), CitationInput{Dir: dir, Text: text, Changes: deleted, ChangesKnown: true})
		if r.Missing != 1 {
			t.Errorf("%q: 지운 파일의 잘못된 줄 번호가 통과: %+v", text, r)
		}
	}
	if r := CheckCitations(context.Background(), CitationInput{Dir: dir, Text: "gone.go:3", Changes: deleted, ChangesKnown: true}); r.Missing != 0 || r.Unverified != 0 {
		t.Errorf("지운 파일 인용: %+v", r)
	}

	old := citationCommitDeadline
	citationCommitDeadline = 50 * time.Millisecond
	t.Cleanup(func() { citationCommitDeadline = old })
	calls := 0
	slow := func(ctx context.Context, _, _ string) (bool, error) {
		calls++
		<-ctx.Done()
		return false, ctx.Err()
	}
	start := time.Now()
	r := CheckCitations(context.Background(), CitationInput{Dir: dir, Text: "커밋 abc1234 def5678 0a1b2c3", CommitExists: slow})
	if r.Checked != 3 || r.Unverified != 3 || calls != 1 {
		t.Errorf("기한 넘긴 커밋 조회: %+v calls=%d", r, calls)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("전체 기한이 지켜지지 않음: %v", d)
	}
}
