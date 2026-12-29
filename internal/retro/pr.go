package retro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/repoid"
)

// PR 생성 결과 상태.
const (
	PRCreated        = "created"
	PRSkippedBranch  = "skipped_branch"   // 원격에 같은 브랜치가 이미 있음
	PRSkippedOpen    = "skipped_open_pr"  // 열린 retro PR이 이미 있음
	PRSkippedExists  = "skipped_exists"   // 기본 브랜치에 같은 날짜 문서가 이미 있음
	PRSkippedMinimum = "skipped_mincount" // 신호 수가 minCount 미만
)

// PRRequest는 개선안 PR 하나를 만드는 데 필요한 값이다. Toplevel·Repo는 CheckPolicy가 확인한 값이어야 한다.
type PRRequest struct {
	Toplevel string
	Repo     string // 정규화 식별자(host/owner/repo)
	Day      time.Time
	Document string
	Title    string
	Body     string
	// TempDir는 임시 worktree를 만들 상위 폴더다(빈 값이면 os.TempDir).
	TempDir string
}

// PRResult는 PR 생성 결과다. 로컬 경로는 담지 않는다.
type PRResult struct {
	Status string `json:"status"`
	Branch string `json:"branch"`
	File   string `json:"file"`
	Base   string `json:"base,omitempty"`
	URL    string `json:"url,omitempty"`
}

// CreatePR는 격리된 임시 worktree에서 개선안 문서 1개만 커밋해 검증된 origin에 올리고 Draft PR을 연다.
// 원격 브랜치나 열린 retro PR이 있으면 아무것도 만들지 않고 건너뛴다(멱등). 머지는 하지 않는다.
func CreatePR(ctx context.Context, run Runner, req PRRequest) (res PRResult, err error) {
	res = PRResult{Branch: Branch(req.Day), File: DocPath(req.Day)}
	if req.Toplevel == "" || !repoid.ValidID(req.Repo) {
		return res, errors.New("검증된 대상 저장소가 없습니다")
	}
	git := func(dir string, args ...string) (string, error) { return run.Run(ctx, dir, "git", args...) }
	ghRepo := repoid.GitHubRepo(req.Repo)

	if err := verifyOrigin(git, req.Toplevel, req.Repo); err != nil {
		return res, err
	}
	out, err := git(req.Toplevel, "ls-remote", "--heads", "origin", "refs/heads/"+res.Branch)
	if err != nil {
		return res, fmt.Errorf("원격 브랜치를 확인하지 못했습니다: %w", err)
	}
	if strings.TrimSpace(out) != "" {
		res.Status = PRSkippedBranch
		return res, nil
	}
	out, err = run.Run(ctx, req.Toplevel, "gh", "pr", "list", "--repo", ghRepo, "--state", "open", "--json", "headRefName", "--limit", "100")
	if err != nil {
		return res, fmt.Errorf("열린 PR을 확인하지 못했습니다: %w", err)
	}
	var open []struct {
		HeadRefName string `json:"headRefName"`
	}
	if err := json.Unmarshal([]byte(out), &open); err != nil {
		return res, errors.New("열린 PR 목록을 해석하지 못했습니다")
	}
	for _, pr := range open {
		if strings.HasPrefix(pr.HeadRefName, "retro/") {
			res.Status = PRSkippedOpen
			return res, nil
		}
	}
	base, err := defaultBranch(git, req.Toplevel)
	if err != nil {
		return res, err
	}
	res.Base = base
	if _, err := git(req.Toplevel, "fetch", "--no-tags", "--no-recurse-submodules", "origin", "+refs/heads/"+base+":refs/remotes/origin/"+base); err != nil {
		return res, fmt.Errorf("기본 브랜치를 받지 못했습니다: %w", err)
	}

	tmp, err := os.MkdirTemp(req.TempDir, "steward-retro-")
	if err != nil {
		return res, fmt.Errorf("임시 폴더를 만들지 못했습니다: %w", err)
	}
	wt := filepath.Join(tmp, "wt")
	if _, err := git(req.Toplevel, "worktree", "add", "--detach", wt, "refs/remotes/origin/"+base); err != nil {
		os.RemoveAll(tmp)
		return res, fmt.Errorf("임시 worktree를 만들지 못했습니다: %w", err)
	}
	defer func() {
		_, rmErr := git(req.Toplevel, "worktree", "remove", "--force", wt)
		os.RemoveAll(tmp)
		if rmErr != nil {
			_, _ = git(req.Toplevel, "worktree", "prune")
		}
	}()

	target := filepath.Join(wt, filepath.FromSlash(res.File))
	if _, err := os.Lstat(target); err == nil {
		res.Status = PRSkippedExists
		return res, nil
	}
	if err := expectStatus(git, wt, nil); err != nil {
		return res, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return res, fmt.Errorf("문서 폴더를 만들지 못했습니다: %w", err)
	}
	if err := os.WriteFile(target, []byte(req.Document), 0o644); err != nil {
		return res, fmt.Errorf("개선안 문서를 쓰지 못했습니다: %w", err)
	}
	if err := expectStatus(git, wt, []string{"?? " + res.File}); err != nil {
		return res, err
	}
	if _, err := git(wt, "add", "--", res.File); err != nil {
		return res, fmt.Errorf("개선안 문서를 스테이지하지 못했습니다: %w", err)
	}
	if err := expectStatus(git, wt, []string{"A  " + res.File}); err != nil {
		return res, err
	}
	if _, err := git(wt, "commit", "-q", "-m", CommitMessage(req.Day)); err != nil {
		return res, fmt.Errorf("커밋하지 못했습니다: %w", err)
	}
	if err := expectStatus(git, wt, nil); err != nil {
		return res, err
	}
	// push 직전에 origin을 다시 확인한다(검사와 push 사이에 바뀌었으면 올리지 않음).
	if err := verifyOrigin(git, wt, req.Repo); err != nil {
		return res, err
	}
	if _, err := git(wt, "push", "origin", "HEAD:refs/heads/"+res.Branch); err != nil {
		return res, fmt.Errorf("브랜치를 올리지 못했습니다: %w", err)
	}
	out, err = run.Run(ctx, wt, "gh", "pr", "create", "--draft", "--repo", ghRepo, "--base", base, "--head", res.Branch,
		"--title", req.Title, "--body", req.Body)
	if err != nil {
		return res, fmt.Errorf("Draft PR을 만들지 못했습니다(브랜치 %s는 올라가 있음): %w", res.Branch, err)
	}
	res.Status = PRCreated
	res.URL = lastLine(out)
	return res, nil
}

