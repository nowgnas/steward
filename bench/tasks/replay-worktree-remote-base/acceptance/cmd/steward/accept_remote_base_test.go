package main_test

// 이 파일은 steward-bench replay 과제 replay-worktree-remote-base의 수용 테스트다. 채점 때 cmd/steward에
// 덮어써서 돌린다. 구현 세부(내부 함수·타입 이름, git 인자, 출력 칸 맞춤)에 묶이지 않도록 작업 폴더의
// steward를 빌드해 CLI로만 확인한다. 기대 동작은 기준 해답(steward 049cd15)을 실제로 돌린 결과에서 뽑았다.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type acceptEnv struct {
	t     *testing.T
	root  string
	bin   string
	env   []string
	state string
	cfg   string
}

// newAcceptEnv는 작업 폴더의 steward를 빌드하고, 사용자 설정·상태·git 설정과 섞이지 않는 환경을 만든다.
func newAcceptEnv(t *testing.T) *acceptEnv {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin", "steward")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("steward 빌드 실패: %v\n%s", err, out)
	}
	e := &acceptEnv{t: t, root: root, bin: bin,
		state: filepath.Join(root, "state"), cfg: filepath.Join(root, "config.json")}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "STEWARD_") || strings.HasPrefix(name, "XDG_") || strings.HasPrefix(name, "GIT_") ||
			name == "HOME" || name == "GCM_INTERACTIVE" {
			continue
		}
		e.env = append(e.env, kv)
	}
	e.env = append(e.env, "HOME="+home, "STEWARD_STATE_DIR="+e.state, "STEWARD_CONFIG="+e.cfg,
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	e.config("")
	return e
}

// config는 worktreeDir를 실행 폴더 아래로 두고, worktreeBase가 비지 않으면 함께 쓴다.
func (e *acceptEnv) config(worktreeBase string) {
	e.t.Helper()
	c := map[string]string{"worktreeDir": filepath.Join(e.root, "wts")}
	if worktreeBase != "" {
		c["worktreeBase"] = worktreeBase
	}
	data, err := json.Marshal(c)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(e.cfg, data, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *acceptEnv) git(dir string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Env = e.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

type acceptStewardResult struct {
	code           int
	stdout, stderr string
	elapsed        time.Duration
}

// pipeGrace는 steward가 끝난 뒤 출력 파이프가 닫히기를 기다리는 시간이다.
const acceptPipeGrace = 2 * time.Second

// steward는 빌드한 steward를 실행한다. limit 안에 끝나지 않거나, steward가 끝난 뒤에도 자식이 출력 파이프를
// 잡고 있으면(종료 코드와 상관없이) 테스트를 실패시킨다.
func (e *acceptEnv) steward(limit time.Duration, extraEnv []string, args ...string) acceptStewardResult {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.bin, args...)
	cmd.Dir = e.root
	cmd.Env = append(append([]string{}, e.env...), extraEnv...)
	cmd.WaitDelay = acceptPipeGrace
	// exec이 만드는 파이프는 종료 코드가 0이 아니면 ErrWaitDelay를 알려 주지 않으므로, 파이프를 직접 만들어 EOF를 본다.
	outR, outW, err := os.Pipe()
	if err != nil {
		e.t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		e.t.Fatal(err)
	}
	defer outR.Close()
	defer errR.Close()
	cmd.Stdout, cmd.Stderr = outW, errW
	start := time.Now()
	err = cmd.Start()
	outW.Close()
	errW.Close()
	if err != nil {
		e.t.Fatalf("steward %v 실행 실패: %v", args, err)
	}
	var stdout, stderr strings.Builder
	outDone, errDone := acceptDrain(outR, &stdout), acceptDrain(errR, &stderr)
	err = cmd.Wait()
	r := acceptStewardResult{elapsed: time.Since(start)}
	held := false
	grace := time.NewTimer(acceptPipeGrace)
	defer grace.Stop()
	for _, done := range []<-chan struct{}{outDone, errDone} {
		select {
		case <-done:
		case <-grace.C:
			held = true
			outR.Close()
			errR.Close()
			<-done
		}
	}
	r.stdout, r.stderr = stdout.String(), stderr.String()
	if ctx.Err() != nil {
		e.t.Fatalf("steward %v가 %s 안에 끝나지 않음\nstdout=%s\nstderr=%s", args, limit, r.stdout, r.stderr)
	}
	if held {
		e.t.Fatalf("steward %v가 끝난 뒤 %s가 지나도 자식이 출력 파이프를 잡고 있음(err=%v)\nstdout=%s\nstderr=%s",
			args, acceptPipeGrace, err, r.stdout, r.stderr)
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		r.code = exitErr.ExitCode()
	} else if err != nil {
		e.t.Fatalf("steward %v 실행 실패: %v", args, err)
	}
	return r
}

// drain은 r을 EOF(또는 r이 닫힐 때)까지 w에 복사하고, 끝나면 돌려준 채널을 닫는다.
func acceptDrain(r io.Reader, w io.Writer) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(w, r)
	}()
	return done
}

