package bench

import (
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

// overlay는 과제의 덮어쓰기 폴더(name)가 있으면 dst에 복사한다.
func overlay(t Task, name, dst string) error {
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
	if err := CopyTree(fixture, dst); err != nil {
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
