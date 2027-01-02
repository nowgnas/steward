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

// Changes는 기록된 worktree의 변경 파일을 만들 때 기록한 기준 커밋 대비로 읽는다. 커밋된 변경, 커밋하지 않은 추적 파일
// 변경(스테이징 여부 무관), 무시되지 않은 미추적 파일을 모두 담는다. 서브모듈은 보지 않는다(SubmoduleChanges).
//
// 워커가 저장소 설정을 바꿀 수 있으므로 git은 safegit 방식(외부 diff·textconv·filter·fsmonitor·훅·원격 전송
// 끔)으로, replace ref를 따르지 않고 실행한다. 기준은 기록된 기준 커밋(BaseCommit)이다(changeBase).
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
	if err := checkNoHiddenTracked(ctx, wt.Path); err != nil {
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
	out, err = safeGitRaw(ctx, wt.Path, untrackedArgs(ctx, wt.Path)...)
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

// SubmoduleChanges는 기록된 기준 커밋 대비 서브모듈(gitlink) 경로가 바뀐 곳을 돌려준다. Changes는 서브모듈을
// 보지 않아(--ignore-submodules=all) 워커가 서브모듈을 다른 커밋으로 바꿔도 변경 목록에 나오지 않으므로, 위험도
// 계산은 이 함수로 따로 읽는다. 이전·이후 mode 중 하나가 160000인 경로(포인터 변경, 추가·삭제, 일반 파일과의
// 전환)를 담고, 체크아웃된 서브모듈의 HEAD가 기록과 다른 것도 포인터 변경으로 나온다. git은 Changes와 같은
// safegit 방식으로 실행한다.
//
// 기준 커밋을 HEAD(커밋된 변경)·index(--cached)·작업 트리와 각각 비교해 합친다. 작업 트리 비교는 체크아웃되지
// 않은 서브모듈의 포인터 변경을 index와 같다고 보고 숨기고, index는 워커가 되돌려 둘 수 있기 때문이다.
//
// --ignore-submodules=none은 쓰지 않는다: 서브모듈 안 작업 트리 변경을 보려고 git이 서브모듈 안에서 git status를
// 실행하는데, 그때 워커가 서브모듈 설정에 둔 filter 등이 실행될 수 있다. dirty는 서브모듈 HEAD만 비교한다.
func SubmoduleChanges(ctx context.Context, wt state.Worktree) ([]string, error) {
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
	var paths []string
	seen := map[string]bool{}
	for _, target := range [][]string{{"HEAD"}, {"--cached"}, nil} {
		args := append([]string{"diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty", "--no-renames", "--raw", "-z"}, target...)
		out, err := safeGitRaw(ctx, wt.Path, append(args, base, "--")...)
		if err != nil {
			return nil, err
		}
		got, err := parseRawGitlinks(out)
		if err != nil {
			return nil, err
		}
		for _, p := range got {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	return paths, nil
}

// gitlinkMode는 git 트리에서 서브모듈(gitlink) 항목의 mode다.
const gitlinkMode = "160000"

// parseRawGitlinks는 `git diff --raw -z --no-renames` 출력(":이전mode 이후mode 이전id 이후id 상태\0경로\0")에서
// 이전·이후 mode 중 하나가 gitlink인 경로를 고른다.
func parseRawGitlinks(out string) ([]string, error) {
	fields := strings.Split(out, "\x00")
	var paths []string
	for i := 0; i < len(fields); i++ {
		meta := fields[i]
		if meta == "" {
			continue
		}
		parts := strings.Fields(meta)
		if !strings.HasPrefix(meta, ":") || len(parts) != 5 || i+1 >= len(fields) || fields[i+1] == "" {
			return nil, fmt.Errorf("git diff 목록을 읽지 못했습니다: %q", meta)
		}
		i++
		if strings.TrimPrefix(parts[0], ":") == gitlinkMode || parts[1] == gitlinkMode {
			paths = append(paths, fields[i])
		}
	}
	return paths, nil
}

// untrackedArgs는 무시되지 않은 미추적 파일을 나열하는 git 인자다. --exclude-standard는 쓰지 않는다:
// 그 무시 목록 중 .git/info/exclude와 저장소 설정의 core.excludesFile은 워커가 diff에 나오지 않게 바꿔
// 미추적 파일을 숨길 수 있기 때문이다. 각 폴더의 .gitignore와 사용자 전역 설정(core.excludesFile, 없으면
// $XDG_CONFIG_HOME/git/ignore)의 무시 파일만 따른다.
func untrackedArgs(ctx context.Context, dir string) []string {
	args := []string{"ls-files", "--others", "--exclude-per-directory=.gitignore"}
	if p := globalExcludesFile(ctx, dir); p != "" {
		args = append(args, "--exclude-from="+p)
	}
	return append(args, "-z")
}

// globalExcludesFile은 사용자 전역 git 설정의 무시 파일 경로다. 없거나 일반 파일이 아니면 빈 문자열이다.
func globalExcludesFile(ctx context.Context, dir string) string {
	p := ""
	if out, err := safeGitRaw(ctx, dir, "config", "--global", "--path", "--get", "core.excludesFile"); err == nil {
		p = strings.TrimSpace(out)
	} else if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		p = filepath.Join(xdg, "git", "ignore")
	} else if home, err := os.UserHomeDir(); err == nil {
		p = filepath.Join(home, ".config", "git", "ignore")
	}
	if !filepath.IsAbs(p) {
		return ""
	}
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return p
}

// changeBase는 변경을 비교할 기준 커밋으로, worktree를 만들 때 상태 폴더에 기록한 기준 커밋(BaseCommit)을 쓴다.
//
// 기준 브랜치 ref(BaseRef, Base)와의 merge-base는 쓰지 않는다. 워커가 같은 worktree에서 기준 ref를 옮길 수
// 있어(HEAD나 코드만 바꾼 중간 커밋으로) 정상 rebase와 기준 이동을 ref만으로 가를 수 없기 때문이다. 대가로
// 워커가 rebase하면 그 사이 기준 브랜치에 들어온 다른 사람의 변경까지 세지만, 이는 더 세는 방향이라 변경을
// 숨기지 못한다. BaseCommit이 기록에 없거나 저장소에 없으면 기준 ref로 대신하지 않고 오류(변경 확인 못 함)다.
func changeBase(ctx context.Context, wt state.Worktree) (string, error) {
	if wt.BaseCommit == "" || strings.HasPrefix(wt.BaseCommit, "-") {
		return "", errors.New("기록에 기준 커밋이 없어 변경을 확인할 수 없습니다")
	}
	out, err := safeGitRaw(ctx, wt.Path, "rev-parse", "--verify", "--quiet", wt.BaseCommit+"^{commit}")
	base := strings.TrimSpace(out)
	if err != nil || base == "" {
		return "", fmt.Errorf("기록된 기준 커밋(%s)을 저장소에서 찾지 못해 변경을 확인할 수 없습니다", wt.BaseCommit)
	}
	return base, nil
}

// checkNoHiddenTracked는 git diff가 작업 트리 변경을 보지 않는 추적 파일이 있으면 오류(변경 확인 못 함)다.
// assume-unchanged·skip-worktree 표시(update-index)가 붙은 파일은 작업 트리에서 바꿔도 diff에 나오지 않고,
// diff에 이 표시를 무시하는 옵션이 없다. 바뀐 것처럼 세면 워커가 테스트 파일에 표시를 붙여 테스트 변경을
// 꾸밀 수 있으므로 세지 않고 확인 못 함으로 둔다. sparse checkout처럼 작업 트리에 없는 skip-worktree 파일은
// 정상이라 건너뛴다.
func checkNoHiddenTracked(ctx context.Context, dir string) error {
	out, err := safeGitRaw(ctx, dir, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	n := hiddenTrackedCount(out, func(rel string) bool {
		_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
		return err == nil
	})
	if n > 0 {
		return fmt.Errorf("추적 파일 %d개에 assume-unchanged·skip-worktree 표시가 있어 변경을 확인할 수 없습니다", n)
	}
	return nil
}

// hiddenTrackedCount는 `git ls-files -v -z` 출력(태그 글자, 공백, 경로)에서 diff가 작업 트리를 보지 않는 파일
// 수를 센다. 소문자 태그는 assume-unchanged, S·s는 skip-worktree다(skip-worktree는 작업 트리에 있을 때만).
func hiddenTrackedCount(out string, exists func(rel string) bool) int {
	n := 0
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) < 3 || entry[1] != ' ' {
			continue
		}
		tag, rel := entry[0], entry[2:]
		switch {
		case tag >= 'a' && tag <= 'z':
			n++
		case tag == 'S' && exists(rel):
			n++
		}
	}
	return n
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
	// replace ref(git replace)를 따르면 워커가 기준 커밋을 다른 커밋으로 바꿔치기해 변경을 숨길 수 있다.
	env := append(safegit.Env(isolatedEnv()), "GIT_NO_REPLACE_OBJECTS=1")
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

// CommitExists는 dir(worktree)의 저장소에 rev가 가리키는 커밋이 있는지 외부 프로그램을 끈 git 조회로 본다.
// 없으면 (false, nil), 조회 자체가 실패하면(짧은 이름이 모호함 등) 오류다. rev는 16진수 커밋 이름만 받는다.
func CommitExists(ctx context.Context, dir, rev string) (bool, error) {
	for _, c := range rev {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false, fmt.Errorf("커밋 이름이 아닙니다: %q", rev)
		}
	}
	if len(rev) < 4 || len(rev) > 64 {
		return false, fmt.Errorf("커밋 이름이 아닙니다: %q", rev)
	}
	_, err := safeGitRaw(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	}
	return false, err
}
