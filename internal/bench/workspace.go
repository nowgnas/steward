package bench

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// 작업 폴더 저장소의 커밋 작성자. 에이전트가 커밋할 때도 이 값을 쓴다(사용자 git 설정과 무관하게).
const (
	gitUser  = "steward-bench"
	gitEmail = "bench@example.invalid"
)

// ReviewCommitMessage는 리뷰 과제의 리뷰 대상 변경 커밋 메시지다.
const ReviewCommitMessage = "리뷰 대상 변경"

// gitEnv는 사용자·시스템 git 설정이 끼어들지 않게 하는 환경이다(훅·서명·별칭 등).
func gitEnv() []string {
	env := os.Environ()
	out := env[:0:0]
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
}

// git은 dir에서 git을 실행하고 stdout을 돌려준다. 실패하면 stderr를 붙인 오류다.
func git(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %v %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// CopyTree는 src 폴더를 dst로 복사한다(일반 파일·폴더·심볼릭 링크, 권한 유지). dst 아래 같은 이름은 덮어쓴다.
func CopyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			return copyFile(p, target, info.Mode().Perm())
		}
		return nil
	})
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// overlay는 과제의 덮어쓰기 폴더(name)가 있으면 dst에 복사한다. replay 과제의 solution과 source.acceptance가
// 있는 acceptance는 폴더 대신 source가 가리키는 커밋에서 꺼낸다.
func overlay(t Task, name, dst string) error {
	if t.Source != nil {
		switch name {
		case "acceptance":
			if len(t.Source.Acceptance) == 0 {
				break // 과제 폴더의 acceptance/(동작만 보는 수용 테스트)
			}
			return replayAcceptance(t.Source, dst)
		case "solution":
			return replaySolution(t.Source, dst)
		}
	}
	src := t.OverlayDir(name)
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return CopyTree(src, dst)
}

// PrepareWorkspace는 dst에 예제 저장소(fixture)를 복사하고 git 저장소로 만들어 첫 커밋을 남긴다.
// 리뷰 과제는 setup/을 덮어쓰고 "리뷰 대상 변경" 커밋을 하나 더 남긴다. 기준 커밋(에이전트가 받는 HEAD)을 돌려준다.
func PrepareWorkspace(fixture string, t Task, dst string) (string, error) {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return "", err
	}
	if t.Source != nil {
		// replay 과제: 저장소의 시작점 커밋 파일만 받는다. 이력을 옮기지 않아 에이전트가 해답 커밋을 볼 수 없다.
		if err := exportCommit(t.Source.RepoPath(), t.Source.Base, dst); err != nil {
			return "", fmt.Errorf("replay 시작점 %s: %w", shortSHA(t.Source.Base), err)
		}
	} else if err := CopyTree(fixture, dst); err != nil {
		return "", fmt.Errorf("예제 저장소 복사: %w", err)
	}
	steps := [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", gitUser},
		{"config", "user.email", gitEmail},
		{"config", "commit.gpgsign", "false"},
		{"add", "-A"},
		{"commit", "-q", "-m", "예제 저장소"},
	}
	for _, s := range steps {
		if _, err := git(dst, s...); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(t.OverlayDir("setup")); err == nil {
		if err := overlay(t, "setup", dst); err != nil {
			return "", err
		}
		for _, s := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", ReviewCommitMessage}} {
			if _, err := git(dst, s...); err != nil {
				return "", err
			}
		}
	}
	head, err := git(dst, "rev-parse", "HEAD")
	return strings.TrimSpace(head), err
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// exportCommit은 repo의 커밋 sha 트리를 dst에 푼다(git archive). 일반 파일·실행 파일·심볼릭 링크만 만들고,
// 저장소 밖을 가리키는 경로는 거부한다.
func exportCommit(repo, sha, dst string) error {
	if _, err := git(repo, "cat-file", "-e", sha+"^{commit}"); err != nil {
		return fmt.Errorf("커밋이 저장소에 없습니다(얕은 클론이면 전체 이력이 필요): %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "archive", "--format=tar", sha)
	cmd.Dir = repo
	cmd.Env = gitEnv()
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	extractErr := extractTar(out, dst)
	if extractErr != nil {
		_, _ = io.Copy(io.Discard, out)
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git archive: %v %s", err, strings.TrimSpace(errb.String()))
	}
	return extractErr
}

func extractTar(r io.Reader, dst string) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		if h.Typeflag == tar.TypeXGlobalHeader || name == "" {
			continue
		}
		if !cleanRelPath(name) {
			return fmt.Errorf("저장소 밖을 가리키는 경로: %q", h.Name)
		}
		target := filepath.Join(dst, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := writeFile(target, tr, fs.FileMode(h.Mode)&0o777); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if err := os.Symlink(h.Linkname, target); err != nil {
				return err
			}
		}
	}
}

func writeFile(target string, r io.Reader, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	_ = os.Remove(target) // 심볼릭 링크였던 자리를 따라가 쓰지 않게 먼저 지운다
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// writeBlob은 repo의 커밋 sha 안 path 내용(파일 모드 유지)을 dst/path에 쓴다.
func writeBlob(repo, sha, path, dst string) error {
	entry, err := git(repo, "ls-tree", sha, "--", path)
	if err != nil {
		return err
	}
	mode, _, _ := strings.Cut(entry, " ") // "<모드> <종류> <객체>\t<경로>"
	if strings.TrimSpace(entry) == "" {
		return fmt.Errorf("%s에 %s가 없습니다", shortSHA(sha), path)
	}
	content, err := git(repo, "cat-file", "blob", sha+":"+path)
	if err != nil {
		return err
	}
	target := filepath.Join(dst, path)
	switch mode {
	case "120000":
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		_ = os.Remove(target)
		return os.Symlink(content, target)
	case "100755":
		return writeFile(target, strings.NewReader(content), 0o755)
	case "100644":
		return writeFile(target, strings.NewReader(content), 0o644)
	}
	return fmt.Errorf("%s의 %s는 일반 파일이 아닙니다(모드 %s)", shortSHA(sha), path, mode)
}

// replayAcceptance는 수용 테스트 파일을 해답 커밋 시점 내용으로 dst에 덮어쓴다.
func replayAcceptance(s *Source, dst string) error {
	for _, p := range s.Acceptance {
		if err := writeBlob(s.RepoPath(), s.Solution, p, dst); err != nil {
			return fmt.Errorf("수용 테스트 %s: %w", p, err)
		}
	}
	return nil
}

// replaySolution은 base..solution 변경 중 수용 테스트 파일을 뺀 나머지를 dst에 적용한다(기준 해답).
func replaySolution(s *Source, dst string) error {
	out, err := git(s.RepoPath(), "diff", "--no-renames", "--name-status", "-z", s.Base, s.Solution)
	if err != nil {
		return err
	}
	skip := map[string]bool{}
	for _, p := range s.Acceptance {
		skip[p] = true
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		status, path := fields[i], fields[i+1]
		if skip[path] {
			continue
		}
		if !cleanRelPath(path) {
			return fmt.Errorf("저장소 밖을 가리키는 경로: %q", path)
		}
		if status == "D" {
			if err := os.Remove(filepath.Join(dst, path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := writeBlob(s.RepoPath(), s.Solution, path, dst); err != nil {
			return err
		}
	}
	return nil
}
