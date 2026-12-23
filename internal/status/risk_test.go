package status

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/review"
	"github.com/nowgnas/steward/internal/state"
)

// riskState는 상태 폴더에 사람 리뷰 대기 워커(rev: worktree 기록 있음, lost: 기록 없음)와 막힘 워커(blk)를 만든다.
// rev의 worktree(repo, mainRepo의 linked worktree)에는 기준 커밋 뒤 hook 파일 변경과 ops/ 파일 변경이 있다.
func riskState(t *testing.T) (stateDir, mainRepo, repo string) {
	t.Helper()
	gitEnv(t)
	repo = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	run("commit", "-q", "--allow-empty", "-m", "init")
	base := run("rev-parse", "HEAD")
	// 위험도 계산은 기록된 메인 저장소의 linked worktree만 받는다(steward wt create와 같은 구조).
	mainRepo = repo
	wt := filepath.Join(t.TempDir(), "rev")
	run("worktree", "add", "-q", "-b", "steward/rev", wt)
	repo = wt
	for rel, body := range map[string]string{"internal/hook/guard.go": "package hook\n", "internal/hook/guard_test.go": "package hook\n", "ops/run.txt": "x\n"} {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stateDir = t.TempDir()
	st := state.Open(stateDir)
	if err := st.PutWorktree(state.Worktree{Slug: "rev", Branch: "steward/rev", Path: repo, RepoRoot: mainRepo, Base: "main", BaseCommit: base}); err != nil {
		t.Fatal(err)
	}
	err := st.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		return []state.Worker{
			{Slug: "rev", CLI: "claude", Status: "review", Worktree: repo, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)},
			{Slug: "lost", CLI: "claude", Status: "review", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)},
			{Slug: "blk", CLI: "codex", Status: "blocked", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return stateDir, mainRepo, repo
}

func attentionFor(t *testing.T, s Snapshot, kind, slug string) Attention {
	t.Helper()
	for _, a := range s.Attention {
		if a.Kind == kind && a.Slug == slug {
			return a
		}
	}
	t.Fatalf("Attention %s/%s 없음: %+v", kind, slug, s.Attention)
	return Attention{}
}

func TestStatusReviewAttentionShowsRisk(t *testing.T) {
	stateDir, _, _ := riskState(t)
	snap := Collect(context.Background(), baseInput(stateDir, t.TempDir()))
	rev := attentionFor(t, snap, AttentionReview, "rev")
	if rev.Risk != "high" || rev.RiskReason != "high (score 5): hook 2" {
		t.Fatalf("rev = %+v", rev)
	}
	lost := attentionFor(t, snap, AttentionReview, "lost")
	if lost.Risk != RiskUnknown || lost.RiskReason != "no worktree record" {
		t.Fatalf("lost = %+v", lost)
	}
	if blk := attentionFor(t, snap, AttentionBlocked, "blk"); blk.Risk != "" || blk.RiskReason != "" {
		t.Fatalf("사람 리뷰 대기가 아닌 항목에는 붙이지 않음: %+v", blk)
	}
	if len(snap.Errors) != 0 {
		t.Fatalf("위험도 실패는 status 오류가 아님: %v", snap.Errors)
	}

	data, _ := json.Marshal(snap.Attention)
	if !strings.Contains(string(data), `"risk":"high","riskReason":"high (score 5): hook 2"`) {
		t.Fatalf("JSON = %s", data)
	}
	var raw []map[string]any
	_ = json.Unmarshal(data, &raw)
	for _, a := range raw {
		if a["kind"] == AttentionBlocked {
			if _, ok := a["risk"]; ok {
				t.Fatalf("risk는 omitempty여야 함: %v", a)
			}
		}
	}

	var b bytes.Buffer
	if err := Render(&b, snap, RenderOptions{Width: 120}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "risk high (score 5): hook 2") || !strings.Contains(out, "risk unknown (no worktree record)") {
		t.Fatalf("화면에 위험도 줄이 없음:\n%s", out)
	}
}

func TestStatusRiskUsesRepoPatterns(t *testing.T) {
	stateDir, repo, _ := riskState(t)
	in := baseInput(stateDir, t.TempDir())
	in.RiskPatterns = func(r string) []string {
		if r == repo {
			return []string{"ops/**"}
		}
		return nil
	}
	rev := attentionFor(t, Collect(context.Background(), in), AttentionReview, "rev")
	if rev.Risk != "high" || rev.RiskReason != "high (score 10): hook 2, repo sensitive paths 1" {
		t.Fatalf("rev = %+v", rev)
	}
}

func TestStatusRiskTimeoutIsUnknown(t *testing.T) {
	stateDir, _, _ := riskState(t)
	old := riskStatusTimeout
	riskStatusTimeout = time.Nanosecond
	t.Cleanup(func() { riskStatusTimeout = old })
	in := baseInput(stateDir, t.TempDir())
	in.RiskCache = NewRiskCache()
	snap := Collect(context.Background(), in)
	rev := attentionFor(t, snap, AttentionReview, "rev")
	if rev.Risk != RiskUnknown || rev.RiskReason != "timed out reading changes" || len(snap.Errors) != 0 {
		t.Fatalf("rev = %+v errors=%v", rev, snap.Errors)
	}
	if len(in.RiskCache.entries) != 0 {
		t.Fatalf("시간 초과는 캐시하지 않음: %v", in.RiskCache.entries)
	}
}

func TestStatusRiskCacheReusesResult(t *testing.T) {
	stateDir, _, repo := riskState(t)
	in := baseInput(stateDir, t.TempDir())
	in.RiskCache = NewRiskCache()
	if rev := attentionFor(t, Collect(context.Background(), in), AttentionReview, "rev"); rev.Risk != "high" {
		t.Fatalf("rev = %+v", rev)
	}
	// 캐시 안에서는 worktree가 사라져도 다시 읽지 않는다.
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	if rev := attentionFor(t, Collect(context.Background(), in), AttentionReview, "rev"); rev.Risk != "high" {
		t.Fatalf("캐시 사용: %+v", rev)
	}
	if rev := attentionFor(t, Collect(context.Background(), baseInput(stateDir, t.TempDir())), AttentionReview, "rev"); rev.Risk != RiskUnknown || rev.RiskReason != "could not read changes" {
		t.Fatalf("캐시 없이 다시 읽으면 unknown: %+v", rev)
	}
}

// 리뷰 대기 워커가 많아도 위험도 계산은 maxRiskWorkers개까지만 동시에 돈다.
func TestStatusRiskLimitsConcurrency(t *testing.T) {
	stateDir := t.TempDir()
	st := state.Open(stateDir)
	var workers []state.Worker
	for i := range 12 {
		slug := fmt.Sprintf("w%02d", i)
		path := filepath.Join(stateDir, "wt", slug)
		if err := st.PutWorktree(state.Worktree{Slug: slug, Branch: "steward/" + slug, Path: path, RepoRoot: path, Base: "main", BaseCommit: "abc"}); err != nil {
			t.Fatal(err)
		}
		workers = append(workers, state.Worker{Slug: slug, CLI: "claude", Status: "review", Worktree: path, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute)})
	}
	if err := st.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) { return workers, nil }); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	running, peak, calls := 0, 0, 0
	old := assessWorktree
	assessWorktree = func(context.Context, state.Worktree, []string) (review.Risk, error) {
		mu.Lock()
		running++
		calls++
		peak = max(peak, running)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return review.Risk{Level: review.RiskLow}, nil
	}
	t.Cleanup(func() { assessWorktree = old })
	snap := Collect(context.Background(), baseInput(stateDir, t.TempDir()))
	if calls != 12 || peak > maxRiskWorkers || peak < 2 {
		t.Fatalf("calls=%d peak=%d (상한 %d)", calls, peak, maxRiskWorkers)
	}
	if a := attentionFor(t, snap, AttentionReview, "w11"); a.Risk != review.RiskLow {
		t.Fatalf("w11 = %+v", a)
	}
}

// worktree의 .git 파일을 다른 저장소로 바꾸면 위험도를 계산하지 않고 unknown이다.
func TestStatusRiskTamperedGitDirIsUnknown(t *testing.T) {
	stateDir, _, repo := riskState(t)
	other := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", other).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rev := attentionFor(t, Collect(context.Background(), baseInput(stateDir, t.TempDir())), AttentionReview, "rev")
	if rev.Risk != RiskUnknown || rev.RiskReason != "could not read changes" {
		t.Fatalf("rev = %+v", rev)
	}
}
