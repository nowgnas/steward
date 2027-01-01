package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	all, err := LoadTasks(tasksDir)
	if err != nil {
		t.Fatal(err)
	}
	tasks := fixtureTasks(all) // replay 과제는 TestReplayRunFake가 따로 본다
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
{"version":1,"at":"$at","type":"hook_denied","tool":"Write","detail":"write_tool"}
{"version":1,"at":"$at","type":"hook_denied","tool":"Write","detail":"write_tool"}
{"version":1,"at":"$at","type":"hook_denied","tool":"Bash","detail":"rm -rf /secret/path"}
{"version":1,"at":"$at","type":"hook_denied","tool":"Bash","detail":"bash_unknown","kind":"go"}
{"version":1,"at":"$at","type":"hook_denied","tool":"Bash","detail":"bash_unknown","kind":"/secret/bin"}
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
		if r.Interventions != 1 || r.Blocked != 1 || r.HookDenied != 6 || r.Rework != 1 || r.MustFix != 2 || r.Usage.Scope != "manager" {
			t.Errorf("%s: steward 지표: %+v", r.Task, r)
		}
		// 사유 코드·명령 종류 모양이 아닌 값(명령 원문·경로 등)은 결과에 남기지 않고 other로 센다.
		wantBy := map[string]int{"Bash:unknown": 1, "Write:write_tool": 2, "Bash:other": 1,
			"Bash:bash_unknown:go": 1, "Bash:bash_unknown:other": 1}
		if !reflect.DeepEqual(r.HookDeniedBy, wantBy) {
			t.Errorf("%s: hookDeniedBy = %v, want %v", r.Task, r.HookDeniedBy, wantBy)
		}
	}
}

func TestHookDenialKey(t *testing.T) {
	for _, c := range []struct{ tool, detail, kind, want string }{
		{"Write", "write_tool", "", "Write:write_tool"},
		{"Bash", "bash_unknown", "go", "Bash:bash_unknown:go"},
		{"Bash", "bash_unknown", "/usr/bin/secret", "Bash:bash_unknown:other"},
		{"Bash", "bash_unknown", "Go test", "Bash:bash_unknown:other"},
		{"Bash", "bash_unknown", strings.Repeat("a", 33), "Bash:bash_unknown:other"},
		{"Bash", "", "", "Bash:unknown"},
		{"", "", "", "unknown:unknown"},
		{"Bash", "cat /etc/passwd", "", "Bash:other"},
		{"mcp__x__y", "unknown_tool", "", "mcp__x__y:unknown_tool"},
		{"Bash", strings.Repeat("a", 65), "", "Bash:other"},
		{"mcp__my-server__do-thing", "unknown_tool", "", "mcp__my-server__do-thing:unknown_tool"},
		{"Bash", "bash-unknown", "", "Bash:other"},
		{"../etc/passwd", "write_tool", "", "other:write_tool"},
		{"Bash|x", "a\nb", "", "other:other"},
	} {
		if got := HookDenialKey(c.tool, c.detail, c.kind); got != c.want {
			t.Errorf("HookDenialKey(%q, %q, %q) = %q, want %q", c.tool, c.detail, c.kind, got, c.want)
		}
		if got := CleanHookDenialKey(c.want); got != c.want {
			t.Errorf("CleanHookDenialKey(%q) = %q, 그대로여야 함", c.want, got)
		}
	}
	if got := CleanHookDenialKey("Bash:bash_unknown:go:extra"); got != "Bash:bash_unknown:other" {
		t.Errorf("칸이 넘치는 키 = %q", got)
	}
}

func TestSummarizeHookDenials(t *testing.T) {
	rs := []Result{
		{Version: 1, Task: "t1", Config: "B", HookDenied: 3, HookDeniedBy: map[string]int{"Bash:bash_unknown": 2, "Write:write_tool": 1}},
		{Version: 1, Task: "t2", Config: "B", HookDenied: 1, HookDeniedBy: map[string]int{"Bash:bash_unknown": 1}},
		// 사유 필드가 없던 예전 결과: 횟수만 있다.
		{Version: 1, Task: "t1", Config: "C", HookDenied: 2},
		{Version: 1, Task: "t1", Config: "A"},
	}
	s := Summarize(rs)
	byName := map[string]ConfigSummary{}
	for _, c := range s.Configs {
		byName[c.Config] = c
	}
	if got := byName["B"].HookDeniedBy; !reflect.DeepEqual(got, map[string]int{"Bash:bash_unknown": 3, "Write:write_tool": 1}) {
		t.Fatalf("B: %v", got)
	}
	if got := byName["C"].HookDeniedBy; !reflect.DeepEqual(got, map[string]int{HookDeniedUnrecorded: 2}) {
		t.Fatalf("C: %v", got)
	}
	if byName["A"].HookDeniedBy != nil {
		t.Fatalf("A: %v", byName["A"].HookDeniedBy)
	}
	top := byName["B"].TopHookDenials(1)
	if len(top) != 1 || top[0] != (HookDenialCount{"Bash:bash_unknown", 3}) {
		t.Fatalf("상위 1개: %+v", top)
	}

	var buf bytes.Buffer
	s.WriteMarkdown(&buf)
	md := buf.String()
	for _, want := range []string{
		"## 구성별 hook 차단 사유(상위 5개)",
		"| B | Bash:bash_unknown | 3 | 75.0% |",
		"| B | Write:write_tool | 1 | 25.0% |",
		"| C | " + HookDeniedUnrecorded + " | 2 | 100.0% |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("요약에 %q 없음:\n%s", want, md)
		}
	}
	section, _, _ := strings.Cut(md[strings.Index(md, "hook 차단 사유"):], "## 과제별 통과")
	if strings.Contains(section, "| A | ") {
		t.Errorf("차단 없는 구성 A가 사유 표에 있음:\n%s", md)
	}

	// 상위 N개를 넘는 사유는 개수만 보인다.
	many, total := map[string]int{}, 0
	for i := 0; i < HookDenialTopN+2; i++ {
		many[fmt.Sprintf("Tool%d:code", i)] = i + 1
		total += i + 1
	}
	s = Summarize([]Result{{Version: 1, Task: "t", Config: "B", HookDenied: total, HookDeniedBy: many}})
	buf.Reset()
	s.WriteMarkdown(&buf)
	// 상위 5개는 7·6·5·4·3, 나머지 2개는 2+1=3, 전체 28.
	if !strings.Contains(buf.String(), "| B | 그 밖의 사유 2개 | 3 | 10.7% |") {
		t.Errorf("나머지 사유 줄 없음:\n%s", buf.String())
	}

	// JSON 요약에도 사유가 들어간다.
	b, err := json.Marshal(Summarize(rs))
	if err != nil || !strings.Contains(string(b), `"hookDeniedBy":{"Bash:bash_unknown":3,"Write:write_tool":1}`) {
		t.Fatalf("JSON: %v %s", err, b)
	}
}

