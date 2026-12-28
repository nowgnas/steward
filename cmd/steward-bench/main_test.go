package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/bench"
)

func runApp(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	a := app{stdout: &out, stderr: &errb, now: func() time.Time { return time.Date(2026, 12, 22, 1, 2, 3, 0, time.UTC) }}
	code := a.run(args)
	return code, out.String(), errb.String()
}

const benchDir = "../../bench"

func TestUsageAndList(t *testing.T) {
	if code, _, _ := runApp(); code != exitUsage {
		t.Fatalf("인자 없음: %d", code)
	}
	if code, _, _ := runApp("nope"); code != exitUsage {
		t.Fatalf("모르는 명령: %d", code)
	}
	code, out, _ := runApp("list", "--bench", benchDir)
	if code != exitOK || !strings.Contains(out, "bug-slug-dashes") || !strings.Contains(out, "review") {
		t.Fatalf("list: %d %s", code, out)
	}
	if code, _, _ := runApp("run", "--bench", benchDir); code != exitUsage {
		t.Fatalf("run에 --config 없음: %d", code)
	}
	if code, _, stderr := runApp("run", "--bench", benchDir, "--config", "Z"); code != exitUsage || !strings.Contains(stderr, "A, B, C") {
		t.Fatalf("모르는 구성: %d %s", code, stderr)
	}
	if code, _, _ := runApp("check", "--bench", benchDir, "--task", "nope"); code != exitUsage {
		t.Fatalf("모르는 과제: %d", code)
	}
}

