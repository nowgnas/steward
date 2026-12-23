package review

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worktree"
)

func reasonRules(r Risk) []string {
	out := make([]string, len(r.Reasons))
	for i, reason := range r.Reasons {
		out[i] = reason.Rule
	}
	return out
}

func TestAssessRiskSmallChangeWithTestsIsLow(t *testing.T) {
	r := AssessRisk([]worktree.FileChange{
		{Path: "internal/report/report.go", Additions: 12, Deletions: 3},
		{Path: "internal/report/report_test.go", Additions: 20},
	}, nil)
	if r.Level != RiskLow || r.Score != 0 || len(r.Reasons) != 0 {
		t.Fatalf("작은 변경 + 테스트 = 낮음이어야 함: %+v", r)
	}
	if r.Files != 2 || r.Lines != 35 || r.TestFiles != 1 || r.CodeFiles != 1 || !r.TestsChanged {
		t.Fatalf("요약 = %+v", r)
	}
	if got := r.Summary(false); got != "낮음 (점수 0): 작은 변경" {
		t.Fatalf("Summary = %q", got)
	}
}

func TestAssessRiskSensitivePathsAreHigh(t *testing.T) {
	r := AssessRisk([]worktree.FileChange{
		{Path: "internal/hook/bash.go", Additions: 4},
		{Path: "internal/hook/bash_test.go", Additions: 4},
		{Path: ".github/workflows/ci.yml", Additions: 2},
		{Path: "go.mod", Additions: 1, Deletions: 1},
		{Path: "go.sum", Additions: 2, Deletions: 2},
	}, nil)
	if r.Level != RiskHigh {
		t.Fatalf("민감 경로 = 높음이어야 함: %+v", r)
	}
	if want := []string{RuleSensitiveHook, RuleSensitiveCI, RuleSensitiveDeps}; !slices.Equal(reasonRules(r), want) {
		t.Fatalf("근거 = %v, want %v", reasonRules(r), want)
	}
	if r.Score != 5+5+5 {
		t.Fatalf("점수 = %d", r.Score)
	}
	deps := r.Reasons[2]
	if deps.Count != 2 || !slices.Equal(deps.Paths, []string{"go.mod", "go.sum"}) {
		t.Fatalf("의존성 근거 = %+v", deps)
	}
	if got := r.Summary(true); got != "high (score 15): hook 2, CI/infra 1, dependencies 2" {
		t.Fatalf("Summary(en) = %q", got)
	}
	if got := r.Summary(false); got != "높음 (점수 15): hook 2개, CI·인프라 1개, 의존성 파일 2개" {
		t.Fatalf("Summary(ko) = %q", got)
	}
}

// 이슈 #72 수용 기준: 의존성 파일(go.mod) 하나만 바뀌어도 높음이고 이유가 나온다.
func TestAssessRiskGoModOnlyIsHigh(t *testing.T) {
	r := AssessRisk([]worktree.FileChange{{Path: "go.mod", Additions: 1, Deletions: 1}}, nil)
	if r.Level != RiskHigh || r.Score != RiskHighScore || !slices.Equal(reasonRules(r), []string{RuleSensitiveDeps}) {
		t.Fatalf("go.mod만 바뀌면 높음이어야 함: %+v", r)
	}
	if got := r.Summary(false); got != "높음 (점수 5): 의존성 파일 1개" {
		t.Fatalf("Summary = %q", got)
	}
}

