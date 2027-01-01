package retro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/repoid"
)

// PR 생성 결과 상태.
const (
	PRCreated        = "created"
	PRRecovered      = "recovered"        // 원격 브랜치는 있는데 PR이 없어(push 뒤 PR 생성 실패) PR만 다시 만듦
	PRSkippedBranch  = "skipped_branch"   // 원격에 같은 브랜치가 있는데 내용이 이번 개선안 문서 1건이 아님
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

type gitFunc func(dir string, args ...string) (string, error)

// CreatePR는 격리된 임시 worktree에서 개선안 문서 1개만 커밋해 검증된 origin에 올리고 Draft PR을 연다.
// 열린 retro PR이나 기본 브랜치의 같은 날짜 문서가 있으면 아무것도 만들지 않는다(멱등). 원격 브랜치가 이미 있고
// 그 내용이 기본 브랜치 계보 위의 같은 개선안 문서 커밋 1개뿐이면(그 뒤 기본 브랜치가 전진해도 됨)(앞선 실행이 push 뒤 PR 생성에 실패한 경우) 다시 push하지
// 않고 그 브랜치로 Draft PR만 다시 만든다. 머지는 하지 않는다.
func CreatePR(ctx context.Context, run Runner, req PRRequest) (res PRResult, err error) {
	res = PRResult{Branch: Branch(req.Day), File: DocPath(req.Day)}
	if req.Toplevel == "" || !repoid.ValidID(req.Repo) || !repoid.IsGitHub(req.Repo) {
		return res, errors.New("검증된 대상 저장소가 없습니다")
	}
	git := func(dir string, args ...string) (string, error) { return run.Run(ctx, dir, "git", args...) }
	remote := remoteGit(ctx, run, req.Repo)
	ghRepo := repoid.GitHubRepo(req.Repo)

	if err := verifyOrigin(ctx, run, req.Toplevel, req.Repo); err != nil {
		return res, err
	}
	if url, open, err := openRetroPR(ctx, run, req.Toplevel, ghRepo, res.Branch, isDocBranch); err != nil {
		return res, err
	} else if open {
		res.Status, res.URL = PRSkippedOpen, url
		return res, nil
	}
	out, err := remote(req.Toplevel, "ls-remote", "--heads", "origin", "refs/heads/"+res.Branch)
	if err != nil {
		return res, fmt.Errorf("원격 브랜치를 확인하지 못했습니다: %w", err)
	}
	branchExists := strings.TrimSpace(out) != ""
	base, err := defaultBranch(remote, req.Toplevel)
	if err != nil {
		return res, err
	}
	res.Base = base
	baseRef := "refs/remotes/origin/" + base
	if _, err := remote(req.Toplevel, "fetch", "--no-tags", "--no-recurse-submodules", "origin", "+refs/heads/"+base+":"+baseRef); err != nil {
		return res, fmt.Errorf("기본 브랜치를 받지 못했습니다: %w", err)
	}
	if branchExists {
		return recoverPR(ctx, run, req, res, baseRef, ghRepo)
	}

	tmp, err := os.MkdirTemp(req.TempDir, "steward-retro-")
	if err != nil {
		return res, fmt.Errorf("임시 폴더를 만들지 못했습니다: %w", err)
	}
	wt := filepath.Join(tmp, "wt")
	if _, err := git(req.Toplevel, "worktree", "add", "--detach", wt, baseRef); err != nil {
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

	exists, err := writeDocument(wt, res.File, req.Document, func() error { return expectStatus(git, wt, nil) })
	if err != nil {
		return res, err
	}
	if exists {
		res.Status = PRSkippedExists
		return res, nil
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
	// 최종 커밋이 기본 브랜치 위의 커밋 1개이고 바꾼 파일이 개선안 문서(일반 파일) 1건뿐인지 확인한다.
	if err := expectSingleDocCommit(git, wt, "HEAD", baseRef, res.File); err != nil {
		return res, err
	}
	// remote가 push 직전에 임시 worktree에서 origin과 저장소 범위 원격 설정을 다시 확인한다.
	if _, err := remote(wt, "push", "origin", "HEAD:refs/heads/"+res.Branch); err != nil {
		return res, fmt.Errorf("브랜치를 올리지 못했습니다: %w", err)
	}
	url, err := createDraft(ctx, run, wt, ghRepo, base, req)
	if err != nil {
		return res, fmt.Errorf("Draft PR을 만들지 못했습니다(브랜치 %s는 올라가 있음, 같은 명령을 다시 실행하면 PR만 다시 만듭니다): %w", res.Branch, err)
	}
	res.Status, res.URL = PRCreated, url
	return res, nil
}

// recoverPR는 원격에 이미 있는 retro 브랜치로 Draft PR만 다시 만든다. 기본 브랜치에 문서가 이미 있으면(머지됨)
// 건너뛰고, 브랜치 내용이 기본 브랜치 계보 위의 개선안 문서 커밋 1개가 아니거나(orphan·머지·다른 계보·일반 파일 아님 포함) 그 문서 내용이 req.Document와 다르면
// 손대지 않고 건너뛴다. push는 하지 않는다.
func recoverPR(ctx context.Context, run Runner, req PRRequest, res PRResult, baseRef, ghRepo string) (PRResult, error) {
	git := func(dir string, args ...string) (string, error) { return run.Run(ctx, dir, "git", args...) }
	if _, err := git(req.Toplevel, "cat-file", "-e", baseRef+":"+res.File); err == nil {
		res.Status = PRSkippedExists
		return res, nil
	}
	headRef := "refs/remotes/origin/" + res.Branch
	if _, err := remoteGit(ctx, run, req.Repo)(req.Toplevel, "fetch", "--no-tags", "--no-recurse-submodules", "origin", "+refs/heads/"+res.Branch+":"+headRef); err != nil {
		return res, fmt.Errorf("원격 브랜치를 받지 못했습니다: %w", err)
	}
	if err := expectSingleDocCommit(git, req.Toplevel, headRef, baseRef, res.File); errors.Is(err, errNotDocCommit) {
		res.Status = PRSkippedBranch
		return res, nil
	} else if err != nil {
		return res, err
	}
	// 파일 이름만 같고 내용이 다른 브랜치(다른 실행·사람이 올린 것)로 PR을 열지 않는다. cat-file blob은 저장된 원본 바이트다.
	doc, err := git(req.Toplevel, "cat-file", "blob", headRef+":"+res.File)
	if err != nil {
		return res, fmt.Errorf("원격 브랜치의 개선안 문서를 읽지 못했습니다: %w", err)
	}
	if doc != req.Document {
		res.Status = PRSkippedBranch
		return res, nil
	}
	url, err := createDraft(ctx, run, req.Toplevel, ghRepo, strings.TrimPrefix(baseRef, "refs/remotes/origin/"), req)
	if err != nil {
		return res, fmt.Errorf("Draft PR을 다시 만들지 못했습니다(브랜치 %s는 올라가 있음): %w", res.Branch, err)
	}
	res.Status, res.URL = PRRecovered, url
	return res, nil
}

func createDraft(ctx context.Context, run Runner, dir, ghRepo, base string, req PRRequest) (string, error) {
	out, err := run.Run(ctx, dir, "gh", "pr", "create", "--draft", "--repo", ghRepo, "--base", base, "--head", Branch(req.Day),
		"--title", req.Title, "--body", req.Body)
	if err != nil {
		return "", err
	}
	return lastLine(out), nil
}

// isDocBranch는 개선안 문서 PR 브랜치(retro/YYYY-MM-DD)인지 본다. 자동 패치 브랜치(retro/patch-)는 따로 센다.
func isDocBranch(name string) bool {
	return strings.HasPrefix(name, "retro/") && !strings.HasPrefix(name, patchBranchPrefix)
}

// openRetroPR는 열린 retro PR이 있는지 본다. 같은 날짜 브랜치는 --head로 찾고, 다른 날짜의 같은 종류 브랜치(sameKind)는
// 열린 PR 목록(최대 100건)에서 찾는다. retro PR은 늘 이 저장소의 브랜치로 열므로 fork에서 온 PR(isCrossRepository)은
// head 이름이 retro/여도 보지 않는다(남의 PR 때문에 건너뛰지 않음).
func openRetroPR(ctx context.Context, run Runner, dir, ghRepo, branch string, sameKind func(string) bool) (string, bool, error) {
	type pr struct {
		HeadRefName       string `json:"headRefName"`
		URL               string `json:"url"`
		IsCrossRepository bool   `json:"isCrossRepository"`
	}
	list := func(extra ...string) ([]pr, error) {
		args := append([]string{"pr", "list", "--repo", ghRepo, "--state", "open"}, extra...)
		out, err := run.Run(ctx, dir, "gh", append(args, "--json", "headRefName,url,isCrossRepository")...)
		if err != nil {
			return nil, fmt.Errorf("열린 PR을 확인하지 못했습니다: %w", err)
		}
		var prs []pr
		if err := json.Unmarshal([]byte(out), &prs); err != nil {
			return nil, errors.New("열린 PR 목록을 해석하지 못했습니다")
		}
		own := prs[:0]
		for _, p := range prs {
			if !p.IsCrossRepository {
				own = append(own, p)
			}
		}
		return own, nil
	}
	same, err := list("--head", branch, "--limit", "100")
	if err != nil {
		return "", false, err
	}
	if len(same) > 0 {
		return same[0].URL, true, nil
	}
	all, err := list("--limit", "100")
	if err != nil {
		return "", false, err
	}
	for _, p := range all {
		if sameKind(p.HeadRefName) {
			return p.URL, true, nil
		}
	}
	return "", false, nil
}

// writeDocument는 worktree의 file(docs/retro/YYYY-MM-DD.md)에 문서를 새로 쓴다. 부모 폴더(docs, docs/retro)와
// 대상을 한 단계씩 Lstat으로 보고 심볼릭 링크나 폴더가 아닌 것이 있으면 중단한다(worktree 밖에 쓰지 않음).
// 대상이 이미 있으면 exists=true로 쓰지 않는다. clean은 쓰기 직전 worktree 상태 검사다.
func writeDocument(wt, file, doc string, clean func() error) (exists bool, err error) {
	parts := strings.Split(file, "/")
	dir := wt
	var create []string
	for i, name := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, name)
		if len(create) > 0 {
			create = append(create, dir)
			continue
		}
		fi, err := os.Lstat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			create = append(create, dir)
		case err != nil:
			return false, fmt.Errorf("문서 폴더를 확인하지 못했습니다: %w", err)
		case fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir():
			return false, fmt.Errorf("%s가 심볼릭 링크이거나 폴더가 아니라 중단합니다", strings.Join(parts[:i+1], "/"))
		}
	}
	target := filepath.Join(wt, filepath.FromSlash(file))
	if len(create) == 0 {
		fi, err := os.Lstat(target)
		switch {
		case err == nil && fi.Mode()&fs.ModeSymlink != 0:
			return false, fmt.Errorf("%s가 심볼릭 링크라 중단합니다", file)
		case err == nil:
			return true, nil
		case !errors.Is(err, fs.ErrNotExist):
			return false, fmt.Errorf("개선안 문서를 확인하지 못했습니다: %w", err)
		}
	}
	if err := clean(); err != nil {
		return false, err
	}
	for _, d := range create {
		if err := os.Mkdir(d, 0o755); err != nil {
			return false, fmt.Errorf("문서 폴더를 만들지 못했습니다: %w", err)
		}
		if fi, err := os.Lstat(d); err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
			return false, errors.New("문서 폴더가 바뀌어 중단합니다")
		}
	}
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return false, fmt.Errorf("개선안 문서를 쓰지 못했습니다: %w", err)
	}
	if _, err := f.WriteString(doc); err != nil {
		f.Close()
		return false, fmt.Errorf("개선안 문서를 쓰지 못했습니다: %w", err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("개선안 문서를 쓰지 못했습니다: %w", err)
	}
	return false, nil
}