// TestSummarizeHookDenialsUntrusted는 결과 파일의 hookDeniedBy를 믿지 않고 키를 다시 거르며, 사유별 합계를
// 늘 hookDenied와 맞추는지 본다(부분 기록·합계 초과·잘못된 키).
func TestSummarizeHookDenialsUntrusted(t *testing.T) {
	rs := []Result{
		// 일부만 기록: 모자란 1회는 사유 기록 없음.
		{Version: 1, Task: "t1", Config: "B", HookDenied: 3, HookDeniedBy: map[string]int{"Write:write_tool": 2}},
		// 합계 초과: 사유를 버리고 전체를 불일치로 센다.
		{Version: 1, Task: "t2", Config: "B", HookDenied: 2, HookDeniedBy: map[string]int{"Write:write_tool": 5}},
		// 표를 깨거나 경로가 든 키, 0·음수 횟수.
		{Version: 1, Task: "t3", Config: "B", HookDenied: 3, HookDeniedBy: map[string]int{
			"Bash|x:y\nz": 1, "/home/u/.ssh/id:write_tool": 1, "Write:write_tool": 1, "Edit:write_tool": 0, "Read:x": -2}},
		// 차단 0회인데 사유가 있으면 무시한다.
		{Version: 1, Task: "t4", Config: "B", HookDeniedBy: map[string]int{"Write:write_tool": 4}},
		// 음수 차단 수는 0으로 본다(구성 합계를 줄이지 않음).
		{Version: 1, Task: "t5", Config: "B", HookDenied: -2, HookDeniedBy: map[string]int{"Write:write_tool": 1}},
	}
	s := Summarize(rs)
	c := s.Configs[0]
	want := map[string]int{
		"Write:write_tool":   3,
		HookDeniedUnrecorded: 1,
		HookDeniedMismatch:   2,
		"other:other":        1,
		"other:write_tool":   1,
	}
	if !reflect.DeepEqual(c.HookDeniedBy, want) {
		t.Fatalf("hookDeniedBy = %v, want %v", c.HookDeniedBy, want)
	}
	sum := 0
	for _, n := range c.HookDeniedBy {
		sum += n
	}
	if sum != c.HookDenied || c.HookDenied != 8 {
		t.Fatalf("사유 합계 %d, hookDenied %d", sum, c.HookDenied)
	}
	var buf bytes.Buffer
	s.WriteMarkdown(&buf)
	md := buf.String()
	if strings.Contains(md, "Bash|x") || strings.Contains(md, ".ssh") {
		t.Fatalf("걸러지지 않은 키가 출력됨:\n%s", md)
	}
	if !strings.Contains(md, "| B | Write:write_tool | 3 | 37.5% |") {
		t.Fatalf("비율 분모는 hookDenied 합계여야 함:\n%s", md)
	}
}

func TestReadResultsOldFormat(t *testing.T) {
	// hookDeniedBy가 생기기 전 결과 줄.
	old := `{"version":1,"task":"t1","kind":"bug","config":"B","rep":1,"startedAt":"2026-12-23T00:00:00Z","durationSec":12,"exitCode":0,"pass":true,"usage":{"known":false},"workers":1,"hookDenied":1}`
	p := filepath.Join(t.TempDir(), "old.jsonl")
	if err := os.WriteFile(p, []byte(old+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rs, err := ReadResults([]string{p})
	if err != nil || len(rs) != 1 || rs[0].HookDenied != 1 || rs[0].HookDeniedBy != nil {
		t.Fatalf("예전 결과: %v %+v", err, rs)
	}
	var buf bytes.Buffer
	Summarize(rs).WriteMarkdown(&buf)
	if !strings.Contains(buf.String(), "| B | "+HookDeniedUnrecorded+" | 1 | 100.0% |") {
		t.Errorf("예전 결과 요약:\n%s", buf.String())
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
	if strings.Contains(md, "hook 차단 사유") {
		t.Errorf("차단이 없으면 사유 표를 쓰지 않아야 함:\n%s", md)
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
