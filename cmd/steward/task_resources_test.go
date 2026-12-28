package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

// taskResourceEnv는 워커 저장소(app)와 다른 경로의 저장소 B를 만들고 둘 다 설정 projects에 등록한다.
// B는 generated/만 작업 쓰기 범위(taskWritePaths)로 승인한다.
func taskResourceEnv(t *testing.T) (repo, b, bin string) {
	t.Helper()
	wt, bin := workerEnv(t)
	repo = filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b = filepath.Join(root, "repo-b")
	for _, d := range []string{filepath.Join(b, "docs"), filepath.Join(b, "generated")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", b},
		{"-C", b, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	writeTestConfig(t, `{"projects": [{"id": "app", "path": "`+repo+`"}, {"id": "b", "path": "`+b+`", "taskWritePaths": ["generated"]}]}`)
	return repo, b, bin
}

func readWorker(t *testing.T, slug string) state.Worker {
	t.Helper()
	list, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorkers()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list {
		if w.Slug == slug {
			return w
		}
	}
	t.Fatalf("워커 %s 없음", slug)
	return state.Worker{}
}

// TestWtCreateProject는 worktree를 등록된 프로젝트에 묶는지 본다(--project 또는 저장소 루트가 같을 때 자동).
func TestWtCreateProject(t *testing.T) {
	repo, b, _ := taskResourceEnv(t)
	if code, _, stderr := runApp("", "wt", "create", "auto", "--repo", repo); code != exitOK {
		t.Fatalf("wt create --repo: %s", stderr)
	}
	if code, _, stderr := runApp("", "wt", "create", "inb", "--project", "b"); code != exitOK {
		t.Fatalf("wt create --project: %s", stderr)
	}
	wts, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorktrees()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, w := range wts {
		got[w.Slug] = w.Project + "@" + w.RepoRoot
	}
	if got["auto"] != "app@"+repo || got["inb"] != "b@"+b || got["job"] != "@"+repo {
		t.Fatalf("worktree 프로젝트 = %v", got)
	}
	// 워커 기록은 worktree의 프로젝트를 옮긴다.
	if code, out, stderr := runAt(fixedNow, "worker", "add", "auto", "--cli", "codex"); code != exitOK || !strings.Contains(out, "프로젝트: app") {
		t.Fatalf("worker add = %d %s %s", code, out, stderr)
	}
	if w := readWorker(t, "auto"); w.Project != "app" {
		t.Fatalf("워커 프로젝트 = %q", w.Project)
	}
	if code, _, _ := runApp("", "wt", "create", "x", "--project", "b", "--repo", repo); code != exitUsage {
		t.Fatalf("--project와 --repo = %d", code)
	}
	if code, _, stderr := runApp("", "wt", "create", "x", "--project", "none"); code != exitUsage || !strings.Contains(stderr, "등록된 프로젝트가 아닙니다") {
		t.Fatalf("없는 프로젝트 = %d %s", code, stderr)
	}
	if code, out, stderr := runApp("", "wt", "list", "--project", "b"); code != exitOK || !strings.Contains(out, "inb") {
		t.Fatalf("wt list --project = %d %s %s", code, out, stderr)
	}
}

// TestWorkerAddTaskResources는 작업 리소스를 승인 범위 안에서만 받는지 본다.
func TestWorkerAddTaskResources(t *testing.T) {
	repo, b, _ := taskResourceEnv(t)
	if code, _, stderr := runApp("", "wt", "create", "task", "--repo", repo); code != exitOK {
		t.Fatalf("wt create: %s", stderr)
	}
	outside := t.TempDir()
	cases := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--read", b + "/docs/../docs"}, exitError, ".."},
		{[]string{"--read", outside}, exitError, "등록된 프로젝트"},
		{[]string{"--read", filepath.Join(b, "nope")}, exitError, "있는 경로"},
		{[]string{"--write", filepath.Join(b, "docs")}, exitError, "taskWritePaths 밖"},
		{[]string{"--write", repo}, exitError, "이 작업의 저장소 안"},
		{[]string{"--read", filepath.Join(filepath.Dir(repo), "repo-wt", "task")}, exitError, "worktree 안"},
	}
	for _, c := range cases {
		args := append([]string{"worker", "add", "task", "--cli", "claude"}, c.args...)
		code, _, stderr := runAt(fixedNow, args...)
		if code != c.code || !strings.Contains(stderr, c.want) {
			t.Errorf("%v = %d %s", c.args, code, stderr)
		}
	}
	if code, _, stderr := runAt(fixedNow, "worker", "add", "task", "--cli", "cursor", "--read", b); code != exitUsage || !strings.Contains(stderr, "claude·codex") {
		t.Fatalf("cursor 리소스 = %d %s", code, stderr)
	}
	code, out, stderr := runAt(fixedNow, "worker", "add", "task", "--cli", "claude", "--model", "m", "--read", filepath.Join(b, "docs"), "--write", "~/../.."+"/x")
	if code == exitOK {
		t.Fatalf("..가 든 ~ 경로를 받음: %s", out)
	}
	code, out, stderr = runAt(fixedNow, "worker", "add", "task", "--cli", "claude", "--model", "m", "--read", filepath.Join(b, "docs"), "--write", filepath.Join(b, "generated"))
	if code != exitOK || !strings.Contains(out, "작업 리소스: 읽기 "+filepath.Join(b, "docs")+" (프로젝트 b)") || !strings.Contains(out, "작업 리소스: 쓰기 "+filepath.Join(b, "generated")) {
		t.Fatalf("worker add = %d %s %s", code, out, stderr)
	}
	w := readWorker(t, "task")
	if len(w.Resources) != 2 || w.Resources[0].Access != "read" || w.Resources[1].Project != "b" || w.Project != "app" {
		t.Fatalf("기록 = %+v", w)
	}
	_, out, _ = runApp("", "worker", "list", "--json")
	if !strings.Contains(out, `"resources"`) || !strings.Contains(out, `"project":"app"`) {
		t.Fatalf("worker list --json에 resources 없음: %s", out)
	}
}

// TestWorkerRunTaskResources는 실행할 때 작업 리소스를 지금 설정으로 다시 확인해 claude 명령에 붙이는지 본다.
func TestWorkerRunTaskResources(t *testing.T) {
	repo, b, bin := taskResourceEnv(t)
	if code, _, stderr := runApp("", "wt", "create", "task", "--repo", repo); code != exitOK {
		t.Fatalf("wt create: %s", stderr)
	}
	if code, _, stderr := runAt(fixedNow, "worker", "add", "task", "--cli", "claude", "--model", "m",
		"--read", filepath.Join(b, "docs"), "--write", filepath.Join(b, "generated")); code != exitOK {
		t.Fatalf("worker add: %s", stderr)
	}
	wt := readWorker(t, "task").Worktree
	writeScript(t, bin, "claude", `for a in "$@"; do printf '[%s]\n' "$a"; done`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, now: func() time.Time { return fixedNow }}
		code := a.run(append([]string{"worker", "run", "--cli", "claude", "--dir", wt, "--"}, args...))
		return code, stdout.String(), stderr.String()
	}
	readRule := "Read(/" + filepath.Join(b, "docs") + "/**)"
	code, out, stderr := run("claude", "-p", "작업 지시", "--allowedTools", "Bash(ls)")
	want := "[-p]\n[작업 지시]\n[--allowedTools]\n[Bash(ls)," + readRule + "]\n[--add-dir]\n[" + filepath.Join(b, "generated") + "]\n"
	if code != exitOK || out != want {
		t.Fatalf("headless = %d\n%s\nwant\n%s\nstderr %s", code, out, want, stderr)
	}
	// --allowedTools가 없는 명령(대화형 탭, 허용 도구 없는 headless)에도 읽기 규칙을 끝에 붙인다.
	code, out, stderr = run("claude", "작업 지시")
	if code != exitOK || !strings.HasSuffix(out, "[--allowedTools]\n["+readRule+"]\n") || !strings.Contains(out, "[--add-dir]") {
		t.Fatalf("--allowedTools 없음 = %d %s %s", code, out, stderr)
	}
	// 기록과 다른 CLI로 직접 실행하면 붙이지 않는다.
	writeScript(t, bin, "codex", `for a in "$@"; do printf '[%s]\n' "$a"; done`)
	var cout, cerr bytes.Buffer
	ca := app{stdin: strings.NewReader(""), stdout: &cout, stderr: &cerr, now: func() time.Time { return fixedNow }}
	if code := ca.run([]string{"worker", "run", "--cli", "codex", "--dir", wt, "--slug", "task", "--", "codex", "exec", "작업 지시"}); code != exitOK ||
		strings.Contains(cout.String(), "--add-dir") || !strings.Contains(cerr.String(), "claude 기록이라 codex 실행에") {
		t.Fatalf("CLI 불일치 = %d %s %s", code, cout.String(), cerr.String())
	}
	// dry-run은 붙일 리소스를 보여 준다.
	notes := filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "task.md"), []byte(testStartPromptBody()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_TERMINAL", "")
	code, out, stderr = runStart(func(string) bool { return true }, "task", "--prompt-file", "task.md", "--mode", "terminal", "--dry-run")
	if code != exitOK || !strings.Contains(out, "worker run --cli claude --dir "+wt+" --slug task") {
		t.Fatalf("탭 명령에 --slug 없음: %d %s %s", code, out, stderr)
	}
	code, out, stderr = runStart(nil, "task", "--prompt-file", "task.md", "--mode", "headless", "--dry-run")
	for _, w := range []string{"프로젝트:  app", "작업 리소스: 읽기 " + filepath.Join(b, "docs"), "쓰기: " + filepath.Join(b, "generated"), "읽기: " + readRule, readRule} {
		if code != exitOK || !strings.Contains(out, w) {
			t.Errorf("dry-run에 %q 없음: %d\n%s\n%s", w, code, out, stderr)
		}
	}
	// 같은 worktree에 워커 기록이 여럿이면 slug 없이 실행할 때 어느 작업 리소스인지 몰라 붙이지 않는다.
	if code, _, stderr := runAt(fixedNow, "worker", "add", "other", "--cli", "claude", "--worktree", wt); code != exitOK {
		t.Fatalf("worker add other: %s", stderr)
	}
	code, out, stderr = run("claude", "-p", "작업 지시", "--allowedTools", "Bash(ls)")
	if code != exitOK || strings.Contains(out, "Read(") || strings.Contains(out, "--add-dir") || !strings.Contains(stderr, "기록이 여럿이라") {
		t.Fatalf("여러 기록 = %d %s %s", code, out, stderr)
	}
	// --slug로 고르면 그 기록의 리소스를 붙인다(worker start terminal 탭이 이렇게 부름).
	var stdout, errb bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &errb, now: func() time.Time { return fixedNow }}
	code = a.run([]string{"worker", "run", "--cli", "claude", "--dir", wt, "--slug", "task", "--", "claude", "-p", "작업 지시", "--allowedTools=Bash(ls)"})
	if code != exitOK || !strings.Contains(stdout.String(), "[--allowedTools=Bash(ls),"+readRule+"]") || !strings.Contains(stdout.String(), "[--add-dir]") {
		t.Fatalf("--slug = %d %s %s", code, stdout.String(), errb.String())
	}
	if code := (app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &errb}).run([]string{"worker", "run", "--cli", "claude", "--dir", wt, "--slug", "Bad", "--", "claude", "작업 지시"}); code != exitUsage {
		t.Fatalf("잘못된 --slug = %d", code)
	}
	if code, _, stderr := runApp("", "worker", "remove", "other", "--force"); code != exitOK {
		t.Fatalf("remove other: %s", stderr)
	}
	// 승인을 거두면(설정에서 b 등록 해제) 실행 때 빼고 경고한다(넓히는 쪽으로 실패하지 않음).
	writeTestConfig(t, `{"projects": [{"id": "app", "path": "`+repo+`"}]}`)
	code, out, stderr = run("claude", "-p", "작업 지시", "--allowedTools", "Bash(ls)")
	if code != exitOK || strings.Contains(out, "Read(") || strings.Contains(out, "--add-dir") || strings.Count(stderr, "이번 실행에서 뺌") != 2 {
		t.Fatalf("승인 해제 = %d %s %s", code, out, stderr)
	}
}