// errNotDocCommit은 커밋이 기본 브랜치 계보 위의 개선안 문서 커밋 1개가 아니라는 뜻이다.
var errNotDocCommit = errors.New("커밋 내용이 개선안 문서 1건이 아니라 중단합니다")

// expectSingleDocCommit은 rev가 기본 브랜치 계보 위의 개선안 문서 커밋 1개인지 본다:
// 부모가 정확히 1개이고(부모 없는 orphan·머지 커밋 제외), 그 부모가 baseRef의 조상이며(merge-base가 부모와 같음,
// 앞선 실행 뒤 기본 브랜치가 전진해도 됨), baseRef에 없는 커밋이 rev 하나뿐이고(`rev-list --count baseRef..rev`가 1),
// 바꾼 파일이 file 하나이며(`diff-tree --name-only`), 그 파일이 일반 파일(`ls-tree` 모드 100644 blob)이어야 한다.
// 조건을 벗어나면 errNotDocCommit, git 실행 실패는 다른 오류다.
func expectSingleDocCommit(git gitFunc, dir, rev, baseRef, file string) error {
	bad := errNotDocCommit
	if err := expectOneCommitOnBase(git, dir, rev, baseRef, bad); err != nil {
		return err
	}
	out, err := git(dir, "diff-tree", "--no-commit-id", "--name-only", "-r", rev)
	if err != nil {
		return fmt.Errorf("커밋의 변경 파일을 확인하지 못했습니다: %w", err)
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimRight(line, "\r"); line != "" {
			files = append(files, line)
		}
	}
	if len(files) != 1 || files[0] != file {
		return bad
	}
	out, err = git(dir, "ls-tree", rev, "--", file)
	if err != nil {
		return fmt.Errorf("커밋의 파일 형식을 확인하지 못했습니다: %w", err)
	}
	if meta, path, ok := strings.Cut(strings.TrimRight(out, "\r\n"), "\t"); !ok || path != file || !strings.HasPrefix(meta, "100644 blob ") {
		return bad
	}
	return nil
}

