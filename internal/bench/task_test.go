package bench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	benchDir   = "../../bench"
	tasksDir   = benchDir + "/tasks"
	fixtureDir = benchDir + "/fixture"
)

// TestTaskSet은 저장소의 과제 세트가 형식에 맞고, #21의 구성(종류별 과제, 10~20개)을 갖췄는지 본다.
func TestTaskSet(t *testing.T) {
	tasks, err := LoadTasks(tasksDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) < 10 || len(tasks) > 20 {
		t.Fatalf("과제 수 %d (10~20개여야 함)", len(tasks))
	}
	kinds := map[string]int{}
	for _, tk := range tasks {
		kinds[tk.Kind]++
	}
	for _, k := range Kinds() {
		if kinds[k] == 0 {
			t.Errorf("%s 과제가 없습니다", k)
		}
	}
}

// TestReferenceSolutions는 과제마다 기준 해답이 채점을 통과하고, 해답 없이는 통과하지 못하는지 본다.
// 예제 저장소에서 go test를 과제당 네 번 돌리므로 -short에서는 건너뛴다.
func TestReferenceSolutions(t *testing.T) {
	if testing.Short() {
		t.Skip("short: 과제별 go test 생략")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go가 PATH에 없습니다")
	}
	tasks, err := LoadTasks(tasksDir)
	if err != nil {
		t.Fatal(err)
	}
	fixture, _ := filepath.Abs(fixtureDir)
	for _, tk := range fixtureTasks(tasks) {
		t.Run(tk.ID, func(t *testing.T) {
			t.Parallel()
			if err := ReferenceCheck(fixture, tk, t.TempDir()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// fixtureTasks는 예제 저장소에서 시작하는 과제만 고른다. replay 과제(source)는 steward 자신의 테스트를 과제마다
// 여러 번 돌려 오래 걸리고 전체 커밋 이력이 필요하므로(CI는 얕은 클론) make bench-check로만 확인한다. replay 채점
// 자체는 TestReplay…가 작은 저장소로 확인한다.
func fixtureTasks(all []Task) []Task {
	var out []Task
	for _, tk := range all {
		if tk.Source == nil {
			out = append(out, tk)
		}
	}
	return out
}

// TestFixtureTestsPass는 예제 저장소 자체의 테스트가 통과하는지 본다(과제 전 기준 상태).
func TestFixtureTestsPass(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	dir := t.TempDir()
	if err := CopyTree(fixtureDir, dir); err != nil {
		t.Fatal(err)
	}
	if r := goTest(dir, nil); !r.ok {
		t.Fatalf("예제 저장소 테스트 실패: %+v", r)
	}
}

func TestLoadTasksRejects(t *testing.T) {
	write := func(t *testing.T, dir, name, body string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	codeTask := func(t *testing.T, root, kind, acceptName string) {
		d := filepath.Join(root, "t1")
		write(t, d, "task.json", `{"kind":"`+kind+`","title":"x"}`)
		write(t, d, "prompt.md", "do it")
		write(t, d, "acceptance/p/a_test.go", "package p\nfunc "+acceptName+"(t *testing.T) {}\n")
		write(t, d, "hidden/p/h_test.go", "package p\nfunc TestHiddenX(t *testing.T) {}\n")
		write(t, d, "solution/p/p.go", "package p\n")
	}
	ok := t.TempDir()
	codeTask(t, ok, "bug", "TestAcceptX")
	if _, err := LoadTasks(ok); err != nil {
		t.Fatalf("정상 과제: %v", err)
	}
	for name, setup := range map[string]func(t *testing.T, root string){
		"모르는 종류":    func(t *testing.T, root string) { codeTask(t, root, "chore", "TestAcceptX") },
		"수용 테스트 이름": func(t *testing.T, root string) { codeTask(t, root, "bug", "TestFoo") },
		"리뷰 결함 없음": func(t *testing.T, root string) {
			d := filepath.Join(root, "r1")
			write(t, d, "task.json", `{"kind":"review","title":"x"}`)
			write(t, d, "prompt.md", "review")
			write(t, d, "setup/a.go", "package a\n")
			write(t, d, "solution/output.md", "x")
		},
		"잘못된 정규식": func(t *testing.T, root string) {
			d := filepath.Join(root, "r1")
			write(t, d, "task.json", `{"kind":"review","title":"x","defects":[{"name":"a","patterns":["("]}]}`)
			write(t, d, "prompt.md", "review")
			write(t, d, "setup/a.go", "package a\n")
			write(t, d, "solution/output.md", "x")
		},
		"모르는 키": func(t *testing.T, root string) {
			d := filepath.Join(root, "a1")
			write(t, d, "task.json", `{"kind":"ambiguous","title":"x","extra":1}`)
			write(t, d, "prompt.md", "q")
			write(t, d, "solution/output.md", "?")
		},
		"대문자 ID": func(t *testing.T, root string) {
			d := filepath.Join(root, "A1")
			write(t, d, "task.json", `{"kind":"ambiguous","title":"x"}`)
			write(t, d, "prompt.md", "q")
			write(t, d, "solution/output.md", "?")
		},
	} {
		root := t.TempDir()
		setup(t, root)
		if _, err := LoadTasks(root); err == nil {
			t.Errorf("%s: 오류여야 함", name)
		}
	}
}

func TestSelectTasks(t *testing.T) {
	all := []Task{{ID: "a"}, {ID: "b"}}
	if got, _ := SelectTasks(all, nil); len(got) != 2 {
		t.Fatal("비면 전부")
	}
	if got, _ := SelectTasks(all, []string{"b", "b"}); len(got) != 1 || got[0].ID != "b" {
		t.Fatalf("중복 제거: %v", got)
	}
	if _, err := SelectTasks(all, []string{"c"}); err == nil || !strings.Contains(err.Error(), "c") {
		t.Fatal("모르는 과제는 오류")
	}
}