// TestRunAndSummary는 가짜 CLI 구성으로 run → summary를 끝까지 돌린다(결과 파일 이름 규칙 포함).
func TestRunAndSummary(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	if err := os.WriteFile(agent, []byte("#!/bin/sh\necho '어느 쪽으로 바꿀까요?'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	configs := filepath.Join(dir, "configs.json")
	if err := os.WriteFile(configs, []byte(`{"version":1,"configs":{"F":{"description":"가짜","command":["`+agent+`","{prompt}"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "res", "r.jsonl")
	code, _, stderr := runApp("run", "--bench", benchDir, "--configs", configs, "--config", "F", "--task", "ambiguous-slug-pretty,review-money-convert", "--reps", "2", "--out", out)
	if code != exitOK {
		t.Fatalf("run: %d %s", code, stderr)
	}
	code, md, stderr := runApp("summary", out)
	if code != exitOK || !strings.Contains(md, "| F | 4 | 2/4 (50%)") || !strings.Contains(md, "| ambiguous-slug-pretty | ambiguous | 2/2 |") ||
		!strings.Contains(md, "| review-money-convert | review | 0/2 |") {
		t.Fatalf("summary: %d %s\n%s", code, stderr, md)
	}
	if code, js, _ := runApp("summary", "--json", out); code != exitOK || !strings.Contains(js, `"passRate": 0.5`) {
		t.Fatalf("summary --json: %s", js)
	}
	if code, _, _ := runApp("summary"); code != exitUsage {
		t.Fatal("summary에 파일 없음은 사용법 오류")
	}
}

func writeFile(t *testing.T, path, body string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), perm); err != nil {
		t.Fatal(err)
	}
}

// fakeConfigs는 agent 스크립트 하나를 구성 F로 쓰는 configs.json을 dir에 만든다.
func fakeConfigs(t *testing.T, dir, script string) string {
	t.Helper()
	agent := filepath.Join(dir, "agent")
	writeFile(t, agent, "#!/bin/sh\n"+script+"\n", 0o755)
	configs := filepath.Join(dir, "configs.json")
	writeFile(t, configs, `{"version":1,"configs":{"F":{"description":"가짜","command":["`+agent+`","{prompt}"]}}}`, 0o644)
	return configs
}

// TestTasksDirOutsideRepo는 저장소 밖 임시 폴더(--tasks-dir)에 둔 예제 저장소 과제를 list·check·run 하는지 본다.
// 예제 저장소는 --bench에서 읽고, 과제는 --tasks-dir에서만 읽는다.
func TestTasksDirOutsideRepo(t *testing.T) {
	tmp := t.TempDir()
	tasksDir := filepath.Join(tmp, "private-tasks")
	if err := bench.CopyTree(filepath.Join(benchDir, "tasks", "ambiguous-slug-pretty"), filepath.Join(tasksDir, "ambiguous-local")); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runApp("list", "--bench", benchDir, "--tasks-dir", tasksDir)
	if code != exitOK || !strings.Contains(out, "ambiguous-local") || strings.Contains(out, "bug-slug-dashes") {
		t.Fatalf("list: %d %s %s", code, out, stderr)
	}
	if code, out, stderr := runApp("check", "--bench", benchDir, "--tasks-dir", tasksDir); code != exitOK || !strings.Contains(out, "ok   ambiguous-local") {
		t.Fatalf("check: %d %s %s", code, out, stderr)
	}
	if code, _, _ := runApp("check", "--bench", benchDir, "--tasks-dir", tasksDir, "--task", "bug-slug-dashes"); code != exitUsage {
		t.Fatalf("--tasks-dir 밖 과제 ID는 모르는 과제: %d", code)
	}
	// 예제 저장소 과제는 fixture가 필요하다: 없으면 과제마다 실패하지 않고 처음에 원인을 알린다.
	code, _, stderr = runApp("check", "--bench", filepath.Join(tmp, "no-bench"), "--tasks-dir", tasksDir)
	if code != exitError || !strings.Contains(stderr, "예제 저장소 폴더") || !strings.Contains(stderr, "ambiguous-local") {
		t.Fatalf("fixture 없음: %d %s", code, stderr)
	}
	if testing.Short() {
		return
	}
	configs := fakeConfigs(t, tmp, "echo '어느 쪽으로 바꿀까요?'")
	res := filepath.Join(tmp, "r.jsonl")
	if code, _, stderr := runApp("run", "--bench", benchDir, "--tasks-dir", tasksDir, "--configs", configs, "--config", "F", "--reps", "1", "--out", res); code != exitOK {
		t.Fatalf("run: %d %s", code, stderr)
	}
	if code, md, _ := runApp("summary", res); code != exitOK || !strings.Contains(md, "| ambiguous-local | ambiguous | 1/1 |") {
		t.Fatalf("summary: %s", md)
	}
}

// replaySource는 replay 과제용 작은 git 저장소를 만들고 (저장소, base, solution)을 돌려준다.
// base의 Double은 틀렸고 solution은 Double을 고치며 수용 테스트 TestDouble을 더한다.
func replaySource(t *testing.T) (string, string, string) {
	t.Helper()
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/calc\n\ngo 1.21\n", 0o644)
	writeFile(t, filepath.Join(repo, "calc/calc.go"), "package calc\n\nfunc Double(n int) int { return n + 1 }\n", 0o644)
	writeFile(t, filepath.Join(repo, "calc/calc_test.go"), "package calc\n\nimport \"testing\"\n\nfunc TestExisting(t *testing.T) {}\n", 0o644)
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	base := git("rev-parse", "HEAD")
	writeFile(t, filepath.Join(repo, "calc/calc.go"), "package calc\n\nfunc Double(n int) int { return n * 2 }\n", 0o644)
	writeFile(t, filepath.Join(repo, "calc/calc_test.go"), "package calc\n\nimport \"testing\"\n\nfunc TestExisting(t *testing.T) {}\n\nfunc TestDouble(t *testing.T) {\n\tif Double(3) != 6 {\n\t\tt.Fatal(Double(3))\n\t}\n}\n", 0o644)
	git("add", "-A")
	git("commit", "-q", "-m", "fix Double")
	return repo, base, git("rev-parse", "HEAD")
}

// TestTasksDirReplayWithoutFixture는 저장소 밖 --tasks-dir의 replay 과제(임시 git 저장소를 source.repo로 가리킴)를
// bench 폴더(fixture·configs.json) 없이 --configs만으로 check·run 하는지 본다.
func TestTasksDirReplayWithoutFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go 없음")
	}
	repo, base, solution := replaySource(t)
	tmp := t.TempDir()
	tasksDir := filepath.Join(tmp, "tasks")
	writeFile(t, filepath.Join(tasksDir, "replay-double", "task.json"), `{"kind":"bug","title":"Double 고치기","source":{"repo":"`+repo+
		`","base":"`+base+`","solution":"`+solution+`","acceptance":["calc/calc_test.go"],"acceptTests":["TestDouble"],"testPackages":["./calc"]}}`, 0o644)
	writeFile(t, filepath.Join(tasksDir, "replay-double", "prompt.md"), "Double이 두 배를 돌려주게 고쳐 주세요.", 0o644)
	noBench := filepath.Join(tmp, "no-bench")

	if code, out, stderr := runApp("check", "--bench", noBench, "--tasks-dir", tasksDir); code != exitOK || !strings.Contains(out, "ok   replay-double") {
		t.Fatalf("check: %d %s %s", code, out, stderr)
	}
	configs := fakeConfigs(t, tmp, `printf 'package calc\n\nfunc Double(n int) int { return n * 2 }\n' > calc/calc.go
echo "고쳤습니다"`)
	res := filepath.Join(tmp, "r.jsonl")
	if code, _, stderr := runApp("run", "--bench", noBench, "--tasks-dir", tasksDir, "--configs", configs, "--config", "F", "--reps", "1", "--out", res); code != exitOK {
		t.Fatalf("run: %d %s", code, stderr)
	}
	if code, md, _ := runApp("summary", res); code != exitOK || !strings.Contains(md, "| replay-double | bug | 1/1 |") {
		t.Fatalf("summary: %s", md)
	}
}

// TestTasksDirMixedNeedsFixture는 예제 저장소 과제와 replay 과제가 섞인 --tasks-dir에서 fixture가 없으면
// 예제 저장소 과제 ID를 들어 실행 전에 오류를 내는지 본다.
func TestTasksDirMixedNeedsFixture(t *testing.T) {
	repo, base, solution := replaySource(t)
	tmp := t.TempDir()
	tasksDir := filepath.Join(tmp, "tasks")
	writeFile(t, filepath.Join(tasksDir, "replay-double", "task.json"), `{"kind":"bug","title":"Double 고치기","source":{"repo":"`+repo+
		`","base":"`+base+`","solution":"`+solution+`","acceptance":["calc/calc_test.go"],"acceptTests":["TestDouble"],"testPackages":["./calc"]}}`, 0o644)
	writeFile(t, filepath.Join(tasksDir, "replay-double", "prompt.md"), "Double이 두 배를 돌려주게 고쳐 주세요.", 0o644)
	if err := bench.CopyTree(filepath.Join(benchDir, "tasks", "ambiguous-slug-pretty"), filepath.Join(tasksDir, "ambiguous-local")); err != nil {
		t.Fatal(err)
	}
	noBench := filepath.Join(tmp, "no-bench")
	configs := fakeConfigs(t, tmp, "true")
	for _, cmd := range [][]string{{"check"}, {"run", "--configs", configs, "--config", "F"}} {
		args := append(append([]string{}, cmd...), "--bench", noBench, "--tasks-dir", tasksDir)
		if code, _, stderr := runApp(args...); code != exitError || !strings.Contains(stderr, "예제 저장소 폴더") || !strings.Contains(stderr, "ambiguous-local") {
			t.Errorf("%v: %d %s", args, code, stderr)
		}
	}
}

// TestTasksDirErrors는 잘못된 --tasks-dir(없는 폴더, 파일, 빈 폴더)를 실행 오류로 알리고, ~/를 홈 폴더로 푸는지 본다.
func TestTasksDirErrors(t *testing.T) {
	tmp := t.TempDir()
	file := filepath.Join(tmp, "file")
	writeFile(t, file, "x", 0o644)
	empty := filepath.Join(tmp, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ dir, want string }{
		{filepath.Join(tmp, "missing"), "과제 폴더를 읽을 수 없습니다"},
		{file, "과제 폴더를 읽을 수 없습니다"},
		{empty, "과제가 없습니다"},
	}
	configs := fakeConfigs(t, tmp, "true")
	for _, c := range cases {
		dir, want := c.dir, c.want
		for _, cmd := range [][]string{{"list"}, {"check"}, {"run", "--configs", configs, "--config", "F"}} {
			args := append(append([]string{}, cmd...), "--bench", benchDir, "--tasks-dir", dir)
			if code, _, stderr := runApp(args...); code != exitError || !strings.Contains(stderr, want) {
				t.Errorf("%v: %d %s", args, code, stderr)
			}
		}
	}
	if code, _, _ := runApp("list", "--tasks-dir"); code != exitUsage {
		t.Fatalf("--tasks-dir 값 없음은 사용법 오류: %d", code)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := bench.CopyTree(filepath.Join(benchDir, "tasks", "ambiguous-slug-pretty"), filepath.Join(home, "bench-tasks", "ambiguous-home")); err != nil {
		t.Fatal(err)
	}
	if code, out, stderr := runApp("list", "--tasks-dir", "~/bench-tasks"); code != exitOK || !strings.Contains(out, "ambiguous-home") {
		t.Fatalf("~/ 확장: %d %s %s", code, out, stderr)
	}
}