// expectOneCommitOnBase는 rev가 baseRef 계보 위의 커밋 1개인지 본다: 부모가 정확히 1개이고, baseRef에 없는 커밋이
// rev 하나뿐이며(`rev-list --count baseRef..rev`가 1), 그 부모가 baseRef의 조상이어야 한다. 어긋나면 bad를 돌려준다.
func expectOneCommitOnBase(git gitFunc, dir, rev, baseRef string, bad error) error {
	out, err := git(dir, "rev-list", "--parents", "-n", "1", rev)
	if err != nil {
		return fmt.Errorf("커밋을 확인하지 못했습니다: %w", err)
	}
	ids := strings.Fields(out)
	if len(ids) != 2 {
		return bad
	}
	parent := ids[1]
	out, err = git(dir, "rev-list", "--count", baseRef+".."+rev)
	if err != nil {
		return fmt.Errorf("커밋을 확인하지 못했습니다: %w", err)
	}
	if strings.TrimSpace(out) != "1" {
		return bad
	}
	// 위 개수가 1이면 부모는 baseRef에서 닿는 커밋이라 merge-base는 실패하지 않는다. 그래도 조상 관계를 직접 확인한다.
	out, err = git(dir, "merge-base", parent, baseRef)
	if err != nil {
		return fmt.Errorf("커밋을 확인하지 못했습니다: %w", err)
	}
	if strings.TrimSpace(out) != parent {
		return bad
	}
	return nil
}

