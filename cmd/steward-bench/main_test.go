package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

const compareBefore = `{"version":1,"task":"bug-a","kind":"bug","config":"B","rep":1,"commit":"aaa1111","durationSec":100,"pass":false,"rework":2,"interventions":1,"mustFix":2,"workers":1,"error":"/home/me/work/repo 실패"}
{"version":1,"task":"bug-b","kind":"bug","config":"B","rep":1,"commit":"aaa1111","durationSec":40,"pass":true,"testsPass":true,"hiddenPass":true,"workers":1}
{"version":1,"task":"old-task","kind":"feature","config":"B","rep":1,"commit":"aaa1111","durationSec":10,"pass":true}
{"version":1,"task":"bug-a","kind":"bug","config":"A","rep":1,"commit":"aaa1111","durationSec":30,"pass":true}
`

const compareAfter = `{"version":1,"task":"bug-a","kind":"bug","config":"B","rep":1,"commit":"bbb2222","durationSec":80,"pass":true,"workers":1}
{"version":1,"task":"bug-b","kind":"bug","config":"B","rep":1,"commit":"bbb2222","durationSec":60,"pass":true,"testsPass":true,"hiddenPass":false,"workers":1}
{"version":1,"task":"bug-a","kind":"bug","config":"C","rep":1,"commit":"bbb2222","durationSec":30,"pass":true}
`

func compareFiles(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	before, after := filepath.Join(dir, "before.jsonl"), filepath.Join(dir, "after.jsonl")
	writeFile(t, before, compareBefore, 0o644)
	writeFile(t, after, compareAfter, 0o644)
	return dir, before, after
}

// TestCompareMarkdown은 compare의 기본 출력이 PR 본문에 붙일 Markdown이고 로컬 경로·오류 원문을 담지 않는지 본다.
func TestCompareMarkdown(t *testing.T) {
	dir, before, after := compareFiles(t)
	code, md, stderr := runApp("compare", "--before", before, "--after", after)
	if code != exitOK || stderr != "" {
		t.Fatalf("compare: %d %s", code, stderr)
	}
	for _, want := range []string{
		"## steward-bench 전후 비교",
		"> ⚠️ 이전 결과에만 있는 구성은 비교하지 않았습니다: A",
		"> ⚠️ 이후 결과에만 있는 구성은 비교하지 않았습니다: C",
		"### 구성 B",
		"- 이전에만 있는 과제: `old-task`",
		"> ⚠️ 과제 집합이 다릅니다: 공통 2개, 이전에만 1개, 이후에만 0개",
		"#### 공통 과제 2개 기준",
		"| 통과율 | 1/2 (50.0%) | 2/2 (100.0%) | +50.0%p (개선) |",
		"| 숨긴 테스트 결함 | 0 | 1 | +1 (악화) |",
		"| 재작업 | 2 | 0 | -2 (개선) |",
		"| bug-b | bug | 회귀 | 1/1 → 1/1 | 0 → 1 | 0 | 0 | 0 |",
		"| bug-a | bug | 개선 | 0/1 → 1/1 | 0 | 2 → 0 | 1 → 0 | 2 → 0 |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown에 %q 없음:\n%s", want, md)
		}
	}
	for _, leak := range []string{dir, "before.jsonl", "after.jsonl", "/home/me", "실패\n"} {
		if strings.Contains(md, leak) {
			t.Errorf("Markdown에 %q가 남음:\n%s", leak, md)
		}
	}

	code, md, _ = runApp("compare", "--before", before, "--after", after, "--config", "A")
	if code != exitError {
		t.Fatalf("이후에 없는 --config A는 실행 오류: %d %s", code, md)
	}
	code, md, _ = runApp("compare", "--config", "B", "--before", before, "--after", after)
	if code != exitOK || strings.Contains(md, "구성 A") || strings.Contains(md, "구성은 비교하지 않았습니다") || !strings.Contains(md, "### 구성 B") {
		t.Fatalf("--config B: %d\n%s", code, md)
	}
}