func verifyOrigin(git func(string, ...string) (string, error), dir, want string) error {
	url, err := git(dir, "config", "--get", "remote.origin.url")
	if err != nil || repoid.NormalizeRemoteURL(url) != want {
		return errors.New("origin이 검증한 대상 저장소와 다릅니다")
	}
	return nil
}

// defaultBranch는 origin의 HEAD가 가리키는 브랜치다(`git ls-remote --symref origin HEAD`).
func defaultBranch(git func(string, ...string) (string, error), dir string) (string, error) {
	out, err := git(dir, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", fmt.Errorf("기본 브랜치를 확인하지 못했습니다: %w", err)
	}
	for _, line := range strings.Split(out, "\n") {
		ref, ok := strings.CutPrefix(line, "ref: refs/heads/")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(ref, "\t")
		if name = strings.TrimSpace(name); name != "" && !strings.HasPrefix(name, "-") {
			return name, nil
		}
	}
	return "", errors.New("origin의 기본 브랜치를 알 수 없습니다")
}

// expectStatus는 worktree의 `git status --porcelain` 줄이 want와 정확히 같은지 본다(무시 파일 제외 전부).
func expectStatus(git func(string, ...string) (string, error), dir string, want []string) error {
	out, err := git(dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return fmt.Errorf("worktree 상태를 확인하지 못했습니다: %w", err)
	}
	var got []string
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			got = append(got, strings.TrimRight(line, "\r"))
		}
	}
	if len(got) != len(want) {
		return fmt.Errorf("임시 worktree에 예상 밖 변경이 있어 중단합니다(예상 %d건, 실제 %d건)", len(want), len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			return errors.New("임시 worktree에 예상 밖 변경이 있어 중단합니다")
		}
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