// remoteGit은 원격에 닿는 git 호출(ls-remote·fetch·push)을 만든다. 호출마다 바로 앞에서 verifyOrigin으로 dir의 origin과
// 저장소 범위 원격 인증·전송 설정을 다시 확인해, 앞선 검사 뒤 설정이 바뀌었으면 호출하지 않는다. gh는 git 설정이 아니라
// gh 자체 인증으로 GitHub API만 부르므로 여기에 넣지 않는다.
func remoteGit(ctx context.Context, run Runner, want string) gitFunc {
	return func(dir string, args ...string) (string, error) {
		if err := verifyOrigin(ctx, run, dir, want); err != nil {
			return "", err
		}
		return run.Run(ctx, dir, "git", args...)
	}
}

// verifyOrigin은 원격 호출 전 재확인이다: dir의 origin이 want와 같고, 저장소 범위 설정에 원격 인증·전송 설정이 없어야 한다
// (정책 검사와 원격 호출 사이에 바뀌었으면 호출하지 않음). 후자는 ErrRepoRemoteConfig로 감싼다.
func verifyOrigin(ctx context.Context, run Runner, dir, want string) error {
	// 설정 재확인을 먼저 한다. 설정 파일이 깨졌거나 읽지 못하면 OriginID도 실패하므로, 순서가 반대면
	// 읽기 실패가 정책 차단(종료 5)이 아니라 origin 불일치(종료 1)로 끝난다.
	if err := checkRepoRemoteConfig(ctx, run, dir); err != nil {
		return err
	}
	if id, err := OriginID(ctx, run, dir); err != nil || id != want {
		return errors.New("origin(설정·fetch·push URL)이 검증한 대상 저장소와 다릅니다")
	}
	return nil
}

// defaultBranch는 origin의 HEAD가 가리키는 브랜치다(`git ls-remote --symref origin HEAD`).
func defaultBranch(git gitFunc, dir string) (string, error) {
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
func expectStatus(git gitFunc, dir string, want []string) error {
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