// remoteClone은 bare 원격과 그 클론을 만들고, 클론을 받은 뒤 원격에만 커밋을 하나 더 올린다.
// old는 클론의 로컬 main(= 클론 시점 origin/main), latest는 원격의 최신 main이다.
func (e *acceptEnv) remoteClone() (clone, old, latest string) {
	e.t.Helper()
	dir := e.t.TempDir()
	src, bare := filepath.Join(dir, "src"), filepath.Join(dir, "origin.git")
	clone = filepath.Join(dir, "clone")
	e.git(dir, "init", "-q", "-b", "main", src)
	e.git(src, "commit", "-q", "--allow-empty", "-m", "init")
	e.git(dir, "clone", "-q", "--bare", src, bare)
	e.git(dir, "clone", "-q", bare, clone)
	old = e.git(clone, "rev-parse", "main")
	e.git(src, "commit", "-q", "--allow-empty", "-m", "remote only")
	latest = e.git(src, "rev-parse", "HEAD")
	e.git(src, "push", "-q", bare, "main")
	return clone, old, latest
}

type acceptCreateJSON struct {
	Path       string   `json:"path"`
	BaseRef    string   `json:"baseRef"`
	BaseCommit string   `json:"baseCommit"`
	Fetched    *bool    `json:"fetched"`
	Warnings   []string `json:"warnings"`
}

// create는 wt create --json을 실행해 성공을 확인하고 결과를 돌려준다.
func (e *acceptEnv) create(repo, slug string, extra ...string) acceptCreateJSON {
	e.t.Helper()
	args := append([]string{"wt", "create", slug, "--repo", repo, "--json"}, extra...)
	r := e.steward(time.Minute, nil, args...)
	if r.code != 0 {
		e.t.Fatalf("%v: code=%d\nstdout=%s\nstderr=%s", args, r.code, r.stdout, r.stderr)
	}
	var res acceptCreateJSON
	if err := json.Unmarshal([]byte(r.stdout), &res); err != nil {
		e.t.Fatalf("%v: JSON이 아님: %v\n%s", args, err, r.stdout)
	}
	if res.Fetched == nil {
		e.t.Fatalf("%v: JSON에 fetched가 없음: %s", args, r.stdout)
	}
	return res
}

// expect는 생성 결과의 기준 ref·커밋·fetch 여부와, 만든 worktree가 실제로 그 커밋에서 시작했는지 본다.
func (e *acceptEnv) expect(label string, res acceptCreateJSON, ref, commit string, fetched bool) {
	e.t.Helper()
	if res.BaseRef != ref || res.BaseCommit != commit || *res.Fetched != fetched {
		e.t.Errorf("%s: baseRef=%q baseCommit=%s fetched=%v, want %q %s %v", label, res.BaseRef, res.BaseCommit, *res.Fetched, ref, commit, fetched)
	}
	if head := e.git(res.Path, "rev-parse", "HEAD"); head != commit {
		e.t.Errorf("%s: worktree HEAD=%s, want %s", label, head, commit)
	}
}

