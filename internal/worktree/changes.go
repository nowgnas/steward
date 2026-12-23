package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/safegit"
	"github.com/nowgnas/steward/internal/state"
)

// FileChange는 기준 대비 바뀐 파일 하나의 줄 수 통계다. 내용은 담지 않는다.
// Binary면 줄 수를 세지 않는다(git numstat의 "-").
type FileChange struct {
	Path      string
	Additions int
	Deletions int
	Binary    bool
}

// 미추적 파일 줄 수 세기의 상한이다. 파일 하나가 maxUntrackedCountBytes를 넘거나, 이미 maxUntrackedCountFiles개를
// 읽었거나, 읽은 바이트 합이 maxUntrackedTotalBytes를 넘게 되면 그 파일의 줄 수는 세지 않는다(Binary로 표시).
// 워커가 미추적 파일을 대량으로 만들어 관리 쪽 읽기를 오래 붙잡지 못하게 한다(변수: 테스트에서 줄임).
var (
	maxUntrackedCountBytes int64 = 1 << 20
	maxUntrackedCountFiles       = 1000
	maxUntrackedTotalBytes int64 = 16 << 20
)

// Changes는 기록된 worktree의 변경 파일을 기준 브랜치 대비로 읽는다. 커밋된 변경, 커밋하지 않은 추적 파일
// 변경(스테이징 여부 무관), 무시되지 않은 미추적 파일을 모두 담는다. 서브모듈은 보지 않는다.
//
// 워커가 저장소 설정을 바꿀 수 있으므로 git은 safegit 방식(외부 diff·textconv·filter·fsmonitor·훅·원격 전송
// 끔)으로만 실행한다. 기준은 기록된 기준 브랜치(BaseRef, 없으면 Base)와 HEAD의 merge-base이고(워커가 기준을
// 새로 받아 rebase했어도 다른 사람의 변경을 세지 않게), 그 값이 기록된 기준 커밋(BaseCommit)과 맞지 않으면
// BaseCommit이다(changeBase).
func Changes(ctx context.Context, wt state.Worktree) ([]FileChange, error) {
	if wt.Path == "" {
		return nil, errors.New("worktree 경로가 기록에 없습니다")
	}
	if fi, err := os.Stat(wt.Path); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("worktree가 없습니다: %s", wt.Path)
	}
	base, err := changeBase(ctx, wt)
	if err != nil {
		return nil, err
	}
	out, err := safeGitRaw(ctx, wt.Path, "diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all",
		"--no-renames", "--numstat", "-z", base, "--")
	if err != nil {
		return nil, err
	}
	changes, err := parseNumstat(out)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, c := range changes {
		seen[c.Path] = true
	}
	out, err = safeGitRaw(ctx, wt.Path, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	budget := untrackedBudget{files: maxUntrackedCountFiles, bytes: maxUntrackedTotalBytes}
	for _, p := range strings.Split(out, "\x00") {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		changes = append(changes, untrackedChange(wt.Path, p, &budget))
	}
	return changes, nil
}

// changeBase는 변경을 비교할 기준 커밋을 정한다.
//
// 기록된 기준 이름(BaseRef, Base)은 워커가 같은 이름의 태그·브랜치를 만들거나 기준 브랜치를 HEAD로 옮겨
// merge-base를 HEAD로 만들 수 있으므로 그대로 믿지 않는다. 이름은 전체 ref(refs/heads/·refs/remotes/)로만
// 풀고(태그는 보지 않음), 그 merge-base가 기록된 기준 커밋(BaseCommit)의 자손이 아니거나 기준이 워커 HEAD까지
// 옮겨진 경우(merge-base가 HEAD이고 HEAD가 BaseCommit이 아님)는 BaseCommit을 쓴다.
func changeBase(ctx context.Context, wt state.Worktree) (string, error) {
	recorded := ""
	if wt.BaseCommit != "" && !strings.HasPrefix(wt.BaseCommit, "-") {
		if out, err := safeGitRaw(ctx, wt.Path, "rev-parse", "--verify", "--quiet", wt.BaseCommit+"^{commit}"); err == nil {
			recorded = strings.TrimSpace(out)
		}
	}
	head := ""
	if out, err := safeGitRaw(ctx, wt.Path, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		head = strings.TrimSpace(out)
	}
	if head != "" {
		for _, ref := range baseRefCandidates(wt.BaseRef, wt.Base) {
			out, err := safeGitRaw(ctx, wt.Path, "show-ref", "--verify", "--hash", ref)
			commit := strings.TrimSpace(out)
			if err != nil || commit == "" {
				continue
			}
			out, err = safeGitRaw(ctx, wt.Path, "merge-base", head, commit)
			mb := strings.TrimSpace(out)
			if err != nil || mb == "" {
				continue
			}
			if recorded == "" {
				return mb, nil
			}
			if mb == head && head != recorded {
				continue // 기준이 워커 HEAD까지 옮겨짐(또는 HEAD가 기준에 이미 들어감): 변경이 0건으로 보이지 않게 한다.
			}
			if isAncestor(ctx, wt.Path, recorded, mb) {
				return mb, nil
			}
		}
	}
	if recorded != "" {
		return recorded, nil
	}
	return "", errors.New("기준 커밋을 찾지 못했습니다")
}

