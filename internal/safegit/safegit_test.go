package safegit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseAllows(t *testing.T) {
	cases := [][]string{
		{"status"}, {"status", "-s"}, {"status", "--short", "--branch"}, {"status", "--porcelain=v2", "-uno"},
		{"status", "-uall"}, {"status", "--ignored"},
		{"diff"}, {"diff", "--stat"}, {"diff", "--cached", "--stat"}, {"diff", "HEAD~1", "--", "a.go"},
		{"diff", "--no-ext-diff", "--no-textconv"}, {"diff", "--text"}, {"diff", "--name-only"},
		{"diff", "--output-indicator-new=>"}, {"diff", "--summary"}, {"diff", "-c"}, {"diff", "--", "--output=x"},
		{"log", "--oneline", "-20"}, {"log", "-1", "-p"}, {"log", "-Sfoo"}, {"log", "--format=%h %s"},
		{"log", "--format=tformat:%h"}, {"log", "--pretty=oneline"}, {"log", "--pretty"}, {"log", "--format=%%G"},
		{"log", "--format=format:%H"}, {"log", "--show-notes"}, {"log", "--grep", "fix #1"},
		{"show", "HEAD"}, {"show", "--stat", "HEAD"}, {"show", "HEAD:a.txt"}, {"show", "--pretty=fuller"},
		{"ls-files"}, {"ls-files", "-m"}, {"ls-files", "--others", "--exclude-standard"},
		{"rev-parse", "--show-toplevel"}, {"rev-parse", "HEAD"}, {"rev-parse", "--abbrev-ref", "HEAD"},
		{"log", "--diff-merges=off"}, {"log", "-p", "--diff-merges=first-parent"}, {"show", "--diff-merges=cc", "HEAD"},
		{"log", "-p", "-m"}, {"log", "--remove-empty"}, {"log", "--", "--help"},
		{"-C", "/x", "status"}, {"-C", "a", "-C", "b", "log", "-1"},
	}
	for _, args := range cases {
		if _, err := Parse(args); err != nil {
			t.Errorf("Parse(%q) = %v, 허용이어야 함", args, err)
		}
	}
}

func TestParseRejects(t *testing.T) {
	cases := [][]string{
		nil, {}, {"-C"}, {"-C", ""}, {"-C", "x"}, {"-Cx", "status"}, {"-c", "core.pager=x", "status"},
		{"--git-dir=x", "status"}, {"--work-tree=x", "status"}, {"--exec-path=x", "status"}, {"--no-pager", "status"},
		{"commit", "-m", "x"}, {"push"}, {"config", "x"}, {"branch"}, {"grep", "x"}, {"blame", "a"}, {"-C", "x", "checkout", "y"},
		// 외부 프로그램을 다시 켜는 옵션(약어 포함)
		{"diff", "--ext-diff"}, {"diff", "--ext-diff=x"}, {"diff", "--ext"}, {"diff", "--ext-d"},
		{"diff", "--textconv"}, {"diff", "--textc"}, {"show", "--textconv", "HEAD:a"},
		{"log", "--show-signature"}, {"log", "--show-sig"}, {"show", "--show-s"},
		{"diff", "--submodule=diff"}, {"log", "-p", "--submodule"}, {"diff", "--sub"},
		{"diff", "--ignore-submodules=none"}, {"status", "--ignore-submodules=dirty"}, {"status", "--ignore-su"},
		{"ls-files", "--recurse-submodules"}, {"ls-files", "--rec"},
		// 파일 쓰기
		{"diff", "--output=x"}, {"diff", "--output", "x"}, {"log", "--outp=x"}, {"diff", "--ou=x"},
		// status -v(textconv)
		{"status", "-v"}, {"status", "-vv"}, {"status", "-sv"}, {"status", "--verbose"}, {"status", "--verb"},
		// 서명 형식·별칭
		{"log", "--format=%G?"}, {"log", "--format=%GS"}, {"log", "--pretty=format:%GG"}, {"log", "--format=%+G?"},
		{"log", "--format=%-GK"}, {"log", "--format=% GF"}, {"show", "--format=x%GP"}, {"log", "--pretty=evil"},
		{"log", "--format=evil"}, {"log", "--format"}, {"show", "--pretty=Oneline"},
		{"log", "--end-of-options", "x"},
		// 도움말(git help → help.format·man.<도구>.cmd)
		{"ls-files", "--help"}, {"rev-parse", "--help"}, {"status", "--help"}, {"log", "-1", "--help"},
		{"ls-files", "-h"}, {"rev-parse", "--he"}, {"ls-files", "--help-all"}, {"ls-files", "--help=x"},
		// remerge diff(merge 드라이버)
		{"show", "--remerge-diff", "HEAD"}, {"log", "--remer"}, {"log", "-p", "--diff-merges=r"},
		{"log", "-p", "--diff-merges=remerge"}, {"log", "-p", "--diff-merges", "r"}, {"show", "--diff-merges=R"},
		{"log", "--diff-merges=", "-p"}, {"log", "--diff-m=r"},
	}
	for _, args := range cases {
		_, err := Parse(args)
		if err == nil {
			t.Errorf("Parse(%q) 허용됨, 거부여야 함", args)
			continue
		}
		if !errors.Is(err, ErrUsage) {
			t.Errorf("Parse(%q) 오류가 사용법 오류가 아님: %v", args, err)
		}
	}
}