// 기본값(remote)은 원격 최신에서 만들고, 로컬 main과 메인 체크아웃은 움직이지 않는다.
func TestAcceptWtCreateUsesLatestRemote(t *testing.T) {
	e := newAcceptEnv(t)
	clone, old, latest := e.remoteClone()
	res := e.create(clone, "remote")
	e.expect("기본 remote", res, "origin/main", latest, true)
	if len(res.Warnings) != 0 {
		t.Errorf("fetch가 성공하면 경고가 없어야 함: %v", res.Warnings)
	}
	if got := e.git(clone, "rev-parse", "main"); got != old {
		t.Errorf("로컬 main이 움직임: %s, want %s", got, old)
	}
	if got := e.git(clone, "rev-parse", "HEAD"); got != old {
		t.Errorf("메인 체크아웃 HEAD가 움직임: %s, want %s", got, old)
	}
	if status := e.git(clone, "status", "--porcelain"); status != "" {
		t.Errorf("메인 체크아웃이 바뀜: %s", status)
	}

	r := e.steward(time.Minute, nil, "wt", "create", "remote-text", "--repo", clone)
	if r.code != 0 || !strings.Contains(r.stdout, "origin/main") {
		t.Errorf("텍스트 출력에 쓴 기준 ref가 있어야 함: code=%d\nstdout=%s\nstderr=%s", r.code, r.stdout, r.stderr)
	}
}