func TestAssessRiskEachSensitiveCategory(t *testing.T) {
	for _, tc := range []struct {
		path, rule string
	}{
		{"internal/auth/middleware.go", RuleSensitiveAuth},
		{"src/LoginController.java", RuleSensitiveAuth},
		{"app/OAuthToken_store.py", RuleSensitiveAuth},
		{"web/session-store.ts", RuleSensitiveAuth},
		{"billing/invoice.go", RuleSensitivePayment},
		{"src/payments/charge.rb", RuleSensitivePayment},
		{".husky/pre-commit", RuleSensitiveHook},
		{"pkg/webhooks/hooks.go", RuleSensitiveHook},
		{"internal/permissions.go", RuleSensitiveSecurity},
		{"config/secrets.yaml", RuleSensitiveSecurity},
		{"certs/server.pem", RuleSensitiveSecurity},
		{".env.production", RuleSensitiveSecurity},
		{".gitlab-ci.yml", RuleSensitiveCI},
		{"deploy/Dockerfile", RuleSensitiveCI},
		{"web/package-lock.json", RuleSensitiveDeps},
		{"Cargo.lock", RuleSensitiveDeps},
		{"db/migrations/0001_init.sql", RuleSensitiveMigrate},
		{".claude/settings.json", RuleSensitiveHook},
		{"web/.claude/settings.local.json", RuleSensitiveHook},
		{".codex/config.toml", RuleSensitiveHook},
		{".gemini/settings.json", RuleSensitiveHook},
		{".cursor/rules/a.mdc", RuleSensitiveHook},
		{".mcp.json", RuleSensitiveHook},
		{"CLAUDE.md", RuleSensitiveSecurity},
		{"pkg/AGENTS.md", RuleSensitiveSecurity},
		{"GEMINI.md", RuleSensitiveSecurity},
		{".gitattributes", RuleSensitiveSecurity},
		{".gitconfig", RuleSensitiveSecurity},
		{".gitmodules", RuleSensitiveDeps},
		{"web/bun.lock", RuleSensitiveDeps},
		{"compose.yaml", RuleSensitiveCI},
		{"deploy/compose.yml", RuleSensitiveCI},
		{".github/workflows/ci.yml", RuleSensitiveCI},
		{"services/api/.github/workflows/ci.yml", RuleSensitiveCI},
	} {
		r := AssessRisk([]worktree.FileChange{{Path: tc.path, Additions: 1}}, nil)
		if !slices.Contains(reasonRules(r), tc.rule) {
			t.Errorf("%s: 근거 %v에 %s가 없음", tc.path, reasonRules(r), tc.rule)
		}
	}
	for _, p := range []string{"internal/tokenizer/lex.go", "docs/author.md", "README.md", "cmd/app/payload.go", "docs/claude.md", "x.claude/a.go"} {
		r := AssessRisk([]worktree.FileChange{{Path: p, Additions: 1}}, nil)
		for _, rule := range reasonRules(r) {
			if strings.HasPrefix(rule, "sensitive_") {
				t.Errorf("%s: 민감 경로로 보면 안 됨(%s)", p, rule)
			}
		}
	}
}

func TestAssessRiskNoTestsAndSize(t *testing.T) {
	r := AssessRisk([]worktree.FileChange{{Path: "internal/report/report.go", Additions: 30}}, nil)
	if r.Level != RiskMedium || !slices.Equal(reasonRules(r), []string{RuleNoTestChanges}) {
		t.Fatalf("테스트 없는 코드 변경 = 보통: %+v", r)
	}
	docs := AssessRisk([]worktree.FileChange{{Path: "README.md", Additions: 30}}, nil)
	if docs.Level != RiskLow {
		t.Fatalf("문서만 바뀌면 테스트를 요구하지 않음: %+v", docs)
	}
	var many []worktree.FileChange
	for i := range 20 {
		many = append(many, worktree.FileChange{Path: fmt.Sprintf("pkg/f%d.go", i), Additions: 30})
		many = append(many, worktree.FileChange{Path: fmt.Sprintf("pkg/f%d_test.go", i), Additions: 30})
	}
	big := AssessRisk(many, nil)
	if big.Level != RiskHigh || !slices.Equal(reasonRules(big), []string{RuleSizeLines, RuleSizeFiles}) || big.Score != 3+2 {
		t.Fatalf("큰 변경: %+v", big)
	}
	bin := AssessRisk([]worktree.FileChange{{Path: "assets/logo.png", Binary: true}}, nil)
	if bin.BinaryFiles != 1 || bin.Lines != 0 || bin.Level != RiskLow {
		t.Fatalf("이진 파일: %+v", bin)
	}
}

// 삭제만 한 테스트 파일, 이진·줄 수를 세지 못한 테스트 파일, 줄 변경 없는 테스트 파일은 테스트 변경이 아니다.
func TestAssessRiskDeletedTestsDoNotCount(t *testing.T) {
	for _, test := range []worktree.FileChange{
		{Path: "internal/report/report_test.go", Deletions: 40},
		{Path: "internal/report/testdata/golden.bin", Binary: true},
		{Path: "internal/report/report_test.go"},
	} {
		r := AssessRisk([]worktree.FileChange{{Path: "internal/report/report.go", Additions: 10}, test}, nil)
		if r.TestsChanged || r.TestFiles != 0 || r.Level != RiskMedium || !slices.Equal(reasonRules(r), []string{RuleNoTestChanges}) {
			t.Errorf("%+v: 테스트 변경으로 세면 안 됨: %+v", test, r)
		}
	}
	r := AssessRisk([]worktree.FileChange{
		{Path: "internal/report/report.go", Additions: 10},
		{Path: "internal/report/report_test.go", Additions: 1, Deletions: 40},
	}, nil)
	if !r.TestsChanged || r.TestFiles != 1 || r.Level != RiskLow {
		t.Fatalf("줄을 추가한 테스트 수정은 테스트 변경: %+v", r)
	}
}