// 고정 옵션은 하위 명령 바로 뒤에 붙고, 사용자 인자는 그 뒤에 그대로 온다.
func TestArgvOrder(t *testing.T) {
	gitExe := requireGit(t)
	isolateConfig(t)
	repo := initRepo(t, gitExe)
	gitIn(t, gitExe, repo, "config", "filter.lfs.clean", "x")
	gitIn(t, gitExe, repo, "config", "diff.My.Driver.textconv", "y")
	gitIn(t, gitExe, repo, "config", "merge.evil.driver", "z")
	req, err := Parse([]string{"-C", repo, "diff", "--stat", "--", "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	argv, err := Argv(context.Background(), gitExe, req, Env(os.Environ()))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{
		"-C " + repo + " --no-pager --no-optional-locks ",
		"-c core.fsmonitor=false", "-c core.hooksPath=/dev/null", "-c log.showSignature=false", "-c gpg.program=",
		"-c filter.lfs.clean= -c filter.lfs.smudge= -c filter.lfs.process=",
		"-c diff.My.Driver.textconv= -c diff.My.Driver.command=", "-c log.diffMerges=separate",
		"-c merge.evil.driver=",
		" diff --no-ext-diff --no-textconv --ignore-submodules=all --stat -- a.txt",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv에 %q가 없음:\n%s", want, joined)
		}
	}
	if !strings.HasSuffix(joined, "diff --no-ext-diff --no-textconv --ignore-submodules=all --stat -- a.txt") {
		t.Errorf("하위 명령·고정 옵션·사용자 인자 순서가 다름:\n%s", joined)
	}
}

func TestDriverOverridesRejectsUnsafeName(t *testing.T) {
	gitExe := requireGit(t)
	isolateConfig(t)
	repo := initRepo(t, gitExe)
	gitIn(t, gitExe, repo, "config", "filter.a=b.clean", "x")
	if _, err := DriverOverrides(context.Background(), gitExe, []string{repo}, Env(os.Environ())); err == nil {
		t.Fatal("= 가 든 드라이버 이름을 덮지 못하는데 오류가 아님")
	}
}

func TestEnv(t *testing.T) {
	env := Env([]string{"PATH=/bin", "GIT_DIR=/x", "GIT_EXTERNAL_DIFF=evil", "GIT_PAGER=evil", "GIT_ALLOW_PROTOCOL=ext", "HOME=/h"})
	want := []string{"PATH=/bin", "HOME=/h", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("Env = %q, want %q", env, want)
	}
}

