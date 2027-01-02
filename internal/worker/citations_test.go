package worker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worktree"
)

func TestCitations(t *testing.T) {
	text := "internal/worker/evidence.go:100-145와 docs/workers.md, README.md:12를 봤고 커밋 3532242a·ae9d8cf를 참고. " +
		"README.md만 적은 것, v1.2.3, go1.23, https://github.com/nowgnas/steward/blob/main/x.go, example.com/a.html, " +
		"UUID 123e4567-e89b-42d3-a456-426614174000, 숫자 1234567, 단어 deadbeef, .github/workflows/ci.yml, ../secret.txt, /etc/hosts.conf"
	got := Citations(text)
	want := []Citation{
		{Path: "internal/worker/evidence.go", Line: 100, EndLine: 145},
		{Path: "docs/workers.md"},
		{Path: "README.md", Line: 12},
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
	}
	for _, c := range cases {
		if got := run(c.text, c.changes...); got != c.want {
			t.Errorf("%q: %+v, want %+v", c.text, got, c.want)
		}
	}
	gone := CheckCitations(context.Background(), CitationInput{Dir: filepath.Join(dir, "없음"), Text: "pkg/a.go 커밋 abc1234", CommitExists: commits})
	if gone != (CitationResult{Checked: 2, Unverified: 2}) {
		t.Errorf("worktree 없음: %+v", gone)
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
