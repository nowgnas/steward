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

// maxUntrackedCountBytes는 미추적 파일의 줄 수를 셀 때 읽는 최대 크기다. 넘으면 줄 수를 세지 않는다.
const maxUntrackedCountBytes = 1 << 20

// Changes는 기록된 worktree의 변경 파일을 기준 브랜치 대비로 읽는다. 커밋된 변경, 커밋하지 않은 추적 파일
// 변경(스테이징 여부 무관), 무시되지 않은 미추적 파일을 모두 담는다. 서브모듈은 보지 않는다.
//
// 워커가 저장소 설정을 바꿀 수 있으므로 git은 safegit 방식(외부 diff·textconv·filter·fsmonitor·훅·원격 전송
// 끔)으로만 실행한다. 기준은 기록된 기준 ref(BaseRef, 없으면 Base)와 HEAD의 merge-base이고(워커가 기준을
// 새로 받아 rebase했어도 다른 사람의 변경을 세지 않게), 찾지 못하면 기록된 기준 커밋(BaseCommit)이다.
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
	for _, p := range strings.Split(out, "\x00") {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		changes = append(changes, untrackedChange(wt.Path, p))
	}
	return changes, nil
}

// changeBase는 변경을 비교할 기준 커밋을 정한다.
func changeBase(ctx context.Context, wt state.Worktree) (string, error) {
	for _, ref := range []string{wt.BaseRef, wt.Base} {
		if ref == "" || strings.HasPrefix(ref, "-") {
			continue
		}
		out, err := safeGitRaw(ctx, wt.Path, "merge-base", "HEAD", ref)
		if c := strings.TrimSpace(out); err == nil && c != "" {
			return c, nil
		}
	}
	if wt.BaseCommit != "" && !strings.HasPrefix(wt.BaseCommit, "-") {
		if out, err := safeGitRaw(ctx, wt.Path, "rev-parse", "--verify", "--quiet", wt.BaseCommit+"^{commit}"); err == nil {
			if c := strings.TrimSpace(out); c != "" {
				return c, nil
			}
		}
	}
	return "", errors.New("기준 커밋을 찾지 못했습니다")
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

// untrackedChange는 미추적 파일의 추가 줄 수를 센다. 일반 파일만 읽고(심볼릭 링크는 따라가지 않음),
// 크거나 이진(NUL 포함)이면 세지 않는다. 내용은 세기만 하고 남기지 않는다.
func untrackedChange(root, rel string) FileChange {
	c := FileChange{Path: rel}
	p := filepath.Join(root, filepath.FromSlash(rel))
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxUntrackedCountBytes {
		c.Binary = true
		return c
	}
	f, err := os.Open(p)
	if err != nil {
		c.Binary = true
		return c
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxUntrackedCountBytes+1))
	if err != nil || len(data) > maxUntrackedCountBytes || bytes.IndexByte(data, 0) >= 0 {
		c.Binary = true
		return c
	}
	c.Additions = bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		c.Additions++
	}
	return c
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
