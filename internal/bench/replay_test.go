package bench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// replayRepo는 replay 과제용 작은 원본 저장소를 만든다. base 커밋은 Double이 틀렸고(재현 테스트 없음),
// solution 커밋은 Double을 고치고 수용 테스트·README·실행 파일·삭제 파일을 함께 바꾼다.
func replayRepo(t *testing.T) (repo, base, solution string) {
	t.Helper()
	repo = t.TempDir()
	write := func(rel, body string, perm os.FileMode) {
		t.Helper()
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), perm); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := git(repo, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	run("init", "-q", "-b", "main")
	run("config", "user.name", "t")
	run("config", "user.email", "t@example.invalid")
	run("config", "commit.gpgsign", "false")
	write("go.mod", "module example.com/calc\n\ngo 1.21\n", 0o644)
	write("calc/calc.go", "package calc\n\n// Double은 두 배를 돌려준다.\nfunc Double(n int) int { return n + 1 }\n", 0o644)
	write("calc/calc_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestExisting(t *testing.T) {}\n", 0o644)
	write("old.txt", "지울 파일\n", 0o644)
	run("add", "-A")
	run("commit", "-q", "-m", "base")
	base = run("rev-parse", "HEAD")
	write("calc/calc.go", "package calc\n\n// Double은 두 배를 돌려준다.\nfunc Double(n int) int { return n * 2 }\n", 0o644)
	write("calc/calc_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestExisting(t *testing.T) {}\n\nfunc TestDouble(t *testing.T) {\n\tif Double(3) != 6 {\n\t\tt.Fatal(Double(3))\n\t}\n}\n", 0o644)
	write("README.md", "calc\n", 0o644)
	write("tool.sh", "#!/bin/sh\necho ok\n", 0o755)
	run("rm", "-q", "old.txt")
	run("add", "-A")
	run("commit", "-q", "-m", "fix Double")
	solution = run("rev-parse", "HEAD")
	// 해답 뒤 커밋은 작업 폴더에 보이면 안 된다(이력을 옮기지 않는지 확인용).
	write("calc/later.go", "package calc\n", 0o644)
	run("add", "-A")
	run("commit", "-q", "-m", "later")
	return repo, base, solution
}

