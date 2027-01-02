package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/review"
	"github.com/nowgnas/steward/internal/state"
)

// riskEnv는 저장소와 steward worktree(slug job)를 만들고 worktree 경로와 기록을 돌려준다.
func riskEnv(t *testing.T) (string, state.Worktree) {
	t.Helper()
	wtPath, _ := workerEnv(t)
	list, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorktrees()
	if err != nil || len(list) != 1 {
		t.Fatalf("worktree 기록: %v %v", list, err)
	}
	return wtPath, list[0]
}

// writeFiles는 worktree에 파일을 쓰고, commit이 참이면 커밋한다.
func writeFiles(t *testing.T, dir string, commit bool, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if !commit {
		return
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "change"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func riskJSON(t *testing.T, out string) reviewRiskOutput {
	t.Helper()
	var r reviewRiskOutput
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("JSON: %v %q", err, out)
	}
	return r
}

func riskRules(r review.Risk) []string {
	var out []string
	for _, reason := range r.Reasons {
		out = append(out, reason.Rule)
	}
	return out
}

func TestReviewRiskSmallChangeWithTestsIsLow(t *testing.T) {
	wtPath, _ := riskEnv(t)
	writeFiles(t, wtPath, true, map[string]string{"calc/add.go": "package calc\n"})
	writeFiles(t, wtPath, false, map[string]string{"calc/add_test.go": "package calc\n"})

	code, out, stderr := runAt(fixedNow, "review", "risk", "job")
	if code != exitOK || !strings.HasPrefix(out, "변경 위험도: 낮음 (점수 0) · job\n") || !strings.Contains(out, "변경: 파일 2개(테스트 1개) +2 -0") ||
		!strings.Contains(out, "근거: 없음(작은 변경)") || !strings.Contains(out, "자동으로 머지하거나 막지 않습니다") ||
		strings.Contains(out, "리뷰 관점") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, _ = runAt(fixedNow, "review", "risk", "--slug", "job", "--json")
	r := riskJSON(t, out)
	if code != exitOK || r.Version != 1 || r.Slug != "job" || r.Level != review.RiskLow || r.Files != 2 || r.Lines != 2 || !r.TestsChanged || len(r.Reasons) != 0 {
		t.Fatalf("code=%d json=%+v", code, r)
	}
	if !strings.Contains(out, `"reasons":[]`) {
		t.Fatalf("근거가 없어도 빈 배열이어야 함: %s", out)
	}
}

func TestReviewRiskSensitivePathsAreHigh(t *testing.T) {
	wtPath, _ := riskEnv(t)
	const content = "SECRET-LOOKING-CONTENT"
	writeFiles(t, wtPath, true, map[string]string{
		".github/workflows/ci.yml": content + "\n",
		"internal/hook/guard.go":   "package hook\n",
	})
	writeFiles(t, wtPath, false, map[string]string{"go.mod": "module x\n"})

	code, out, stderr := runAt(fixedNow, "review", "risk", "job")
	if code != exitOK || !strings.HasPrefix(out, "변경 위험도: 높음 (점수 17) · job\n") ||
		!strings.Contains(out, "  - hook +5: internal/hook/guard.go\n") ||
		!strings.Contains(out, "  - CI·인프라 +5: .github/workflows/ci.yml\n") ||
		!strings.Contains(out, "  - 의존성 파일 +5: go.mod\n") ||
		!strings.Contains(out, "  - 테스트 변경 없음 +2: 코드 파일 1개\n") ||
		!strings.Contains(out, "리뷰 관점: 보안(hook), 설계와 호환성(CI·인프라·의존성 파일), 테스트\n") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, _ = runAt(fixedNow, "review", "risk", "job", "--json")
	r := riskJSON(t, out)
	want := []string{review.RuleSensitiveHook, review.RuleSensitiveCI, review.RuleSensitiveDeps, review.RuleNoTestChanges}
	if code != exitOK || r.Level != review.RiskHigh || r.Score != 17 || !slices.Equal(riskRules(r.Risk), want) {
		t.Fatalf("code=%d json=%+v", code, r)
	}
	if strings.Contains(out, content) {
		t.Fatalf("JSON에 파일 내용이 들어감: %s", out)
	}
	var keys []string
	for _, f := range r.Focus {
		keys = append(keys, f.Key)
	}
	if !slices.Equal(keys, []string{review.FocusSecurity, review.FocusDesign, review.FocusTests}) {
		t.Fatalf("JSON focus = %+v", r.Focus)
	}
}

func TestReviewRiskRepoSensitivePathsConfig(t *testing.T) {
	wtPath, rec := riskEnv(t)
	writeFiles(t, wtPath, true, map[string]string{"ops/prod/values.yaml": "a: 1\n", "docs/x.md": "x\n"})
	if code, out, _ := runAt(fixedNow, "review", "risk", "job", "--json"); code != exitOK || riskJSON(t, out).Level != review.RiskLow {
		t.Fatalf("설정 전에는 낮음: %d %s", code, out)
	}
	cfg, _ := json.Marshal(map[string]any{"reviewSensitivePathsByRepo": []map[string]any{
		{"repo": rec.RepoRoot, "paths": []string{"ops/**"}},
		{"repo": "/not/this/*", "paths": []string{"*.md"}},
	}})
	if err := os.WriteFile(os.Getenv("STEWARD_CONFIG"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runAt(fixedNow, "review", "risk", "job", "--json")
	r := riskJSON(t, out)
	if code != exitOK || r.Level != review.RiskHigh || !slices.Equal(riskRules(r.Risk), []string{review.RuleSensitiveRepo}) ||
		!slices.Equal(r.Reasons[0].Paths, []string{"ops/prod/values.yaml"}) || !slices.Equal(r.Reasons[0].Patterns, []string{"ops/**"}) {
		t.Fatalf("code=%d json=%+v stderr=%q", code, r, stderr)
	}
	if code, out, _ := runAt(fixedNow, "review", "risk", "job"); code != exitOK || !strings.Contains(out, "저장소 설정 민감 경로 +5: ops/prod/values.yaml (설정 패턴: ops/**)") {
		t.Fatalf("사람용 출력: %d %q", code, out)
	}
	bad, _ := json.Marshal(map[string]any{"reviewSensitivePathsByRepo": []map[string]any{{"repo": rec.RepoRoot, "paths": []string{"ops/[x"}}}})
	if err := os.WriteFile(os.Getenv("STEWARD_CONFIG"), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runAt(fixedNow, "review", "risk", "job"); code != exitError || !strings.Contains(stderr, "reviewSensitivePathsByRepo[0].paths") {
		t.Fatalf("잘못된 패턴은 설정 오류: %d %q", code, stderr)
	}
}

func TestReviewRiskIsReadOnly(t *testing.T) {
	wtPath, _ := riskEnv(t)
	writeFiles(t, wtPath, false, map[string]string{"a.go": "package a\n"})
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	snapshot := func() map[string]time.Time {
		m := map[string]time.Time{}
		_ = filepath.WalkDir(stateDir, func(p string, d fs.DirEntry, err error) error {
			if err == nil {
				if info, err := d.Info(); err == nil {
					m[p] = info.ModTime()
				}
			}
			return nil
		})
		return m
	}
	before := snapshot()
	if code, _, stderr := runAt(fixedNow, "review", "risk", "job"); code != exitOK {
		t.Fatalf("code=%d %s", code, stderr)
	}
	after := snapshot()
	if len(before) != len(after) {
		t.Fatalf("상태 폴더가 바뀜: %v → %v", before, after)
	}
	for p, m := range before {
		if !after[p].Equal(m) {
			t.Fatalf("상태 파일이 바뀜: %s", p)
		}
	}
}

func TestReviewRiskErrors(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{
		{"review", "risk"},
		{"review", "risk", "Bad_Slug"},
		{"review", "risk", "a", "b"},
		{"review", "risk", "a", "--slug", "b"},
		{"review", "risk", "--bogus"},
	} {
		if code, _, _ := runAt(fixedNow, args...); code != exitUsage {
			t.Errorf("%v: code=%d, want 2", args, code)
		}
	}
	if code, _, stderr := runAt(fixedNow, "review", "risk", "nope"); code != exitError || !strings.Contains(stderr, "worktree 기록이 없습니다") {
		t.Fatalf("기록 없음: %d %q", code, stderr)
	}
	if code, _, _ := runAt(fixedNow, "review", "risk", "job", "--slug", "job", "--json"); code != exitError {
		t.Fatalf("같은 slug를 두 번 적는 것은 허용(기록 없어 실행 오류): %d", code)
	}
}

func TestReviewRiskUnreadableChangesFails(t *testing.T) {
	wtPath, _ := riskEnv(t)
	if err := os.RemoveAll(wtPath); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runAt(fixedNow, "review", "risk", "job"); code != exitError || !strings.Contains(stderr, "위험도를 계산할 수 없습니다") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

// 오류(git stderr·경로 포함)와 설정 패턴의 제어 문자는 출력 전에 지운다.
func TestReviewRiskOutputStripsControl(t *testing.T) {
	if got := riskErrorText(errors.New("읽지 못함: \x1b]0;x\x07git\nfatal:\tbad \u009bpath")); got != "읽지 못함: ]0;xgit fatal: bad path" {
		t.Fatalf("riskErrorText = %q", got)
	}
	got := riskReasonDetail(review.RiskReason{Rule: review.RuleSensitiveRepo, Count: 1, Paths: []string{"a\x1b[2Jb"}, Patterns: []string{"x\x1b[31m*"}})
	if strings.ContainsAny(got, "\x1b") || got != ": a[2Jb (설정 패턴: x[31m*)" {
		t.Fatalf("riskReasonDetail = %q", got)
	}
}

func TestReviewFormatShowsRisk(t *testing.T) {
	wtPath, _ := riskEnv(t)
	writeFiles(t, wtPath, false, map[string]string{"go.mod": "module x\n", ".github/ci.yml": "x\n"})
	in := "### 꼭 고칠 것\n- 없음\n### 개선할 것\n- 없음\n"
	want := "\n## 변경 위험도\n\n- 높음 (점수 10): CI·인프라 1개, 의존성 파일 1개 (자세히: steward review risk job)\n"
	code, out, stderr := runStdinAt(fixedNow, in, "review", "format", "--slug", "job")
	if code != exitOK || !strings.HasPrefix(out, "## 꼭 고칠 것") || !strings.HasSuffix(out, want) {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
	}
	note, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes", "job-review.md"))
	if err != nil || !strings.HasSuffix(string(note), want) {
		t.Fatalf("메모 = %q err=%v", note, err)
	}
	code, out, _ = runStdinAt(fixedNow, in, "review", "format", "--slug", "job", "--json")
	var res struct {
		Risk *review.Risk `json:"risk"`
	}
	if err := json.Unmarshal([]byte(out), &res); code != exitOK || err != nil || res.Risk == nil || res.Risk.Level != review.RiskHigh || res.Risk.Score != 10 {
		t.Fatalf("code=%d out=%s err=%v", code, out, err)
	}
	// --slug 없이는 위험도를 붙이지 않는다(기존 출력 그대로).
	if code, out, _ := runStdinAt(fixedNow, in, "review", "format", "--json"); code != exitOK || strings.Contains(out, "risk") {
		t.Fatalf("--slug 없음: %d %s", code, out)
	}
}

// review format --slug --json 출력(risk·riskError 포함)을 다시 review format에 넣어도 같은 결과여야 한다.
func TestReviewFormatSlugJSONRoundTrip(t *testing.T) {
	wtPath, _ := riskEnv(t)
	writeFiles(t, wtPath, false, map[string]string{"go.mod": "module x\n"})
	in := "## 꼭 고칠 것\n- 하나\n## 개선할 것\n- 둘\n"
	_, plain, _ := runStdinAt(fixedNow, in, "review", "format", "--json")
	for _, slug := range []string{"job", "missing"} {
		code, out, stderr := runStdinAt(fixedNow, in, "review", "format", "--slug", slug, "--json")
		if code != exitOK || (!strings.Contains(out, `"risk":`) && !strings.Contains(out, `"riskError":`)) {
			t.Fatalf("%s: code=%d out=%s stderr=%s", slug, code, out, stderr)
		}
		code, again, stderr := runStdinAt(fixedNow, out, "review", "format", "--json")
		if code != exitOK || again != plain {
			t.Fatalf("%s 왕복: code=%d out=%q want %q stderr=%s", slug, code, again, plain, stderr)
		}
	}
}

func TestReviewFormatRiskUnknownStillSaves(t *testing.T) {
	isolate(t)
	in := "### 꼭 고칠 것\n- 없음\n### 개선할 것\n- 없음\n"
	code, out, stderr := runStdinAt(fixedNow, in, "review", "format", "--slug", "job")
	if code != exitOK || !strings.Contains(out, "## 변경 위험도\n\n- 확인 못 함: slug job의 worktree 기록이 없습니다") || !strings.Contains(stderr, "저장했습니다") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, _ = runStdinAt(fixedNow, in, "review", "format", "--slug", "job", "--json")
	if code != exitOK || !strings.Contains(out, `"riskError":"slug job의 worktree 기록이 없습니다`) || strings.Contains(out, `"risk":`) {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestStatusShowsRiskForHumanReview(t *testing.T) {
	wtPath, rec := riskEnv(t)
	writeFiles(t, wtPath, false, map[string]string{"ops/run.txt": "x\n"})
	cfg, _ := json.Marshal(map[string]any{"reviewSensitivePathsByRepo": []map[string]any{{"repo": rec.RepoRoot, "paths": []string{"ops/**"}}}})
	if err := os.WriteFile(os.Getenv("STEWARD_CONFIG"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"worker", "add", "job", "--cli", "claude", "--worktree", wtPath},
		{"worker", "update", "job", "--status", "review"},
	} {
		if code, _, stderr := runAt(fixedNow, args...); code != exitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
	}
	code, out, stderr := runAt(fixedNow, "status", "--json", "--repo", wtPath)
	if code != exitOK {
		t.Fatalf("status: %d %s", code, stderr)
	}
	var snap struct {
		Attention []struct {
			Kind, Slug, Risk, RiskReason string
		} `json:"attention"`
	}
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range snap.Attention {
		if a.Kind == "review" && a.Slug == "job" {
			found = true
			if a.Risk != "high" || a.RiskReason != "high (score 5): repo sensitive paths 1" {
				t.Fatalf("attention = %+v", a)
			}
		}
	}
	if !found {
		t.Fatalf("사람 리뷰 대기 항목 없음: %s", out)
	}
	if code, out, _ := runAt(fixedNow, "status", "--no-color", "--width", "120", "--repo", wtPath); code != exitOK || !strings.Contains(out, "risk high (score 5): repo sensitive paths 1") {
		t.Fatalf("status 화면: %d\n%s", code, out)
	}
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// 기준 커밋 대비 서브모듈 포인터만 바꾼 worktree는 다른 파일 변경이 없어도 높음(의존성 파일)이다.
func TestReviewRiskSubmodulePointerIsHigh(t *testing.T) {
	isolate(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	sub, repo := filepath.Join(root, "sub"), filepath.Join(root, "repo")
	gitIn(t, root, "init", "-q", "-b", "main", sub)
	gitIn(t, sub, "commit", "-q", "--allow-empty", "-m", "one")
	first := gitIn(t, sub, "rev-parse", "HEAD")
	gitIn(t, sub, "commit", "-q", "--allow-empty", "-m", "two")
	second := gitIn(t, sub, "rev-parse", "HEAD")
	gitIn(t, root, "init", "-q", "-b", "main", repo)
	gitIn(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+first+",vendor/lib")
	gitIn(t, repo, "commit", "-q", "-m", "submodule")
	code, out, stderr := runApp("", "wt", "create", "job", "--repo", repo, "--json")
	if code != exitOK {
		t.Fatalf("wt create: %d %s", code, stderr)
	}
	var res struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runAt(fixedNow, "review", "risk", "job", "--json"); code != exitOK || riskJSON(t, out).Level != review.RiskLow {
		t.Fatalf("새 worktree = 낮음: %d %s", code, out)
	}
	gitIn(t, res.Path, "update-index", "--cacheinfo", "160000,"+second+",vendor/lib")
	gitIn(t, res.Path, "commit", "-q", "-m", "bump")

	code, out, stderr = runAt(fixedNow, "review", "risk", "job", "--json")
	r := riskJSON(t, out)
	if code != exitOK || r.Level != review.RiskHigh || !slices.Equal(riskRules(r.Risk), []string{review.RuleSensitiveDeps}) ||
		!slices.Equal(r.Reasons[0].Paths, []string{"vendor/lib"}) {
		t.Fatalf("서브모듈 포인터 변경: code=%d out=%s stderr=%s", code, out, stderr)
	}
	if code, out, _ := runAt(fixedNow, "review", "risk", "job"); code != exitOK || !strings.Contains(out, "의존성 파일 +5: vendor/lib") {
		t.Fatalf("사람용 출력: %d %s", code, out)
	}
}

// worktree의 .git 파일을 다른 저장소나 같은 저장소의 다른 worktree gitdir로 바꾸면 위험도를 내지 않는다:
// review risk는 실행 오류, review format은 "확인 못 함"이다.
func TestReviewRiskRejectsTamperedGitDir(t *testing.T) {
	wtPath, rec := riskEnv(t)
	dotGit := filepath.Join(wtPath, ".git")
	orig, err := os.ReadFile(dotGit)
	if err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runAt(fixedNow, "review", "risk", "job"); code != exitOK {
		t.Fatalf("steward wt create로 만든 worktree는 통과: %d %s", code, stderr)
	}

	other := filepath.Join(t.TempDir(), "other")
	gitIn(t, filepath.Dir(other), "init", "-q", "-b", "main", other)
	otherWt := filepath.Join(t.TempDir(), "other-wt")
	gitIn(t, rec.RepoRoot, "worktree", "add", "-q", "-b", "steward/other", otherWt)
	otherDotGit, err := os.ReadFile(filepath.Join(otherWt, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"다른 저장소":      "gitdir: " + filepath.Join(other, ".git") + "\n",
		"다른 worktree": string(otherDotGit),
	} {
		if err := os.WriteFile(dotGit, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if code, out, stderr := runAt(fixedNow, "review", "risk", "job"); code != exitError || !strings.Contains(stderr, "위험도를 계산할 수 없습니다") {
			t.Errorf("%s: code=%d out=%q stderr=%q", name, code, out, stderr)
		}
		in := "## 꼭 고칠 것\n- 없음\n## 개선할 것\n- 없음\n"
		if code, out, _ := runStdinAt(fixedNow, in, "review", "format", "--slug", "job"); code != exitOK || !strings.Contains(out, "- 확인 못 함: ") {
			t.Errorf("%s: review format: code=%d out=%q", name, code, out)
		}
	}
	if err := os.WriteFile(dotGit, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runAt(fixedNow, "review", "risk", "job"); code != exitOK {
		t.Fatalf("되돌린 뒤: %d %s", code, stderr)
	}
}

// 같은 slug의 worktree 기록이 여럿이면 워커 기록의 worktree 경로로 고르고, 그래도 정해지지 않으면 없는 플래그를
// 안내하지 않고 기록이 여러 개라고 알린다.
func TestReviewRiskDuplicateSlugRecords(t *testing.T) {
	wtPath, rec := riskEnv(t)
	writeFiles(t, wtPath, false, map[string]string{"go.mod": "module x\n"})
	st := state.Open(os.Getenv("STEWARD_STATE_DIR"))
	dup := rec
	dup.RepoRoot, dup.Path = filepath.Join(t.TempDir(), "elsewhere"), filepath.Join(t.TempDir(), "elsewhere-wt")
	if err := st.PutWorktree(dup); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runAt(fixedNow, "review", "risk", "job")
	if code != exitError || !strings.Contains(stderr, "같은 slug(job)의 worktree 기록이 여러 개") || strings.Contains(stderr, "--worktree") {
		t.Fatalf("여러 기록: code=%d stderr=%q", code, stderr)
	}
	in := "## 꼭 고칠 것\n- 없음\n## 개선할 것\n- 없음\n"
	if code, out, _ := runStdinAt(fixedNow, in, "review", "format", "--slug", "job"); code != exitOK || !strings.Contains(out, "확인 못 함: 같은 slug(job)의 worktree 기록이 여러 개") {
		t.Fatalf("review format 여러 기록: code=%d out=%q", code, out)
	}
	err := st.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{{Slug: "job", CLI: "claude", Status: "review", Worktree: wtPath, CreatedAt: fixedNow, UpdatedAt: fixedNow}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runAt(fixedNow, "review", "risk", "job", "--json")
	if code != exitOK || riskJSON(t, out).Level != review.RiskHigh {
		t.Fatalf("워커 기록의 worktree로 고름: code=%d out=%s stderr=%s", code, out, stderr)
	}
}