// baseRefCandidates는 기록된 기준 이름을 전체 ref 이름 후보로 바꾼다. 이미 전체 이름이면 그대로 쓰되 태그 등
// 브랜치가 아닌 ref는 버린다. 짧은 이름은 "/"가 있으면 원격 추적 브랜치(origin/main)를 먼저 본다.
func baseRefCandidates(names ...string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(ref string) {
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	for _, n := range names {
		if n == "" || strings.HasPrefix(n, "-") {
			continue
		}
		switch {
		case strings.HasPrefix(n, "refs/heads/"), strings.HasPrefix(n, "refs/remotes/"):
			add(n)
		case strings.HasPrefix(n, "refs/"):
			// 태그·기타 ref는 기준으로 보지 않는다.
		case strings.Contains(n, "/"):
			add("refs/remotes/" + n)
			add("refs/heads/" + n)
		default:
			add("refs/heads/" + n)
			add("refs/remotes/" + n)
		}
	}
	return out
}

// isAncestor는 a가 b의 조상(같음 포함)인지다. 판단하지 못하면 거짓이다.
func isAncestor(ctx context.Context, dir, a, b string) bool {
	_, err := safeGitRaw(ctx, dir, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// parseNumstat은 `git diff --numstat -z --no-renames` 출력(추가\t삭제\t경로\0)을 읽는다.
func parseNumstat(out string) ([]FileChange, error) {
	var changes []FileChange
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		parts := strings.SplitN(entry, "\t", 3)
		if len(parts) != 3 || parts[2] == "" {
			return nil, fmt.Errorf("git diff 통계를 읽지 못했습니다: %q", entry)
		}
		c := FileChange{Path: parts[2]}
		if parts[0] == "-" && parts[1] == "-" {
			c.Binary = true
		} else {
			add, err1 := strconv.Atoi(parts[0])
			del, err2 := strconv.Atoi(parts[1])
			if err1 != nil || err2 != nil {
				return nil, fmt.Errorf("git diff 통계를 읽지 못했습니다: %q", entry)
			}
			c.Additions, c.Deletions = add, del
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// untrackedBudget은 미추적 파일 줄 수 세기에 남은 파일 수·바이트다.
type untrackedBudget struct {
	files int
	bytes int64
}

// untrackedChange는 미추적 파일의 추가 줄 수를 센다. worktree 안의 일반 파일만 읽고, 크거나 이진(NUL 포함)이거나
// 상한(budget)을 넘거나 읽는 도중 파일이 바뀌면 세지 않는다(Binary). 내용은 세기만 하고 남기지 않는다.
func untrackedChange(root, rel string, budget *untrackedBudget) FileChange {
	c := FileChange{Path: rel, Binary: true}
	if budget.files <= 0 {
		return c
	}
	budget.files--
	n, ok := countUntrackedLines(root, rel, budget)
	if ok {
		c.Binary, c.Additions = false, n
	}
	return c
}

// countUntrackedLines는 root 아래 rel 파일의 줄 수를 센다. 워커가 같은 worktree에서 계속 파일을 바꿀 수 있으므로
// 확인과 열기 사이에 바뀌는 경우를 막는다: 중간 경로 요소는 심볼릭 링크가 아닌 폴더여야 하고, 마지막 요소는
// O_NOFOLLOW(심볼릭 링크면 실패)·O_NONBLOCK(FIFO에서 멈추지 않음)으로 연 뒤 fstat으로 일반 파일인지 다시
// 보고, 연 파일이 경로의 파일과 같은지 확인한다.
func countUntrackedLines(root, rel string, budget *untrackedBudget) (int, bool) {
	if rel == "" || filepath.IsAbs(rel) {
		return 0, false
	}
	parts := strings.Split(rel, "/")
	dir := root
	for _, seg := range parts[:len(parts)-1] {
		if seg == "" || seg == "." || seg == ".." {
			return 0, false
		}
		dir = filepath.Join(dir, seg)
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			return 0, false // 심볼릭 링크는 Lstat에서 폴더가 아니다.
		}
	}
	last := parts[len(parts)-1]
	if last == "" || last == "." || last == ".." {
		return 0, false
	}
	p := filepath.Join(dir, last)
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxUntrackedCountBytes || fi.Size() > budget.bytes {
		return 0, false
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxUntrackedCountBytes || fi.Size() > budget.bytes {
		return 0, false
	}
	if again, err := os.Lstat(p); err != nil || !os.SameFile(fi, again) {
		return 0, false
	}
	limit := min(maxUntrackedCountBytes, budget.bytes)
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	budget.bytes -= int64(len(data))
	if err != nil || int64(len(data)) > limit || bytes.IndexByte(data, 0) >= 0 {
		return 0, false
	}
	n := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n, true
}

// safeGitRaw는 safeGitAt과 같은 방식으로 git을 실행하되 출력을 다듬지 않고 돌려준다(-z 출력의 경로 앞뒤 공백 보존).
func safeGitRaw(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	env := safegit.Env(isolatedEnv())
	global, err := safegit.GlobalArgs(ctx, "git", []string{dir}, env)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", dir}, global...), args...)...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("git %s: %s", args[0], msg)
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout.String(), nil
}