// replayTask는 replayRepo를 source로 쓰는 replay 과제 폴더를 tasks 아래에 만들고 읽는다.
func replayTask(t *testing.T, repo, base, solution string, withHidden bool) Task {
	t.Helper()
	root := t.TempDir()
	d := filepath.Join(root, "replay-double")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{"kind":"bug","title":"Double 고치기","source":{"repo":"` + repo + `","base":"` + base + `","solution":"` + solution +
		`","acceptance":["calc/calc_test.go"],"acceptTests":["TestDouble"],"testPackages":["./calc"]}}`
	if err := os.WriteFile(filepath.Join(d, "task.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "prompt.md"), []byte("Double이 두 배를 돌려주게 고쳐 주세요."), 0o644); err != nil {
		t.Fatal(err)
	}
	if withHidden {
		h := filepath.Join(d, "hidden", "calc")
		if err := os.MkdirAll(h, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "package calc\n\nimport \"testing\"\n\nfunc TestHiddenNegative(t *testing.T) {\n\tif Double(-2) != -4 {\n\t\tt.Fatal(Double(-2))\n\t}\n}\n"
		if err := os.WriteFile(filepath.Join(h, "hidden_test.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tasks, err := LoadTasks(root)
	if err != nil {
		t.Fatal(err)
	}
	return tasks[0]
}

func needGo(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go 없음")
	}
}

// TestReplayWorkspaceAndReference는 replay 과제의 작업 폴더가 시작점 파일만 받고(이력·해답 뒤 커밋 없음),
// 기준 해답(수용 테스트 파일을 뺀 변경: 수정·추가·실행 파일·삭제)이 통과하고 시작점은 실패하는지 본다.
func TestReplayWorkspaceAndReference(t *testing.T) {
	needGo(t)
	repo, base, solution := replayRepo(t)
	for _, withHidden := range []bool{false, true} {
		task := replayTask(t, repo, base, solution, withHidden)
		ws := filepath.Join(t.TempDir(), "repo")
		head, err := PrepareWorkspace("/nonexistent-fixture", task, ws)
		if err != nil {
			t.Fatal(err)
		}
		if out, _ := git(ws, "rev-list", "--count", "HEAD"); strings.TrimSpace(out) != "1" {
			t.Fatalf("작업 폴더 이력은 커밋 하나여야 함: %q", out)
		}
		if _, err := os.Stat(filepath.Join(ws, "old.txt")); err != nil {
			t.Fatal("시작점 파일이 없음")
		}
		for _, p := range []string{"calc/later.go", "README.md"} {
			if _, err := os.Stat(filepath.Join(ws, p)); err == nil {
				t.Fatalf("해답·이후 커밋의 %s가 보임", p)
			}
		}
		if head == base {
			t.Fatal("작업 폴더는 원본 커밋을 그대로 쓰지 않고 새 커밋이어야 함")
		}
		if err := ReferenceCheck("/nonexistent-fixture", task, t.TempDir()); err != nil {
			t.Fatalf("hidden=%v: %v", withHidden, err)
		}
	}

	// 기준 해답 적용 결과: 수정·추가·삭제·실행 권한, 수용 테스트 파일은 손대지 않음.
	task := replayTask(t, repo, base, solution, false)
	ws := filepath.Join(t.TempDir(), "repo")
	if _, err := PrepareWorkspace("", task, ws); err != nil {
		t.Fatal(err)
	}
	if err := overlay(task, "solution", ws); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "calc/calc.go")); !strings.Contains(string(b), "n * 2") {
		t.Fatal("해답 코드가 적용되지 않음")
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "calc/calc_test.go")); strings.Contains(string(b), "TestDouble") {
		t.Fatal("기준 해답에 수용 테스트가 섞임")
	}
	if fi, err := os.Stat(filepath.Join(ws, "tool.sh")); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("실행 파일 권한: %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(ws, "old.txt")); err == nil {
		t.Fatal("삭제된 파일이 남음")
	}
}

// TestReplayGrade는 수용 테스트(acceptTests)를 이름으로 세는지 본다: 고치지 않으면 실패, 다른 테스트가 통과해도
// 이름 붙은 테스트가 돌지 않으면 실패, 고치면 통과. 숨긴 테스트는 hidden/이 있을 때만 따로 돈다.
func TestReplayGrade(t *testing.T) {
	needGo(t)
	repo, base, solution := replayRepo(t)
	task := replayTask(t, repo, base, solution, true)
	grade := func(edit func(ws string)) Grade {
		t.Helper()
		dir := t.TempDir()
		ws := filepath.Join(dir, "repo")
		b, err := PrepareWorkspace("", task, ws)
		if err != nil {
			t.Fatal(err)
		}
		edit(ws)
		g, err := GradeRun(task, ws, b, "", filepath.Join(dir, "grade"))
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := grade(func(string) {})
	if g.Pass || g.AcceptancePassed != 0 || g.AcceptanceFailed != 1 {
		t.Fatalf("안 고침: %+v", g)
	}
	// 양수만 맞추는 반쪽 수정: 수용 테스트는 통과, 숨긴 테스트(음수)는 실패.
	g = grade(func(ws string) {
		code := "package calc\n\nfunc Double(n int) int {\n\tif n == 3 {\n\t\treturn 6\n\t}\n\treturn n\n}\n"
		_ = os.WriteFile(filepath.Join(ws, "calc/calc.go"), []byte(code), 0o644)
	})
	if !g.Pass || g.AcceptancePassed != 1 || g.HiddenPass || !g.HiddenDefect() {
		t.Fatalf("반쪽 수정: %+v", g)
	}
	g = grade(func(ws string) {
		_ = os.WriteFile(filepath.Join(ws, "calc/calc.go"), []byte("package calc\n\nfunc Double(n int) int { return 2 * n }\n"), 0o644)
	})
	if !g.Pass || !g.HiddenPass || !g.ChangedCode {
		t.Fatalf("고침: %+v", g)
	}
}

// TestReplayAcceptanceDir는 source.acceptance 대신 과제 폴더의 acceptance/(동작만 보는 수용 테스트)로 채점하는
// replay 과제를 본다: PR의 테스트 파일은 덮어쓰지 않고, 기준 해답은 PR 변경 전체(테스트 포함)이며, 자체 검사가 맞는다.
func TestReplayAcceptanceDir(t *testing.T) {
	needGo(t)
	repo, base, solution := replayRepo(t)
	root := t.TempDir()
	d := filepath.Join(root, "replay-double")
	cfg := `{"kind":"bug","title":"Double 고치기","source":{"repo":"` + repo + `","base":"` + base + `","solution":"` + solution +
		`","acceptTests":["TestAcceptDouble"],"testPackages":["./calc"]}}`
	for rel, body := range map[string]string{
		"task.json": cfg,
		"prompt.md": "Double이 두 배를 돌려주게 고쳐 주세요.",
		"acceptance/calc/accept_double_test.go": "package calc\n\nimport \"testing\"\n\nfunc TestAcceptDouble(t *testing.T) {\n" +
			"\tfor _, n := range []int{-2, 0, 3} {\n\t\tif Double(n) != n*2 {\n\t\t\tt.Fatal(n, Double(n))\n\t\t}\n\t}\n}\n",
	} {
		p := filepath.Join(d, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tasks, err := LoadTasks(root)
	if err != nil {
		t.Fatal(err)
	}
	task := tasks[0]
	if err := ReferenceCheck("", task, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(t.TempDir(), "repo")
	if _, err := PrepareWorkspace("", task, ws); err != nil {
		t.Fatal(err)
	}
	if err := overlay(task, "solution", ws); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "calc/calc_test.go")); !strings.Contains(string(b), "TestDouble") {
		t.Fatal("acceptance/를 쓰면 기준 해답에 PR의 테스트도 들어가야 함")
	}

	// PR의 테스트(TestDouble)를 쓰지 않고 고쳐도 acceptance/의 테스트로 통과한다. PR 테스트 파일은 덮어쓰지 않는다.
	dir := t.TempDir()
	ws = filepath.Join(dir, "repo")
	b, err := PrepareWorkspace("", task, ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "calc/calc.go"), []byte("package calc\n\nfunc Double(n int) int { return n + n }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g, err := GradeRun(task, ws, b, "", filepath.Join(dir, "grade"))
	if err != nil {
		t.Fatal(err)
	}
	if !g.Pass || g.AcceptancePassed != 1 || g.AcceptanceFailed != 0 {
		t.Fatalf("고침: %+v", g)
	}
	if body, _ := os.ReadFile(filepath.Join(dir, "grade", "calc", "calc_test.go")); strings.Contains(string(body), "TestDouble") {
		t.Fatal("acceptance/를 둔 과제가 PR의 테스트 파일을 덮어씀")
	}
}

// TestReplayRunFake는 replay 과제를 가짜 CLI로 실행·채점까지 돌린다(실제 CLI 없이 러너 경로 확인).
func TestReplayRunFake(t *testing.T) {
	needGo(t)
	repo, base, solution := replayRepo(t)
	task := replayTask(t, repo, base, solution, false)
	bin := t.TempDir()
	good := writeExe(t, bin, "good-agent", `printf 'package calc\n\nfunc Double(n int) int { return n * 2 }\n' > calc/calc.go
echo "고쳤습니다"`)
	rs := runFake(t, []Task{task}, Config{Command: []string{good, "{prompt}"}}, 1, time.Minute)
	if len(rs) != 1 || !rs[0].Pass || rs[0].Error != "" || rs[0].Task != "replay-double" || rs[0].Kind != KindBug {
		t.Fatalf("결과: %+v", rs)
	}
	idle := writeExe(t, bin, "idle-agent", `echo "아무것도 하지 않았습니다"`)
	rs = runFake(t, []Task{task}, Config{Command: []string{idle, "{prompt}"}}, 1, time.Minute)
	if len(rs) != 1 || rs[0].Pass {
		t.Fatalf("아무것도 안 했는데 통과: %+v", rs)
	}
}

// TestReplayLoadRejects는 replay 과제 형식 오류를 거부하는지 본다.
func TestReplayLoadRejects(t *testing.T) {
	sha := strings.Repeat("a", 40)
	good := `"repo":"/r","base":"` + sha + `","solution":"` + sha + `","acceptance":["p/a_test.go"],"acceptTests":["TestA"]`
	cases := map[string]string{
		"짧은 SHA":       `"repo":"/r","base":"abc","solution":"` + sha + `","acceptance":["p/a_test.go"],"acceptTests":["TestA"]`,
		"URL 저장소":      `"repo":"https://example.com/r.git","base":"` + sha + `","solution":"` + sha + `","acceptance":["p/a_test.go"],"acceptTests":["TestA"]`,
		"상대 저장소":       `"repo":"r","base":"` + sha + `","solution":"` + sha + `","acceptance":["p/a_test.go"],"acceptTests":["TestA"]`,
		"저장소 밖 수용 파일":  `"repo":"/r","base":"` + sha + `","solution":"` + sha + `","acceptance":["../a_test.go"],"acceptTests":["TestA"]`,
		"테스트 아닌 수용 파일": `"repo":"/r","base":"` + sha + `","solution":"` + sha + `","acceptance":["p/a.go"],"acceptTests":["TestA"]`,
		"수용 테스트 이름":    `"repo":"/r","base":"` + sha + `","solution":"` + sha + `","acceptance":["p/a_test.go"],"acceptTests":["Foo"]`,
		"수용 테스트 없음":    `"repo":"/r","base":"` + sha + `","solution":"` + sha + `","acceptance":["p/a_test.go"],"acceptTests":[]`,
		"패키지 경로":       good + `,"testPackages":["../x"]`,
	}
	load := func(kind, src string, extra func(d string)) error {
		root := t.TempDir()
		d := filepath.Join(root, "replay-x")
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "task.json"), []byte(`{"kind":"`+kind+`","title":"x","source":{`+src+`}}`), 0o644)
		_ = os.WriteFile(filepath.Join(d, "prompt.md"), []byte("p"), 0o644)
		if extra != nil {
			extra(d)
		}
		_, err := LoadTasks(root)
		return err
	}
	if err := load("bug", good+`,"testPackages":["./p","./..."]`, nil); err != nil {
		t.Fatalf("정상 replay 과제: %v", err)
	}
	for name, src := range cases {
		if err := load("bug", src, nil); err == nil {
			t.Errorf("%s: 오류여야 함", name)
		}
	}
	if err := load("review", good, nil); err == nil {
		t.Error("review 종류는 replay가 될 수 없음")
	}
	if err := load("bug", good, func(d string) { _ = os.MkdirAll(filepath.Join(d, "solution"), 0o755) }); err == nil {
		t.Error("replay 과제에 solution/이 있으면 오류")
	}
	noFiles := `"repo":"/r","base":"` + sha + `","solution":"` + sha + `","acceptTests":["TestAcceptA"]`
	acceptDir := func(name string) func(d string) {
		return func(d string) {
			_ = os.MkdirAll(filepath.Join(d, "acceptance", "p"), 0o755)
			_ = os.WriteFile(filepath.Join(d, "acceptance", "p", "a_test.go"), []byte("package p\nfunc "+name+"(t *testing.T) {}\n"), 0o644)
		}
	}
	if err := load("bug", noFiles, acceptDir("TestAcceptA")); err != nil {
		t.Errorf("acceptance/를 둔 replay 과제: %v", err)
	}
	if err := load("bug", noFiles, nil); err == nil {
		t.Error("source.acceptance도 acceptance/도 없으면 오류")
	}
	if err := load("bug", good, acceptDir("TestAcceptA")); err == nil {
		t.Error("source.acceptance와 acceptance/를 함께 두면 오류")
	}
	if err := load("bug", noFiles, acceptDir("TestA")); err == nil {
		t.Error("acceptance/의 테스트 이름이 TestAccept로 시작하지 않으면 오류")
	}
	// acceptance/로 채점하면 PR 테스트는 돌지 않으므로, acceptTests는 모두 acceptance/의 테스트여야 한다.
	if err := load("bug", noFiles, acceptDir("TestAcceptB")); err == nil || !strings.Contains(err.Error(), "TestAcceptA") {
		t.Errorf("acceptTests가 acceptance/에 없는 이름이면 오류여야 함: %v", err)
	}
	prName := `"repo":"/r","base":"` + sha + `","solution":"` + sha + `","acceptTests":["TestAcceptA","TestDouble"]`
	if err := load("bug", prName, acceptDir("TestAcceptA")); err == nil || !strings.Contains(err.Error(), "TestDouble") {
		t.Errorf("acceptance/를 둔 과제의 acceptTests에 PR 테스트 이름이 있으면 오류여야 함: %v", err)
	}
}

// TestReplaySelfOutsideRepo는 git 저장소 밖 과제 폴더(--tasks-dir)의 replay 과제가 source.repo "self"를 쓰면
// 원인(과제 폴더가 저장소 밖)과 고칠 방법(절대 경로)을 알려 주는지, 저장소 안이면 그 저장소로 푸는지 본다.
func TestReplaySelfOutsideRepo(t *testing.T) {
	sha := strings.Repeat("a", 40)
	src := `"repo":"self","base":"` + sha + `","solution":"` + sha + `","acceptance":["p/a_test.go"],"acceptTests":["TestA"]`
	mk := func(root string) {
		t.Helper()
		d := filepath.Join(root, "replay-x")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "task.json"), []byte(`{"kind":"bug","title":"x","source":{`+src+`}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "prompt.md"), []byte("p"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	if _, err := git(outside, "rev-parse", "--show-toplevel"); err == nil {
		t.Skip("임시 폴더가 git 저장소 안에 있음")
	}
	mk(outside)
	_, err := LoadTasks(outside)
	if err == nil || !strings.Contains(err.Error(), outside) || !strings.Contains(err.Error(), "git 저장소 안에 있지 않습니다") ||
		!strings.Contains(err.Error(), "절대 경로") {
		t.Fatalf("저장소 밖 self: %v", err)
	}

	repo := t.TempDir()
	if _, err := git(repo, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	tasksDir := filepath.Join(repo, "private-tasks")
	mk(tasksDir)
	tasks, err := LoadTasks(tasksDir)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(repo)
	if got, _ := filepath.EvalSymlinks(tasks[0].Source.RepoPath()); got != want {
		t.Fatalf("self는 과제 폴더가 든 저장소: %s, 기대 %s", got, want)
	}
}