// TestPlantedConfigDoesNotRun은 워커가 저장소 설정에 심을 수 있는 외부 프로그램이 평범한 git으로는 실행되고
// (대조군, 실행되지 않는 git 버전이면 그 경우만 건너뜀) safegit으로는 실행되지 않는지 실제 git으로 확인한다.
func TestPlantedConfigDoesNotRun(t *testing.T) {
	gitExe := requireGit(t)
	isolateConfig(t)

	type vector struct {
		name  string
		setup func(t *testing.T, repo, marker string)
		args  []string // 하위 명령과 인자
	}
	script := func(t *testing.T, marker string) string {
		t.Helper()
		// git은 textconv·filter 값을 셸로 실행하므로, 하위 테스트 이름의 괄호가 든 t.TempDir()을 쓰지 않는다.
		p := filepath.Join(plainDir(t), "evil.sh")
		body := "#!/bin/sh\ntouch '" + marker + "'\nexit 0\n"
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cfg := func(t *testing.T, repo string, kv ...string) {
		t.Helper()
		for i := 0; i+1 < len(kv); i += 2 {
			gitIn(t, gitExe, repo, "config", kv[i], kv[i+1])
		}
	}
	// stale은 작업 트리 파일을 고치고 mtime을 옛날로 돌려 git이 내용을 다시 읽게(clean filter·fsmonitor) 만든다.
	stale := func(t *testing.T, repo string) {
		t.Helper()
		p := filepath.Join(repo, "a.txt")
		// 크기가 같아야 git이 크기 비교로 끝내지 않고 내용을 다시 읽는다(clean filter).
		if err := os.WriteFile(p, []byte("HELLO\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	vectors := []vector{
		{"core.fsmonitor", func(t *testing.T, repo, m string) {
			cfg(t, repo, "core.fsmonitor", script(t, m))
		}, []string{"status"}},
		{"filter clean(status)", func(t *testing.T, repo, m string) {
			cfg(t, repo, "filter.evil.clean", script(t, m))
			stale(t, repo)
		}, []string{"status"}},
		{"filter clean(diff)", func(t *testing.T, repo, m string) {
			cfg(t, repo, "filter.evil.clean", script(t, m))
			stale(t, repo)
		}, []string{"diff"}},
		{"filter process(diff)", func(t *testing.T, repo, m string) {
			cfg(t, repo, "filter.evil.process", script(t, m))
			stale(t, repo)
		}, []string{"diff"}},
		{"diff.external", func(t *testing.T, repo, m string) {
			cfg(t, repo, "diff.external", script(t, m))
			stale(t, repo)
		}, []string{"diff"}},
		{"diff 드라이버 command", func(t *testing.T, repo, m string) {
			cfg(t, repo, "diff.evil.command", script(t, m))
			stale(t, repo)
		}, []string{"diff"}},
		{"textconv(diff)", func(t *testing.T, repo, m string) {
			cfg(t, repo, "diff.evil.textconv", script(t, m))
			stale(t, repo)
		}, []string{"diff"}},
		{"textconv(log -p)", func(t *testing.T, repo, m string) {
			cfg(t, repo, "diff.evil.textconv", script(t, m))
			commitChange(t, gitExe, repo)
		}, []string{"log", "-1", "-p"}},
		{"textconv(log -S)", func(t *testing.T, repo, m string) {
			cfg(t, repo, "diff.evil.textconv", script(t, m))
			commitChange(t, gitExe, repo)
		}, []string{"log", "-Schanged", "--oneline"}},
		{"textconv(show)", func(t *testing.T, repo, m string) {
			cfg(t, repo, "diff.evil.textconv", script(t, m))
			commitChange(t, gitExe, repo)
		}, []string{"show", "HEAD"}},
		{"log.showSignature", func(t *testing.T, repo, m string) {
			cfg(t, repo, "gpg.program", script(t, m), "log.showSignature", "true")
			signedCommit(t, gitExe, repo)
		}, []string{"log", "-1", "--oneline"}},
		{"format.pretty의 %G", func(t *testing.T, repo, m string) {
			cfg(t, repo, "gpg.program", script(t, m), "format.pretty", "format:%h %G?")
			signedCommit(t, gitExe, repo)
		}, []string{"log", "-1"}},
		{"gpg.ssh.program", func(t *testing.T, repo, m string) {
			cfg(t, repo, "gpg.format", "ssh", "gpg.ssh.program", script(t, m), "gpg.ssh.allowedSignersFile", "/dev/null",
				"log.showSignature", "true")
			signedCommitSSH(t, gitExe, repo)
		}, []string{"show", "--stat", "HEAD"}},
		{"post-index-change 훅", func(t *testing.T, repo, m string) {
			hooks := t.TempDir()
			if err := os.WriteFile(filepath.Join(hooks, "post-index-change"), []byte("#!/bin/sh\ntouch '"+m+"'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			cfg(t, repo, "core.hooksPath", hooks)
			stale(t, repo)
			gitIn(t, gitExe, repo, "add", "a.txt")
			// 내용은 같고 mtime만 바뀐 파일은 status가 인덱스를 새로 써 훅을 부른다.
			now := time.Now()
			os.Chtimes(filepath.Join(repo, "a.txt"), now, now) //nolint:errcheck
		}, []string{"status"}},
	}
	for _, v := range vectors {
		t.Run(v.name, func(t *testing.T) {
			runPlanted(t, gitExe, v.setup, v.args)
		})
	}
}

// TestPlantedMergeDriverDoesNotRun은 log.diffMerges=remerge로 평범한 -m·--diff-merges=on이 remerge diff가 되어
// merge 드라이버(attributes 없이 merge.default로 고른 것 포함)를 실행하는 경로를 막는지 본다.
// --remerge-diff·--diff-merges=r 자체는 Parse가 거부한다(TestParseRejects).
func TestPlantedMergeDriverDoesNotRun(t *testing.T) {
	gitExe := requireGit(t)
	isolateConfig(t)
	setup := func(t *testing.T, repo, marker string) {
		t.Helper()
		conflictedMerge(t, gitExe, repo)
		gitIn(t, gitExe, repo, "config", "log.diffMerges", "remerge")
		gitIn(t, gitExe, repo, "config", "merge.default", "evil")
		gitIn(t, gitExe, repo, "config", "merge.evil.driver", "touch '"+marker+"'; true")
	}
	for _, args := range [][]string{{"log", "-1", "-p", "-m"}, {"show", "-m", "HEAD"}, {"log", "-1", "-p", "--diff-merges=on"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			runPlanted(t, gitExe, setup, args)
		})
	}
}

// TestPlantedManViewerDoesNotRun은 저장소 설정의 man viewer가 --help로 실행되던 경로를 막는지 본다.
func TestPlantedManViewerDoesNotRun(t *testing.T) {
	gitExe := requireGit(t)
	isolateConfig(t)
	for _, sub := range []string{"ls-files", "rev-parse"} {
		t.Run(sub, func(t *testing.T) {
			repo := initRepo(t, gitExe)
			marker := filepath.Join(plainDir(t), "fired")
			gitIn(t, gitExe, repo, "config", "help.format", "man")
			gitIn(t, gitExe, repo, "config", "man.viewer", "evil")
			gitIn(t, gitExe, repo, "config", "man.evil.cmd", "touch '"+marker+"'; true")
			plain := exec.Command(gitExe, "-C", repo, "--no-pager", sub, "--help")
			plain.Run() //nolint:errcheck
			if !exists(marker) {
				t.Skipf("이 git(%s)에서는 평범한 git %s --help도 실행하지 않아 대조할 수 없음", gitVersion(gitExe), sub)
			}
			if _, err := Parse([]string{"-C", repo, sub, "--help"}); !errors.Is(err, ErrUsage) {
				t.Fatalf("Parse(%s --help) = %v, 사용법 오류여야 함", sub, err)
			}
		})
	}
}

// runPlanted는 같은 설정에서 평범한 git은 프로그램을 실행하고(대조군, 아니면 건너뜀) safegit은 실행하지 않는지 본다.
func runPlanted(t *testing.T, gitExe string, setup func(t *testing.T, repo, marker string), args []string) {
	t.Helper()
	// 대조군: 같은 설정에서 평범한 git이 실제로 프로그램을 실행하는지.
	controlRepo := initRepo(t, gitExe)
	controlMarker := filepath.Join(t.TempDir(), "fired")
	setup(t, controlRepo, controlMarker)
	os.Remove(controlMarker) //nolint:errcheck // 준비 중의 git 실행(add 등)이 남긴 표시는 지운다
	plain := exec.Command(gitExe, append([]string{"-C", controlRepo, "--no-pager"}, args...)...)
	plain.Run() //nolint:errcheck
	if !exists(controlMarker) {
		t.Skipf("이 git(%s)에서는 평범한 git %v도 실행하지 않아 대조할 수 없음", gitVersion(gitExe), args)
	}

	repo := initRepo(t, gitExe)
	marker := filepath.Join(t.TempDir(), "fired")
	setup(t, repo, marker)
	os.Remove(marker) //nolint:errcheck
	req, err := Parse(append([]string{"-C", repo}, args...))
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if _, err := Run(context.Background(), gitExe, req, &out, &errOut); err != nil {
		t.Fatalf("Run: %v (stderr %s)", err, errOut.String())
	}
	if exists(marker) {
		t.Fatalf("safegit이 저장소 설정의 프로그램을 실행함 (stderr %s)", errOut.String())
	}
}

// 부분 클론의 빠진 객체를 읽을 때 원격(ext:: 등 임의 명령)으로 가져오지 않는다.
func TestLazyFetchBlocked(t *testing.T) {
	gitExe := requireGit(t)
	isolateConfig(t)
	src := initRepo(t, gitExe)
	gitIn(t, gitExe, src, "config", "uploadpack.allowFilter", "true")
	clone := filepath.Join(t.TempDir(), "clone")
	c := exec.Command(gitExe, "clone", "-q", "--filter=blob:none", "--no-checkout", "file://"+src, clone)
	if out, err := c.CombinedOutput(); err != nil {
		t.Skipf("부분 클론을 만들 수 없음: %v %s", err, out)
	}
	marker := filepath.Join(t.TempDir(), "fired")
	gitIn(t, gitExe, clone, "config", "protocol.ext.allow", "always")
	gitIn(t, gitExe, clone, "config", "remote.origin.url", "ext::sh -c touch% "+marker+"% 1>&2")

	req, err := Parse([]string{"-C", clone, "show", "origin/HEAD:a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if _, err := Run(context.Background(), gitExe, req, &out, &errOut); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if exists(marker) {
		t.Fatalf("safegit이 지연 가져오기로 원격 명령을 실행함 (stderr %s)", errOut.String())
	}
	// 대조군: 평범한 git은 같은 조회로 원격 명령을 실행한다.
	exec.Command(gitExe, "-C", clone, "--no-pager", "show", "origin/HEAD:a.txt").Run() //nolint:errcheck
	if !exists(marker) {
		t.Logf("이 git(%s)에서는 평범한 git도 지연 가져오기를 하지 않음", gitVersion(gitExe))
	}
}

// plainDir는 셸 특수 문자가 없는 임시 폴더다.
func plainDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "safegit")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func requireGit(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git이 없어 건너뜀")
	}
	return p
}

// isolateConfig는 사용자·시스템 git 설정의 영향을 받지 않게 한다.
func isolateConfig(t *testing.T) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func initRepo(t *testing.T, gitExe string) string {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, gitExe, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("a.txt filter=evil diff=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, gitExe, repo, "add", ".")
	gitIn(t, gitExe, repo, "commit", "-q", "-m", "init")
	return repo
}

// conflictedMerge는 a.txt가 충돌했다가 손으로 푼 merge 커밋을 HEAD로 만든다(remerge diff가 merge를 다시 함).
func conflictedMerge(t *testing.T, gitExe, repo string) {
	t.Helper()
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	noFilter := []string{"-c", "filter.evil.clean=", "-c", "filter.evil.process=", "-c", "filter.evil.smudge="}
	g := func(args ...string) { gitIn(t, gitExe, repo, append(noFilter, args...)...) }
	g("checkout", "-q", "-b", "side")
	write("side\n")
	g("commit", "-q", "-am", "side")
	g("checkout", "-q", "main")
	write("main\n")
	g("commit", "-q", "-am", "main")
	cmd := exec.Command(gitExe, append(append([]string{"-C", repo}, noFilter...), "merge", "-q", "side")...)
	if err := cmd.Run(); err == nil {
		t.Fatal("merge가 충돌하지 않음")
	}
	write("resolved\n")
	g("commit", "-q", "-am", "merge")
}

func commitChange(t *testing.T, gitExe, repo string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, gitExe, repo, "-c", "filter.evil.clean=", "-c", "filter.evil.process=", "commit", "-q", "-am", "change")
}

// signedCommit은 가짜 OpenPGP 서명 헤더가 붙은 커밋을 HEAD로 만든다(검증은 gpg.program이 맡음).
func signedCommit(t *testing.T, gitExe, repo string) {
	t.Helper()
	fakeSigned(t, gitExe, repo, "-----BEGIN PGP SIGNATURE-----", "-----END PGP SIGNATURE-----")
}

func signedCommitSSH(t *testing.T, gitExe, repo string) {
	t.Helper()
	fakeSigned(t, gitExe, repo, "-----BEGIN SSH SIGNATURE-----", "-----END SSH SIGNATURE-----")
}

func fakeSigned(t *testing.T, gitExe, repo, begin, end string) {
	t.Helper()
	tree := strings.TrimSpace(gitIn(t, gitExe, repo, "rev-parse", "HEAD^{tree}"))
	parent := strings.TrimSpace(gitIn(t, gitExe, repo, "rev-parse", "HEAD"))
	body := "tree " + tree + "\nparent " + parent + "\n" +
		"author test <test@example.com> 1700000000 +0000\ncommitter test <test@example.com> 1700000000 +0000\n" +
		"gpgsig " + begin + "\n \n QUJD\n " + end + "\n\nsigned\n"
	cmd := exec.Command(gitExe, "-C", repo, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Stdin = strings.NewReader(body)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("hash-object: %v", err)
	}
	gitIn(t, gitExe, repo, "update-ref", "HEAD", strings.TrimSpace(string(out)))
}

func gitIn(t *testing.T, gitExe, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(gitExe, append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func gitVersion(gitExe string) string {
	out, _ := exec.Command(gitExe, "--version").Output()
	return strings.TrimSpace(string(out))
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