// testdata·fixture 같은 데이터 파일은 테스트 폴더 아래여도 테스트 변경이 아니다. 코드 확장자이거나 테스트 파일
// 이름 규칙에 맞는 것만 센다.
func TestAssessRiskTestDataDoesNotCount(t *testing.T) {
	for _, data := range []string{
		"internal/report/testdata/golden.json",
		"tests/fixtures/users.yaml",
		"spec/fixtures/payload.txt",
		"internal/report/testdata/case.input",
	} {
		r := AssessRisk([]worktree.FileChange{{Path: "internal/report/report.go", Additions: 10}, {Path: data, Additions: 5}}, nil)
		if r.TestsChanged || !slices.Contains(reasonRules(r), RuleNoTestChanges) {
			t.Errorf("%s: 데이터 파일은 테스트 변경이 아님: %+v", data, r)
		}
	}
	for _, test := range []string{
		"internal/report/report_test.go",
		"tests/test_report.py",
		"tests/helpers.py",
		"e2e/run.sh",
		"spec/report_spec.rb",
		"web/app.test.tsx",
		"test/cli.bats",
	} {
		r := AssessRisk([]worktree.FileChange{{Path: "internal/report/report.go", Additions: 10}, {Path: test, Additions: 5}}, nil)
		if !r.TestsChanged || r.Level != RiskLow {
			t.Errorf("%s: 테스트 변경으로 세야 함: %+v", test, r)
		}
	}
}

// 서브모듈(gitlink) 변경은 의존성 파일 근거로 세고, 이미 근거에 있는 경로는 한 번만 센다.
func TestAssessRiskSubmodules(t *testing.T) {
	r := assessRisk(nil, []string{"vendor/lib"}, nil)
	if r.Level != RiskHigh || r.Score != 5 || r.Files != 1 || !slices.Equal(reasonRules(r), []string{RuleSensitiveDeps}) {
		t.Fatalf("서브모듈만 바뀜: %+v", r)
	}
	if !slices.Equal(r.Reasons[0].Paths, []string{"vendor/lib"}) || r.Reasons[0].Count != 1 {
		t.Fatalf("근거 경로: %+v", r.Reasons[0])
	}
	r = assessRisk([]worktree.FileChange{{Path: ".gitmodules", Additions: 3}, {Path: "go.mod", Additions: 1}}, []string{"go.mod", "vendor/lib", "vendor/lib"}, nil)
	if deps := r.Reasons[0]; r.Score != 5 || deps.Rule != RuleSensitiveDeps || deps.Count != 3 ||
		!slices.Equal(deps.Paths, []string{".gitmodules", "go.mod", "vendor/lib"}) || r.Files != 3 {
		t.Fatalf("중복 없이 합침: %+v", r)
	}
	if got := AssessRisk(nil, nil); got.Level != RiskLow || got.Files != 0 {
		t.Fatalf("AssessRisk는 서브모듈 없음: %+v", got)
	}
}

func TestAssessRiskRepoPatterns(t *testing.T) {
	changes := []worktree.FileChange{
		{Path: "infra/prod/main.go", Additions: 1},
		{Path: "infra/prod/main_test.go", Additions: 1},
		{Path: "docs/x.md", Additions: 1},
	}
	if r := AssessRisk(changes, nil); r.Level != RiskLow {
		t.Fatalf("설정 없으면 낮음: %+v", r)
	}
	r := AssessRisk(changes, []string{"infra/**", "*.md", "unused/**"})
	if r.Level != RiskHigh || !slices.Equal(reasonRules(r), []string{RuleSensitiveRepo}) {
		t.Fatalf("저장소 설정 반영: %+v", r)
	}
	reason := r.Reasons[0]
	if reason.Count != 3 || !slices.Equal(reason.Patterns, []string{"infra/**", "*.md"}) {
		t.Fatalf("근거 = %+v", reason)
	}
}