// TestCompareJSONAndOutput은 --json(version 1)과 --output(0600 파일, stdout 비움, 덮어쓰기)을 본다.
func TestCompareJSONAndOutput(t *testing.T) {
	dir, before, after := compareFiles(t)
	code, js, stderr := runApp("compare", "--before", before, "--after", after, "--json")
	if code != exitOK {
		t.Fatalf("--json: %d %s", code, stderr)
	}
	var got bench.Comparison
	if err := json.Unmarshal([]byte(js), &got); err != nil {
		t.Fatalf("JSON: %v\n%s", err, js)
	}
	if got.Version != 1 || len(got.Configs) != 1 || got.Configs[0].Config != "B" || got.Configs[0].CommonDelta.Rework != -2 ||
		!reflect.DeepEqual(got.BeforeOnlyConfigs, []string{"A"}) || !reflect.DeepEqual(got.Configs[0].TaskSet.BeforeOnly, []string{"old-task"}) {
		t.Fatalf("JSON 내용: %+v", got)
	}
	if strings.Contains(js, dir) || strings.Contains(js, "/home/me") {
		t.Fatalf("JSON에 경로가 남음: %s", js)
	}

	out := filepath.Join(dir, "compare.md")
	writeFile(t, out, "예전 내용", 0o644)
	code, stdout, stderr := runApp("compare", "--before", before, "--after", after, "--output", out)
	if code != exitOK || stdout != "" || !strings.Contains(stderr, "저장했습니다") {
		t.Fatalf("--output: %d %q %s", code, stdout, stderr)
	}
	data, err := os.ReadFile(out)
	if err != nil || !strings.HasPrefix(string(data), "## steward-bench 전후 비교") {
		t.Fatalf("저장한 파일: %v %s", err, data)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Fatalf("권한 %v, 0600이어야 함", fi.Mode().Perm())
	}
	if code, _, stderr := runApp("compare", "--before", before, "--after", after, "--output", out, "--json"); code != exitOK {
		t.Fatalf("--output --json: %d %s", code, stderr)
	}
	if data, _ := os.ReadFile(out); !strings.Contains(string(data), `"version": 1`) {
		t.Fatalf("JSON 저장: %s", data)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 3 {
		t.Fatalf("임시 파일이 남음: %v", entries)
	}

	// 입력 파일을 덮어쓰거나 폴더에 쓰려 하면 사용법 오류이고 입력은 그대로다.
	if code, _, stderr := runApp("compare", "--before", before, "--after", after, "--output", after); code != exitUsage || !strings.Contains(stderr, "입력 결과 파일") {
		t.Fatalf("--output이 입력과 같음: %d %s", code, stderr)
	}
	if data, _ := os.ReadFile(after); string(data) != compareAfter {
		t.Fatal("입력 결과 파일이 바뀜")
	}
	if code, _, _ := runApp("compare", "--before", before, "--after", after, "--output", dir); code != exitUsage {
		t.Fatalf("--output이 폴더: %d", code)
	}
	// 입력 파일을 가리키는 심볼릭 링크·하드링크도 결국 입력을 덮어쓰므로 거부한다.
	sym, hard := filepath.Join(dir, "sym.md"), filepath.Join(dir, "hard.md")
	if err := os.Symlink(before, sym); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(after, hard); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{sym, hard} {
		if code, _, stderr := runApp("compare", "--before", before, "--after", after, "--output", link); code != exitUsage || !strings.Contains(stderr, "입력 결과 파일") {
			t.Errorf("--output %s: %d %s", filepath.Base(link), code, stderr)
		}
	}
	if b, _ := os.ReadFile(before); string(b) != compareBefore {
		t.Fatal("심볼릭 링크 대상(입력)이 바뀜")
	}
	if a, _ := os.ReadFile(after); string(a) != compareAfter {
		t.Fatal("하드링크 대상(입력)이 바뀜")
	}
	os.Remove(sym)
	os.Remove(hard)
	if code, _, _ := runApp("compare", "--before", before, "--after", after, "--output", filepath.Join(dir, "no", "x.md")); code != exitError {
		t.Fatalf("--output 폴더 없음: %d", code)
	}
}

// TestCompareErrors는 빠진·잘못된 플래그(사용법 오류 2)와 없는·빈·깨진 파일(실행 오류 1)을 본다.
func TestCompareErrors(t *testing.T) {
	dir, before, after := compareFiles(t)
	empty := filepath.Join(dir, "empty.jsonl")
	writeFile(t, empty, "\n\n", 0o644)
	broken := filepath.Join(dir, "broken.jsonl")
	writeFile(t, broken, "{bad\n", 0o644)
	missing := filepath.Join(dir, "missing.jsonl")

	usage := [][]string{
		{"compare"},
		{"compare", "--before", before},
		{"compare", "--after", after},
		{"compare", "--before", before, "--after", after, "extra"},
		{"compare", "--before", before, "--after", after, "--nope"},
		{"compare", "--before", before, "--after"},
		{"compare", "--before", before, "--after", after, "--config", "../x"},
	}
	for _, args := range usage {
		if code, _, stderr := runApp(args...); code != exitUsage || !strings.Contains(stderr, "steward-bench") {
			t.Errorf("%v: %d %s", args, code, stderr)
		}
	}
	if _, _, stderr := runApp("compare", "--before", before); !strings.Contains(stderr, "--before와 --after가 모두 필요합니다") {
		t.Errorf("빠진 플래그 안내: %s", stderr)
	}
	runErrors := []struct {
		args []string
		want string
	}{
		{[]string{"--before", missing, "--after", after}, "--before 결과를 읽을 수 없습니다"},
		{[]string{"--before", before, "--after", missing}, "--after 결과를 읽을 수 없습니다"},
		{[]string{"--before", empty, "--after", after}, "--before 결과 파일에 결과가 없습니다"},
		{[]string{"--before", before, "--after", empty}, "--after 결과 파일에 결과가 없습니다"},
		{[]string{"--before", broken, "--after", after}, ":1:"},
		{[]string{"--before", before, "--after", after, "--config", "Z"}, "어디에도 없습니다"},
	}
	for _, c := range runErrors {
		args := append([]string{"compare"}, c.args...)
		if code, stdout, stderr := runApp(args...); code != exitError || stdout != "" || !strings.Contains(stderr, c.want) {
			t.Errorf("%v: %d %q %s", args, code, stdout, stderr)
		}
	}
	onlyA := filepath.Join(dir, "only-a.jsonl")
	writeFile(t, onlyA, `{"version":1,"task":"bug-a","config":"A","rep":1,"pass":true}`+"\n", 0o644)
	onlyC := filepath.Join(dir, "only-c.jsonl")
	writeFile(t, onlyC, `{"version":1,"task":"bug-a","config":"C","rep":1,"pass":true}`+"\n", 0o644)
	if code, _, stderr := runApp("compare", "--before", onlyA, "--after", onlyC); code != exitError || !strings.Contains(stderr, "공통 구성이 없습니다(이전: A, 이후: C)") {
		t.Errorf("공통 구성 없음: %d %s", code, stderr)
	}
	if code, out, _ := runApp("help"); code != exitOK || !strings.Contains(out, "steward-bench compare --before") {
		t.Errorf("도움말에 compare 없음: %s", out)
	}
}

// TestCompareAppendedOut은 run --out에 같은 실행을 다시 이어 쓴 파일에서 마지막 줄만 쓰고 경고·JSON에 남기는지 본다.
func TestCompareAppendedOut(t *testing.T) {
	dir, before, _ := compareFiles(t)
	after := filepath.Join(dir, "after-appended.jsonl")
	rerun := `{"version":1,"task":"bug-a","kind":"bug","config":"B","rep":1,"commit":"bbb2222","durationSec":80,"pass":false,"workers":1}` + "\n"
	writeFile(t, after, compareAfter+rerun, 0o644)
	code, md, stderr := runApp("compare", "--before", before, "--after", after, "--config", "B")
	if code != exitOK || !strings.Contains(md, "> ⚠️ 중복 실행 1건은 마지막 기록만 썼습니다(이전 0건, 이후 1건)") ||
		!strings.Contains(md, "| 통과율 | 1/2 (50.0%) | 1/2 (50.0%) | 0 |") {
		t.Fatalf("중복: %d %s\n%s", code, stderr, md)
	}
	code, js, _ := runApp("compare", "--before", before, "--after", after, "--config", "B", "--json")
	var got bench.Comparison
	if err := json.Unmarshal([]byte(js), &got); code != exitOK || err != nil || got.Filter != "B" ||
		got.Configs[0].Duplicates != (bench.SideCounts{After: 1}) || !strings.Contains(js, `"configFilter": "B"`) {
		t.Fatalf("JSON: %d %v\n%s", code, err, js)
	}
}
