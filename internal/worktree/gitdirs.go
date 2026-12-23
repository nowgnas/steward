package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/nowgnas/steward/internal/state"
)

// CheckLinkedGitDirs는 git이 알려 준 gitdir·공통 디렉터리가 기록된 메인 저장소(repoRoot)의 linked worktree
// 구조인지 본다: 공통 디렉터리가 repoRoot/.git이고, gitdir이 그 아래 worktrees/<이름>이며, gitdir 안의
// commondir은 같은 공통 디렉터리를, gitdir 파일은 이 worktree(dir)의 .git을 가리켜야 한다.
//
// worktree의 .git 파일과 gitdir 메타데이터는 워커가 고칠 수 있어, git이 알려 준 경로를 그대로 믿지 않는다.
func CheckLinkedGitDirs(dir, repoRoot, gitDir, commonDir string) error {
	if repoRoot == "" || !filepath.IsAbs(repoRoot) {
		return fmt.Errorf("기록된 메인 저장소 경로가 없습니다: %q", repoRoot)
	}
	wantCommon := realOr(filepath.Join(repoRoot, ".git"))
	if realOr(commonDir) != wantCommon {
		return fmt.Errorf("공통 git 디렉터리(%s)가 기록된 메인 저장소의 .git(%s)이 아닙니다", commonDir, wantCommon)
	}
	realGitDir := realOr(gitDir)
	if filepath.Dir(realGitDir) != filepath.Join(wantCommon, "worktrees") {
		return fmt.Errorf("gitdir(%s)이 메인 저장소의 worktrees 아래가 아닙니다", gitDir)
	}
	// gitdir/commondir은 git이 공통 디렉터리를 찾는 파일이다. rev-parse 결과와 같아야 한다.
	common, err := ReadMetaFile(filepath.Join(realGitDir, "commondir"))
	if err != nil {
		return fmt.Errorf("gitdir의 commondir을 읽을 수 없습니다: %w", err)
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(realGitDir, common)
	}
	if realOr(common) != wantCommon {
		return fmt.Errorf("gitdir의 commondir(%s)이 메인 저장소의 .git이 아닙니다", common)
	}
	// gitdir/gitdir은 이 worktree의 .git 파일을 가리킨다. 다른 worktree의 gitdir을 빌려 쓰지 못하게 한다.
	back, err := ReadMetaFile(filepath.Join(realGitDir, "gitdir"))
	if err != nil {
		return fmt.Errorf("gitdir의 gitdir 파일을 읽을 수 없습니다: %w", err)
	}
	if !filepath.IsAbs(back) {
		back = filepath.Join(realGitDir, back)
	}
	if filepath.Base(back) != ".git" || !pathUnder(realOr(filepath.Dir(back)), realOr(dir)) {
		return fmt.Errorf("gitdir(%s)이 이 worktree(%s)의 것이 아닙니다", gitDir, dir)
	}
	return nil
}

// VerifyGitDirs는 기록된 worktree가 기록된 메인 저장소(RepoRoot)의 linked worktree인지 확인한다(CheckLinkedGitDirs).
// 워커가 .git 파일이나 gitdir 메타데이터를 고쳐 다른 저장소·다른 worktree를 읽게 하면 변경 목록이 바뀌므로,
// 변경을 근거로 판단하기 전에 부른다. git은 safegit 방식으로 실행하고, worktree 경로 자체가 최상위여야 한다.
func VerifyGitDirs(ctx context.Context, wt state.Worktree) error {
	if wt.Path == "" || !filepath.IsAbs(wt.Path) {
		return errors.New("worktree 경로가 기록에 없습니다")
	}
	if fi, err := os.Lstat(filepath.Join(wt.Path, ".git")); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("worktree의 .git이 linked worktree의 .git 파일이 아닙니다: %s", wt.Path)
	}
	out, err := safeGitRaw(ctx, wt.Path, "rev-parse", "--path-format=absolute", "--show-toplevel", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 {
		return fmt.Errorf("git rev-parse 출력이 세 줄이 아닙니다: %q", out)
	}
	top, gitDir, commonDir := lines[0], lines[1], lines[2]
	for _, p := range lines {
		if !filepath.IsAbs(p) || strings.ContainsAny(p, "\x00\r") {
			return fmt.Errorf("git 경로가 절대 경로가 아닙니다: %q", p)
		}
	}
	if realOr(top) != realOr(wt.Path) {
		return fmt.Errorf("worktree 최상위(%s)가 기록된 경로(%s)가 아닙니다", top, wt.Path)
	}
	return CheckLinkedGitDirs(wt.Path, wt.RepoRoot, filepath.Clean(gitDir), filepath.Clean(commonDir))
}

// ReadMetaFile은 git 메타데이터 파일(한 줄 경로)을 일반 파일일 때만 4KiB까지 읽어 앞뒤 공백을 뗀 값을 돌려준다.
// O_NONBLOCK으로 열고 연 파일을 다시 확인해, 워커가 FIFO로 바꿔 두어도 멈추지 않는다.
func ReadMetaFile(p string) (string, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 4<<10 {
		return "", fmt.Errorf("%s는 작은 일반 파일이 아닙니다", filepath.Base(p))
	}
	data, err := io.ReadAll(io.LimitReader(f, 4<<10))
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(data))
	if v == "" || strings.ContainsAny(v, "\x00\n\r") {
		return "", fmt.Errorf("%s 내용이 한 줄 경로가 아닙니다", filepath.Base(p))
	}
	return v, nil
}

func realOr(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

// pathUnder는 p가 root와 같거나 그 아래인지 경로 단위로 본다.
func pathUnder(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