func TestAssessRiskCapsPaths(t *testing.T) {
	var changes []worktree.FileChange
	for i := range 15 {
		changes = append(changes, worktree.FileChange{Path: fmt.Sprintf("auth/f%02d.md", i)})
	}
	r := AssessRisk(changes, nil)
	if len(r.Reasons) != 2 || r.Reasons[0].Count != 15 || len(r.Reasons[0].Paths) != maxReasonPaths {
		t.Fatalf("경로 상한: %+v", r.Reasons)
	}
}

func TestPathWords(t *testing.T) {
	got := pathWords("internal/OAuthToken_store.go")
	for _, w := range []string{"internal", "o", "auth", "token", "store", "go"} {
		if !got[w] {
			t.Errorf("%q 없음: %v", w, got)
		}
	}
	if w := pathWords("JWTValidator.kt"); !w["jwt"] || !w["validator"] {
		t.Errorf("약어 분리: %v", w)
	}
}

// TestAssessWorktreeReadsChangesWithoutContent는 실제 git worktree 기록에서 worktree.Changes로 읽은 변경을
// 점수화하고, JSON에 파일 내용이 들어가지 않는지 본다.
func TestAssessWorktreeReadsChangesWithoutContent(t *testing.T) {
	repo, dir, base, git := linkedWorktree(t)
	const secret = "TOP-SECRET-CONTENT"
	if err := os.MkdirAll(filepath.Join(dir, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".github", "workflows", "ci.yml"), []byte(secret+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "ci")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := AssessWorktree(context.Background(), state.Worktree{Path: dir, RepoRoot: repo, BaseCommit: base}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Level != RiskHigh || !slices.Equal(reasonRules(r), []string{RuleSensitiveCI, RuleSensitiveDeps}) || r.Files != 2 {
		t.Fatalf("위험도 = %+v", r)
	}
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), secret) {
		t.Fatalf("파일 내용이 들어감: %s", data)
	}
	if _, err := AssessWorktree(context.Background(), state.Worktree{Path: dir, RepoRoot: repo}, nil); err == nil {
		t.Fatal("기준 커밋이 없으면 오류여야 함")
	}
}

// linkedWorktree는 메인 저장소(repo)에 빈 커밋(base)을 만들고 git worktree add로 linked worktree(dir)를 만든다.
// git은 worktree에서 실행하는 함수다.
func linkedWorktree(t *testing.T) (repo, dir, base string, git func(args ...string) string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo = t.TempDir()
	dir = filepath.Join(t.TempDir(), "wt")
	gitAt := func(at string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", at, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "protocol.file.allow=always"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	gitAt(repo, "init", "-q", "-b", "main")
	gitAt(repo, "commit", "-q", "--allow-empty", "-m", "init")
	base = gitAt(repo, "rev-parse", "HEAD")
	gitAt(repo, "worktree", "add", "-q", "-b", "steward/job", dir)
	return repo, dir, base, func(args ...string) string { t.Helper(); return gitAt(dir, args...) }
}

// TestAssessWorktreeSubmoduleAndGitDirs는 서브모듈 포인터 추가가 의존성 근거로 높음이 되고, worktree의 .git을
// 다른 저장소로 바꾸면 위험도를 내지 않고 오류인지 본다.
func TestAssessWorktreeSubmoduleAndGitDirs(t *testing.T) {
	repo, dir, base, git := linkedWorktree(t)
	git("update-index", "--add", "--cacheinfo", "160000,"+base+",vendor/lib")
	git("commit", "-q", "-m", "add submodule")
	wt := state.Worktree{Path: dir, RepoRoot: repo, BaseCommit: base}
	r, err := AssessWorktree(context.Background(), wt, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Level != RiskHigh || !slices.Equal(reasonRules(r), []string{RuleSensitiveDeps}) || !slices.Equal(r.Reasons[0].Paths, []string{"vendor/lib"}) {
		t.Fatalf("서브모듈 추가 = 높음(의존성): %+v", r)
	}

	if _, err := AssessWorktree(context.Background(), state.Worktree{Path: dir, BaseCommit: base}, nil); err == nil {
		t.Fatal("기록된 메인 저장소가 없으면 오류여야 함")
	}
	other, _, otherBase, _ := linkedWorktree(t)
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AssessWorktree(context.Background(), state.Worktree{Path: dir, RepoRoot: repo, BaseCommit: otherBase}, nil); err == nil {
		t.Fatal(".git이 다른 저장소를 가리키면 오류여야 함")
	}
}
