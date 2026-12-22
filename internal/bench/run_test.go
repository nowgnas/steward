package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeExe(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func decodeResults(t *testing.T, data []byte) []Result {
	t.Helper()
	var out []Result
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var r Result
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("결과 줄 %q: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

func runFake(t *testing.T, tasks []Task, cfg Config, reps int, timeout time.Duration) []Result {
	t.Helper()
	fixture, _ := filepath.Abs(fixtureDir)
	var out bytes.Buffer
	err := Run(context.Background(), Options{
		Fixture: fixture, Tasks: tasks, ConfigName: "T", Config: cfg, Reps: reps,
		WorkDir: t.TempDir(), Timeout: timeout, Commit: "abc1234", Out: &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	return decodeResults(t, out.Bytes())
}

// TestRunSessionFake는 단일 세션 구성(A)을 가짜 CLI로 돌린다. 기준 해답을 그대로 내는 가짜는 모든 과제를
// 통과하고, 아무것도 하지 않는 가짜는 모두 실패해야 한다. 출력이 claude JSON이면 비용·토큰도 읽는다.
func TestRunSessionFake(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go 없음")
	}
	tasks, err := LoadTasks(tasksDir)
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(tasksDir)
	bin := t.TempDir()
	// 해답 폴더를 작업 폴더에 덮어쓴다. 답변 과제는 output.md를 평문으로, 코드 과제는 claude JSON 한 객체를 낸다.
	good := writeExe(t, bin, "good-agent", `sol='`+abs+`'/"$STEWARD_BENCH_TASK"/solution
case "$1" in *"저장소 "*) ;; *) echo "지시문이 템플릿을 거치지 않음" >&2; exit 3 ;; esac
if [ -f "$sol/output.md" ]; then cat "$sol/output.md"; exit 0; fi
cp -R "$sol"/. .
printf '{"type":"result","result":"고쳤습니다","total_cost_usd":0.25,"num_turns":3,"usage":{"input_tokens":100,"cache_read_input_tokens":50,"output_tokens":20}}\n'`)
	cfg := Config{Command: []string{good, "{prompt}"}, Prompt: "저장소 {repo}에서:\n{task}"}
	results := runFake(t, tasks, cfg, 1, time.Minute)
	if len(results) != len(tasks) {
		t.Fatalf("결과 %d줄, 과제 %d개", len(results), len(tasks))
	}
	for _, r := range results {
		if !r.Pass || r.Error != "" || r.Config != "T" || r.Commit != "abc1234" || r.Rep != 1 {
			t.Errorf("%s: 통과해야 함: %+v", r.Task, r)
		}
		if CodeKind(r.Kind) {
			if !r.HiddenPass || !r.Usage.Known || r.Usage.CostUSD != 0.25 || r.Usage.InputTokens != 150 || r.Usage.Scope != "session" {
				t.Errorf("%s: 숨긴 테스트·사용량: %+v", r.Task, r)
			}
		} else if r.Usage.Known {
			t.Errorf("%s: 평문 출력인데 사용량을 읽음", r.Task)
		}
	}

	idle := writeExe(t, bin, "idle-agent", `echo "아무것도 하지 않았습니다"`)
	for _, r := range runFake(t, tasks, Config{Command: []string{idle, "{prompt}"}}, 1, time.Minute) {
		if r.Pass {
			t.Errorf("%s: 아무것도 안 했는데 통과: %+v", r.Task, r)
		}
	}
}

// TestRunTimeout은 시간 제한을 넘긴 명령을 프로세스 그룹째 끝내고 실패로 기록하는지 본다.
func TestRunTimeout(t *testing.T) {
	tasks, err := LoadTasks(tasksDir)
	if err != nil {
		t.Fatal(err)
	}
	sel, _ := SelectTasks(tasks, []string{"ambiguous-slug-pretty"})
	bin := t.TempDir()
	slow := writeExe(t, bin, "slow", `echo "질문이 있나요?"; sleep 30 & sleep 30`)
	start := time.Now()
	rs := runFake(t, sel, Config{Command: []string{slow, "{prompt}"}}, 2, 500*time.Millisecond)
	if time.Since(start) > 20*time.Second {
		t.Fatalf("시간 제한 뒤에도 기다림: %s", time.Since(start))
	}
	if len(rs) != 2 || !rs[0].TimedOut || rs[0].Pass || rs[1].Rep != 2 || !strings.Contains(rs[0].Error, "시간 제한") {
		t.Fatalf("결과: %+v", rs)
	}
}

// TestRunStewardFake는 steward 구성(B/C)을 가짜 관리 세션으로 돌린다. 가짜는 워커처럼 steward/<slug> 브랜치에
// 해답을 커밋하고 격리된 상태 폴더에 이벤트·리뷰 메모를 남긴다. 채점은 그 브랜치를 병합해 통과해야 하고,
// 사람 개입·막힘·hook 차단·재작업·꼭 고칠 것을 세야 한다.
func TestRunStewardFake(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go 없음")
	}
	all, err := LoadTasks(tasksDir)
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := SelectTasks(all, []string{"bug-slug-dashes", "parallel-money-wordfreq"})
	abs, _ := filepath.Abs(tasksDir)
	bin := t.TempDir()
	fakeSteward := writeExe(t, bin, "steward", `echo fake`)
	manager := writeExe(t, bin, "manager", `set -e
[ "$1" = --settings ] && grep -q 'steward hook pre-tool-use || exit 2' "$2" || { echo "settings 없음" >&2; exit 3; }
[ "$(command -v steward)" = '`+fakeSteward+`' ] || { echo "PATH에 steward 없음" >&2; exit 3; }
[ -n "$STEWARD_STATE_DIR" ] && [ -f "$STEWARD_CONFIG" ] || { echo "격리 환경 없음" >&2; exit 3; }
git checkout -q -b steward/fix
cp -R '`+abs+`'/"$STEWARD_BENCH_TASK"/solution/. .
git add -A && git commit -q -m fix
git checkout -q main
git branch steward/idle
mkdir -p "$STEWARD_STATE_DIR/notes"
at=2026-12-22T00:00:00Z
cat > "$STEWARD_STATE_DIR/events.jsonl" <<EV
{"version":1,"at":"$at","type":"worker_intervened","slug":"fix","kind":"test"}
{"version":1,"at":"$at","type":"worker_updated","slug":"fix","status":"blocked","detail":"Running → Blocked"}
{"version":1,"at":"$at","type":"worker_updated","slug":"fix","status":"running","detail":"Agent review → Running"}
{"version":1,"at":"$at","type":"hook_denied","tool":"Bash"}
EV
printf '## 꼭 고칠 것\n- 하나\n- 둘\n\n## 개선할 것\n- 셋\n' > "$STEWARD_STATE_DIR/notes/fix-review.md"
echo "워커 결과를 steward/fix에 남겼습니다"`)
	cfg := Config{Steward: true, Command: []string{manager, "--settings", "{settings}", "{prompt}"}}
	fixture, _ := filepath.Abs(fixtureDir)
	var out bytes.Buffer
	err = Run(context.Background(), Options{Fixture: fixture, Tasks: tasks, ConfigName: "B", Config: cfg, Reps: 1,
		WorkDir: t.TempDir(), Timeout: time.Minute, StewardBin: fakeSteward, Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range decodeResults(t, out.Bytes()) {
		if !r.Pass || r.Error != "" || len(r.MergedBranches) != 1 || r.MergedBranches[0] != "steward/fix" {
			t.Errorf("%s: 브랜치 병합 뒤 통과해야 함: %+v", r.Task, r)
		}
		if r.Interventions != 1 || r.Blocked != 1 || r.HookDenied != 1 || r.Rework != 1 || r.MustFix != 2 || r.Usage.Scope != "manager" {
			t.Errorf("%s: steward 지표: %+v", r.Task, r)
		}
	}
}

func TestParseOutput(t *testing.T) {
	stream := `{"type":"system","subtype":"init"}
{"type":"assistant","message":{}}
{"type":"result","result":"끝","total_cost_usd":1.5,"usage":{"input_tokens":10,"output_tokens":2}}
`
	if out, u := ParseOutput(stream); out != "끝" || !u.Known || u.CostUSD != 1.5 || u.InputTokens != 10 || u.OutputTokens != 2 {
		t.Fatalf("stream-json: %q %+v", out, u)
	}
	if out, u := ParseOutput("그냥 글\n"); out != "그냥 글\n" || u.Known {
		t.Fatalf("평문: %q %+v", out, u)
	}
	if out, u := ParseOutput(`{"result":"질문?"}`); out != "질문?" || u.Known {
		t.Fatalf("비용 없는 JSON: %q %+v", out, u)
	}
}

func TestLoadConfigs(t *testing.T) {
	cf, err := LoadConfigs(benchDir + "/configs.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"A", "B", "C"} {
		c, ok := cf.Configs[n]
		if !ok {
			t.Fatalf("구성 %s 없음", n)
		}
		if (n != "A") != c.Steward {
			t.Errorf("구성 %s steward=%v", n, c.Steward)
		}
	}
	dir := t.TempDir()
	for _, body := range []string{
		`{"version":2,"configs":{"A":{"command":["x","{prompt}"]}}}`,
		`{"version":1,"configs":{}}`,
		`{"version":1,"configs":{"A":{"command":["x"]}}}`,
		`{"version":1,"configs":{"A":{"command":["{prompt}"]}}}`,
		`{"version":1,"configs":{"A":{"command":["x","{prompt}","{settings}"]}}}`,
		`{"version":1,"configs":{"A":{"command":["x","{prompt}"],"prompt":"no task"}}}`,
		`{"version":1,"configs":{"a b":{"command":["x","{prompt}"]}}}`,
		`{"version":1,"configs":{"A":{"command":["x","{prompt}"],"extra":1}}}`,
	} {
		p := filepath.Join(dir, "c.json")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfigs(p); err == nil {
			t.Errorf("%s: 오류여야 함", body)
		}
	}
}

func TestSummarize(t *testing.T) {
	rs := []Result{
		{Version: 1, Task: "t1", Kind: "bug", Config: "A", Commit: "c1", DurationSec: 10, Grade: Grade{Pass: true, TestsPass: true, HiddenPass: true}, Usage: Usage{Known: true, CostUSD: 1, InputTokens: 100}},
		{Version: 1, Task: "t1", Kind: "bug", Config: "A", Commit: "c1", DurationSec: 30, Grade: Grade{TestsPass: true}},
		{Version: 1, Task: "t2", Kind: "ambiguous", Config: "B", Commit: "c1", DurationSec: 90, Grade: Grade{Pass: true, Asked: true}, Interventions: 2, MustFix: 3, Rework: 1, TimedOut: true},
	}
	s := Summarize(rs)
	if len(s.Configs) != 2 {
		t.Fatalf("구성: %+v", s.Configs)
	}
	a := s.Configs[0]
	if a.Runs != 2 || a.Passed != 1 || a.MedianSec != 20 || a.CostRuns != 1 || a.MeanCostUSD != 1 || a.HiddenDefects != 1 {
		t.Fatalf("A: %+v", a)
	}
	var buf bytes.Buffer
	s.WriteMarkdown(&buf)
	md := buf.String()
	for _, want := range []string{
		"| A | 2 | 1/2 (50%) | 20s | $1.000 (1/2) | 100 | 0 |",
		"| B | 1 | 1/1 (100%) | 1.5m | - | - | 2 | 0 | 0 | 1 | 3 | 1 | 0 | 1 | 0 | c1 |",
		"| t1 | bug | 1/2 | - |",
		"| t2 | ambiguous | - | 1/1 |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("표에 %q 없음:\n%s", want, md)
		}
	}
	p := filepath.Join(t.TempDir(), "r.jsonl")
	var lines bytes.Buffer
	for _, r := range rs {
		b, _ := json.Marshal(r)
		lines.Write(append(b, '\n'))
	}
	lines.WriteString("\n")
	if err := os.WriteFile(p, lines.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	back, err := ReadResults([]string{p})
	if err != nil || len(back) != 3 || back[2].MustFix != 3 {
		t.Fatalf("다시 읽기: %v %+v", err, back)
	}
	if err := os.WriteFile(p, []byte("{bad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadResults([]string{p}); err == nil || !strings.Contains(err.Error(), ":1:") {
		t.Fatalf("깨진 줄: %v", err)
	}
}