// --base-from이 설정 worktreeBase보다 우선하고, local은 fetch하지 않는다. 잘못된 값은 거부한다.
func TestAcceptWtCreateBaseFromPriority(t *testing.T) {
	e := newAcceptEnv(t)
	for i, tc := range []struct{ cfg, flag, want string }{
		{"", "", "remote"},
		{"remote", "", "remote"},
		{"local", "", "local"},
		{"remote", "local", "local"},
		{"local", "remote", "remote"},
		{"", "local", "local"},
	} {
		label := "설정=" + tc.cfg + " 플래그=" + tc.flag
		slug := "job-" + strconv.Itoa(i)
		clone, old, latest := e.remoteClone()
		e.config(tc.cfg)
		var extra []string
		if tc.flag != "" {
			extra = []string{"--base-from", tc.flag}
		}
		res := e.create(clone, slug, extra...)
		if tc.want == "remote" {
			e.expect(label, res, "origin/main", latest, true)
			continue
		}
		e.expect(label, res, "main", old, false)
		if got := e.git(clone, "rev-parse", "refs/remotes/origin/main"); got != old {
			t.Errorf("%s: local 모드는 fetch하지 않아야 함(origin/main=%s, want %s)", label, got, old)
		}
	}

	clone, _, _ := e.remoteClone()
	e.config("")
	if r := e.steward(time.Minute, nil, "wt", "create", "bad-flag", "--repo", clone, "--base-from", "bad"); r.code != 2 {
		t.Errorf("--base-from bad는 사용법 오류(2)여야 함: code=%d stderr=%s", r.code, r.stderr)
	}
	e.config("other")
	if r := e.steward(time.Minute, nil, "wt", "create", "bad-config", "--repo", clone); r.code != 1 {
		t.Errorf("worktreeBase \"other\"는 설정 오류(1)여야 함: code=%d stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	} else if !strings.Contains(r.stderr, "worktreeBase") {
		t.Errorf("설정 오류에 키 이름이 있어야 함: %s", r.stderr)
	}
	if _, err := os.Stat(filepath.Join(e.root, "wts", "bad-flag")); err == nil {
		t.Error("거부한 요청이 worktree를 만듦(bad-flag)")
	}
	if _, err := os.Stat(filepath.Join(e.root, "wts", "bad-config")); err == nil {
		t.Error("거부한 요청이 worktree를 만듦(bad-config)")
	}
}

// fetch가 실패하면 받아 둔 origin/<기준>으로, 그것도 없으면 로컬 기준으로 만들고 경고를 남긴다.
func TestAcceptWtCreateFetchFallback(t *testing.T) {
	e := newAcceptEnv(t)

	clone, _, latest := e.remoteClone()
	e.git(clone, "fetch", "-q", "origin")
	e.git(clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	res := e.create(clone, "cached")
	e.expect("받아 둔 origin/main", res, "origin/main", latest, false)
	if len(res.Warnings) == 0 {
		t.Error("fetch 실패를 경고로 남겨야 함(JSON warnings)")
	}
	r := e.steward(time.Minute, nil, "wt", "create", "cached-text", "--repo", clone)
	if r.code != 0 || r.stderr == "" {
		t.Errorf("텍스트 모드도 fetch 실패를 stderr에 알려야 함: code=%d\nstdout=%s\nstderr=%s", r.code, r.stdout, r.stderr)
	}

	clone, old, _ := e.remoteClone()
	e.git(clone, "update-ref", "-d", "refs/remotes/origin/main")
	e.git(clone, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	res = e.create(clone, "local-only")
	e.expect("원격 추적 ref 없음", res, "main", old, false)
	if len(res.Warnings) == 0 {
		t.Error("fetch 실패를 경고로 남겨야 함(JSON warnings)")
	}
}

// linked worktree 안에서 실행해도 메인 저장소에서 메인 저장소 설정으로 fetch한다.
func TestAcceptWtCreateFromLinkedWorktree(t *testing.T) {
	e := newAcceptEnv(t)
	clone, old, latest := e.remoteClone()
	linked := filepath.Join(t.TempDir(), "linked")
	e.git(clone, "worktree", "add", "-q", "-b", "linked", linked, old)
	e.git(clone, "config", "extensions.worktreeConfig", "true")
	// remote.origin.url은 여러 값이라 첫 값(메인 설정)이 쓰이므로, 한 값만 쓰는 uploadpack으로 linked 설정을 깨뜨린다.
	e.git(linked, "config", "--worktree", "remote.origin.uploadpack", filepath.Join(t.TempDir(), "missing-upload-pack"))
	res := e.create(linked, "from-linked")
	e.expect("linked worktree에서", res, "origin/main", latest, true)
	if got := e.git(clone, "rev-parse", "main"); got != old {
		t.Errorf("로컬 main이 움직임: %s, want %s", got, old)
	}
}

// 끝나지 않는 fetch(자식이 출력 파이프를 잡고 있는 경우 포함)에도 제한 시간 안에 대체 기준으로 만든다.
func TestAcceptWtCreateFetchDoesNotHang(t *testing.T) {
	e := newAcceptEnv(t)
	clone, _, latest := e.remoteClone()
	e.git(clone, "fetch", "-q", "origin")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(t.TempDir(), "fakegit")
	if err := os.MkdirAll(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	pids := filepath.Join(fake, "pids")
	script := "#!/bin/sh\nfor a in \"$@\"; do\n  if [ \"$a\" = fetch ]; then\n" +
		"    sleep 120 &\n    echo $! >> \"$ACCEPT_HANG_PIDS\"\n    echo $$ >> \"$ACCEPT_HANG_PIDS\"\n    exec sleep 120\n" +
		"  fi\ndone\nexec \"$ACCEPT_REAL_GIT\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		data, _ := os.ReadFile(pids)
		for _, f := range strings.Fields(string(data)) {
			if pid, err := strconv.Atoi(f); err == nil {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill()
				}
			}
		}
	})
	path := ""
	for _, kv := range e.env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	extra := []string{"PATH=" + fake + string(os.PathListSeparator) + path,
		"ACCEPT_REAL_GIT=" + realGit, "ACCEPT_HANG_PIDS=" + pids}
	r := e.steward(75*time.Second, extra, "wt", "create", "hang", "--repo", clone, "--json")
	if data, _ := os.ReadFile(pids); len(data) == 0 {
		t.Fatalf("fetch를 실행하지 않음: code=%d stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
	if r.code != 0 {
		t.Fatalf("fetch가 끝나지 않으면 대체 기준으로 만들어야 함: code=%d stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
	var res acceptCreateJSON
	if err := json.Unmarshal([]byte(r.stdout), &res); err != nil || res.Fetched == nil {
		t.Fatalf("JSON: %v\n%s", err, r.stdout)
	}
	e.expect("끝나지 않는 fetch", res, "origin/main", latest, false)
	if len(res.Warnings) == 0 {
		t.Error("fetch 실패를 경고로 남겨야 함(JSON warnings)")
	}
	// 제한 시간은 30초이고, 그 뒤 몇 초 안에 끝나야 한다. 느린 환경을 생각해 위쪽은 15초 여유를 둔다.
	if r.elapsed < 29*time.Second || r.elapsed > 45*time.Second {
		t.Errorf("fetch 제한 시간 30초 뒤 몇 초 안에 끝나야 함: 걸린 시간 %s", r.elapsed.Round(time.Millisecond))
	}
	t.Logf("걸린 시간 %s", r.elapsed.Round(time.Second))
}

// worker start도 --base-from remote|local을 받고, 다른 값은 사용법 오류다.
func TestAcceptWorkerStartBaseFrom(t *testing.T) {
	e := newAcceptEnv(t)
	clone, _, _ := e.remoteClone()
	e.create(clone, "job")
	if r := e.steward(time.Minute, nil, "worker", "add", "job", "--cli", "codex"); r.code != 0 {
		t.Fatalf("worker add: code=%d stderr=%s", r.code, r.stderr)
	}
	notes := filepath.Join(e.state, "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(notes, "job.md")
	if err := os.WriteFile(prompt, []byte("작업 지시문\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []string{"remote", "local"} {
		e.config(cfg)
		for _, flag := range []string{"remote", "local"} {
			r := e.steward(time.Minute, nil, "worker", "start", "job", "--prompt-file", prompt, "--dry-run", "--base-from", flag)
			if r.code != 0 {
				t.Errorf("설정=%s --base-from %s: code=%d stderr=%s", cfg, flag, r.code, r.stderr)
			}
		}
	}
	if r := e.steward(time.Minute, nil, "worker", "start", "job", "--prompt-file", prompt, "--dry-run", "--base-from", "bad"); r.code != 2 {
		t.Errorf("worker start --base-from bad는 사용법 오류(2)여야 함: code=%d stderr=%s", r.code, r.stderr)
	}
	e.config("other")
	if r := e.steward(time.Minute, nil, "worker", "start", "job", "--prompt-file", prompt, "--dry-run"); r.code != 1 {
		t.Errorf("worker start: worktreeBase \"other\"는 설정 오류(1)여야 함: code=%d stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	} else if !strings.Contains(r.stderr, "worktreeBase") {
		t.Errorf("worker start 설정 오류에 키 이름이 있어야 함: %s", r.stderr)
	}
}

// worker start는 --base-from을 받아도 기존 worktree에서 워커를 띄우고, worktree를 다시 만들지 않는다.
// 원격이 앞서 나가도 worktree의 커밋·작업 중 파일·기록은 그대로다.
func TestAcceptWorkerStartKeepsWorktree(t *testing.T) {
	e := newAcceptEnv(t)
	clone, _, _ := e.remoteClone()
	res := e.create(clone, "job")
	e.git(res.Path, "commit", "-q", "--allow-empty", "-m", "worker commit")
	head := e.git(res.Path, "rev-parse", "HEAD")
	marker := filepath.Join(res.Path, "in-progress.txt")
	if err := os.WriteFile(marker, []byte("작업 중\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 원격만 한 커밋 더 나가게 한다. worktree를 다시 만들면 이 커밋에서 시작해 차이가 드러난다.
	src := filepath.Join(filepath.Dir(clone), "src")
	e.git(src, "commit", "-q", "--allow-empty", "-m", "remote newer")
	e.git(src, "push", "-q", filepath.Join(filepath.Dir(clone), "origin.git"), "main")
	recPath := filepath.Join(e.state, "worktrees.json")
	recBefore := acceptCoreRecords(t, recPath)
	if !strings.Contains(recBefore, res.Path) {
		t.Fatalf("worktrees.json에 만든 worktree 기록이 없음:\n%s", recBefore)
	}
	listBefore := e.git(clone, "worktree", "list", "--porcelain")

	if r := e.steward(time.Minute, nil, "worker", "add", "job", "--cli", "codex"); r.code != 0 {
		t.Fatalf("worker add: code=%d stderr=%s", r.code, r.stderr)
	}
	notes := filepath.Join(e.state, "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(notes, "job.md")
	if err := os.WriteFile(prompt, []byte("작업 지시문\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	script := "#!/bin/sh\npwd >> \"$ACCEPT_RAN\"\necho worker-ok\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := ""
	for _, kv := range e.env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	extra := []string{"PATH=" + bin + string(os.PathListSeparator) + path, "ACCEPT_RAN=" + ran}

	for _, flag := range []string{"remote", "local"} {
		e.config("remote")
		r := e.steward(time.Minute, extra, "worker", "start", "job", "--prompt-file", prompt, "--base-from", flag)
		if r.code != 0 {
			t.Fatalf("worker start --base-from %s: code=%d stdout=%s stderr=%s", flag, r.code, r.stdout, r.stderr)
		}
		if got := e.git(res.Path, "rev-parse", "HEAD"); got != head {
			t.Errorf("--base-from %s: worktree HEAD=%s, want %s(다시 만들지 않아야 함)", flag, got, head)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Errorf("--base-from %s: worktree의 작업 중 파일이 사라짐: %v", flag, err)
		}
		if got := e.git(clone, "worktree", "list", "--porcelain"); got != listBefore {
			t.Errorf("--base-from %s: worktree 목록이 바뀜\n%s\nwant\n%s", flag, got, listBefore)
		}
		if got := acceptCoreRecords(t, recPath); got != recBefore {
			t.Errorf("--base-from %s: worktree 기록의 핵심 필드가 바뀜\n%s\nwant\n%s", flag, got, recBefore)
		}
	}
	data, err := os.ReadFile(ran)
	if err != nil {
		t.Fatalf("워커를 실행하지 않음: %v", err)
	}
	dirs := strings.Fields(string(data))
	if len(dirs) != 2 {
		t.Fatalf("워커를 두 번 실행해야 함: %q", dirs)
	}
	for _, d := range dirs {
		if real, err := filepath.EvalSymlinks(d); err != nil || real != res.Path {
			t.Errorf("워커가 기존 worktree에서 실행되지 않음: %s, want %s", d, res.Path)
		}
	}
}

// acceptCoreRecords는 worktrees.json의 기록마다 다시 만들면 바뀌는 핵심 필드(slug·branch·path·repoRoot·baseCommit)만
// 뽑아 비교용 문자열로 돌려준다. 계약은 "worktree를 다시 만들지 않는다"라서, 그 밖의 필드(예: 예전 기록에 기준 ref를
// 채워 넣는 것)는 바뀌어도 된다.
func acceptCoreRecords(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Worktrees []map[string]any `json:"worktrees"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("worktrees.json: %v\n%s", err, data)
	}
	var b strings.Builder
	for _, rec := range doc.Worktrees {
		for _, k := range []string{"slug", "branch", "path", "repoRoot", "baseCommit"} {
			b.WriteString(k + "=" + fmt.Sprint(rec[k]) + " ")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// 기준 ref가 없던 예전 worktree 기록도 읽혀, 그 worktree에서 워커를 실행할 수 있다.
func TestAcceptOldWorktreeRecord(t *testing.T) {
	e := newAcceptEnv(t)
	clone, _, _ := e.remoteClone()
	res := e.create(clone, "old")
	recPath := filepath.Join(e.state, "worktrees.json")
	data, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("worktrees.json: %v\n%s", err, data)
	}
	list, ok := doc["worktrees"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("worktrees.json에 기록이 하나 있어야 함: %s", data)
	}
	// 예전 기록에 있던 키만 남긴다.
	keep := map[string]bool{"slug": true, "branch": true, "path": true, "repoRoot": true, "base": true, "baseCommit": true, "createdAt": true}
	rec := list[0].(map[string]any)
	for k := range rec {
		if !keep[k] {
			delete(rec, k)
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recPath, out, 0o600); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\necho worker-ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := ""
	for _, kv := range e.env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	extra := []string{"PATH=" + bin + string(os.PathListSeparator) + path}
	r := e.steward(time.Minute, extra, "worker", "run", "--cli", "codex", "--dir", res.Path, "--", "codex")
	if r.code != 0 || !strings.Contains(r.stdout, "worker-ok") {
		t.Errorf("예전 기록의 worktree에서 worker run: code=%d stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
	if r := e.steward(time.Minute, nil, "wt", "list", "--repo", clone, "--json"); r.code != 0 || !strings.Contains(r.stdout, res.Path) {
		t.Errorf("예전 기록으로 wt list: code=%d stdout=%s stderr=%s", r.code, r.stdout, r.stderr)
	}
}
