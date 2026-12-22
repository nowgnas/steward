package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

// Scenario는 장애 주입 시나리오 하나다. Run은 실제 결과 요약과 감지까지 걸린 시간을 돌려주고,
// 기대와 다르면 오류를 돌려준다.
type Scenario struct {
	Name     string
	Expected string
	Config   map[string]any
	Run      func(ctx context.Context, e *Env) (actual string, elapsed time.Duration, err error)
}

// FaultScenarios는 make e2e가 실행하는 장애 주입 시나리오 6건이다.
func FaultScenarios() []Scenario {
	return []Scenario{
		{
			Name:     "1. 한도 오류(429) 출력 후 비0 종료",
			Expected: "limits.json에 claude 쿨다운 기록, route --live가 codex로 폴백",
			Run:      scenarioRateLimit,
		},
		{
			Name:     "2. 모델 미지원 오류 출력 후 비0 종료",
			Expected: "쿨다운 기록 없음, 모델 오류로 구분(stderr·worker_run_failed 이벤트), codex 가용 유지",
			Run:      scenarioModelUnsupported,
		},
		{
			Name:     "3. 출력 없이 멈춘 워커(살아 있는 PID)",
			Expected: "status --json Attention에 no_output(멈춤 직후엔 없음)",
			Config:   map[string]any{"staleIdleMinutes": 1},
			Run:      scenarioSilentHang,
		},
		{
			Name:     "4. 워커 실행 중 SIGKILL 강제 종료",
			Expected: "workers.json PID가 남고 status --json Attention에 process_gone",
			Run:      scenarioKilled,
		},
		{
			Name:     "5. 상태 파일 손상(깨진 JSON·version 99)",
			Expected: "state_error 표시, 손상되지 않은 섹션은 정상 표시, 파일은 그대로",
			Run:      scenarioCorruptState,
		},
		{
			Name:     "6. 이벤트 로그 회전 중 동시 쓰기",
			Expected: "events.jsonl + events.jsonl.1 합쳐 유실 0건·파싱 오류 0건",
			Run:      scenarioRotation,
		},
	}
}

// RunScenario는 root 아래 새 Env에서 시나리오 하나를 실행해 표의 한 줄을 만든다.
func RunScenario(ctx context.Context, bin, root string, sc Scenario) (Row, error) {
	row := Row{Scenario: sc.Name, Expected: sc.Expected}
	e, err := NewEnv(ctx, bin, root, Options{Config: sc.Config})
	if err != nil {
		row.Actual = "환경 준비 실패"
		return row, err
	}
	actual, elapsed, err := sc.Run(ctx, e)
	row.Actual, row.Elapsed, row.Pass = actual, elapsed, err == nil
	if err != nil && row.Actual == "" {
		row.Actual = "실패: " + firstLine(err.Error())
	}
	return row, err
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// limitsDoc은 limits.json 형식이다.
type limitsDoc struct {
	Version int `json:"version"`
	Limits  []struct {
		CLI   string    `json:"cli"`
		Until time.Time `json:"until"`
	} `json:"limits"`
}

func (e *Env) readLimits() (limitsDoc, bool, error) {
	var doc limitsDoc
	data, err := os.ReadFile(filepath.Join(e.StateDir, "limits.json"))
	if errors.Is(err, os.ErrNotExist) {
		return doc, false, nil
	}
	if err != nil {
		return doc, false, err
	}
	return doc, true, json.Unmarshal(data, &doc)
}

// eventLine은 events.jsonl 한 줄 중 시나리오가 보는 필드다.
type eventLine struct {
	Version int    `json:"version"`
	Type    string `json:"type"`
	Slug    string `json:"slug"`
	CLI     string `json:"cli"`
	Detail  string `json:"detail"`
}

// readEvents는 events.jsonl.1 → events.jsonl 순으로 모든 줄을 해석한다. 해석할 수 없는 줄은 bad에 센다.
func (e *Env) readEvents() (events []eventLine, bad int, err error) {
	for _, name := range []string{"events.jsonl.1", "events.jsonl"} {
		got, n, err := e.readEventFile(name)
		if err != nil {
			return nil, 0, err
		}
		events, bad = append(events, got...), bad+n
	}
	return events, bad, nil
}

// readEventFile은 상태 폴더의 이벤트 파일 하나를 해석한다. 파일이 없으면 빈 결과다.
func (e *Env) readEventFile(name string) (events []eventLine, bad int, err error) {
	data, err := os.ReadFile(filepath.Join(e.StateDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev eventLine
		if json.Unmarshal(line, &ev) != nil || ev.Version != 1 || ev.Type == "" {
			bad++
			continue
		}
		events = append(events, ev)
	}
	return events, bad, sc.Err()
}

func scenarioRateLimit(ctx context.Context, e *Env) (string, time.Duration, error) {
	if err := e.FakeCLI("claude", `echo "working on it"
echo "API Error: 429 Too Many Requests (rate_limit_error)" >&2
exit 1`); err != nil {
		return "", 0, err
	}
	wt, err := e.AddWorker(ctx, "limit-hit", "claude")
	if err != nil {
		return "", 0, err
	}
	start := time.Now()
	r, err := e.Steward(ctx, wt, "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude", "-p", "do the task")
	if err != nil {
		return "", 0, err
	}
	if r.Code != 1 {
		return "", 0, fmt.Errorf("worker run 종료 코드 = %d, want 1(워커 종료 코드 전달)\n%s", r.Code, r)
	}
	doc, ok, err := e.readLimits()
	if err != nil || !ok {
		return "", 0, fmt.Errorf("limits.json을 읽지 못함(있음 %v): %v\n%s", ok, err, r)
	}
	var until time.Time
	for _, l := range doc.Limits {
		if l.CLI == "claude" {
			until = l.Until
		}
	}
	if !until.After(time.Now()) {
		return "", 0, fmt.Errorf("limits.json에 claude 쿨다운이 없음: %+v", doc)
	}
	var live struct {
		CLI     string `json:"cli"`
		Skipped []struct {
			CLI string `json:"cli"`
		} `json:"skipped"`
	}
	if err := e.StewardJSON(ctx, e.Repo, &live, "route", "--task", "impl", "--live", "--json"); err != nil {
		return "", 0, err
	}
	elapsed := time.Since(start)
	if live.CLI == "claude" || live.CLI == "" {
		return "", elapsed, fmt.Errorf("route --live가 claude를 피하지 않음: %+v", live)
	}
	skipped := len(live.Skipped) > 0 && live.Skipped[0].CLI == "claude"
	if !skipped {
		return "", elapsed, fmt.Errorf("route --live skipped에 claude가 없음: %+v", live)
	}
	events, _, err := e.readEvents()
	if err != nil {
		return "", elapsed, err
	}
	if !hasEvent(events, "cli_limited", "", "claude") {
		return "", elapsed, fmt.Errorf("cli_limited 이벤트가 없음: %+v", events)
	}
	return fmt.Sprintf("exit 1, claude 쿨다운 %s 기록, route --live → %s(claude skipped), cli_limited 이벤트",
		until.Sub(time.Now()).Round(time.Minute), live.CLI), elapsed, nil
}

func hasEvent(events []eventLine, typ, slug, cli string) bool {
	for _, ev := range events {
		if ev.Type == typ && (slug == "" || ev.Slug == slug) && (cli == "" || ev.CLI == cli) {
			return true
		}
	}
	return false
}

func scenarioModelUnsupported(ctx context.Context, e *Env) (string, time.Duration, error) {
	if err := e.FakeCLI("codex", `echo "ERROR: The 'gpt-x' model is not supported when using Codex with a ChatGPT account." >&2
exit 1`); err != nil {
		return "", 0, err
	}
	wt, err := e.AddWorker(ctx, "bad-model", "codex")
	if err != nil {
		return "", 0, err
	}
	start := time.Now()
	r, err := e.Steward(ctx, wt, "worker", "run", "--cli", "codex", "--dir", wt, "--", "codex", "exec", "do the task")
	if err != nil {
		return "", 0, err
	}
	elapsed := time.Since(start)
	if r.Code != 1 {
		return "", elapsed, fmt.Errorf("worker run 종료 코드 = %d, want 1\n%s", r.Code, r)
	}
	if !strings.Contains(r.Stderr, "모델 오류") || !strings.Contains(r.Stderr, "쿨다운은 기록하지 않았습니다") {
		return "", elapsed, fmt.Errorf("stderr에 모델 오류 안내가 없음\n%s", r)
	}
	doc, ok, err := e.readLimits()
	if err != nil {
		return "", elapsed, err
	}
	for _, l := range doc.Limits {
		if l.CLI == "codex" {
			return "", elapsed, fmt.Errorf("모델 오류인데 codex 쿨다운이 기록됨: %+v", doc)
		}
	}
	events, _, err := e.readEvents()
	if err != nil {
		return "", elapsed, err
	}
	if hasEvent(events, "cli_limited", "", "") {
		return "", elapsed, fmt.Errorf("모델 오류인데 cli_limited 이벤트가 있음: %+v", events)
	}
	modelEvent := false
	for _, ev := range events {
		if ev.Type == "worker_run_failed" && ev.Slug == "bad-model" && strings.HasPrefix(ev.Detail, "model unsupported") {
			modelEvent = true
		}
	}
	if !modelEvent {
		return "", elapsed, fmt.Errorf("worker_run_failed(model unsupported) 이벤트가 없음: %+v", events)
	}
	s, err := e.Status(ctx)
	if err != nil {
		return "", elapsed, err
	}
	for _, c := range s.CLIs {
		if c.CLI == "codex" && !c.Available {
			return "", elapsed, fmt.Errorf("status에서 codex가 쿨다운으로 보임: %+v", s.CLIs)
		}
	}
	file := "limits.json 없음"
	if ok {
		file = "limits.json에 codex 없음"
	}
	return fmt.Sprintf("exit 1, %s, stderr \"모델 오류\", worker_run_failed(model unsupported), codex 가용", file), elapsed, nil
}

// startedWorker는 백그라운드로 띄운 steward worker start와 기록된 워커 PID다.
type startedWorker struct {
	cmd  *exec.Cmd
	done chan error
	pid  int
}

// startHeadless는 steward worker start(headless)를 자기 프로세스 그룹으로 띄우고, workers.json에 살아 있는 워커 PID가
// 기록될 때까지 기다린다.
func (e *Env) startHeadless(ctx context.Context, slug string) (*startedWorker, error) {
	prompt, err := e.WritePrompt(slug, "e2e: do the task")
	if err != nil {
		return nil, err
	}
	cmd := e.Command(ctx, e.Repo, "worker", "start", slug, "--prompt-file", prompt)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	sw := &startedWorker{cmd: cmd, done: make(chan error, 1)}
	go func() { sw.done <- cmd.Wait() }()
	err = Poll(ctx, 15*time.Second, 50*time.Millisecond, func() (bool, error) {
		select {
		case err := <-sw.done:
			sw.done <- err
			return false, fmt.Errorf("worker start가 먼저 끝남(%v): %s", err, out.String())
		default:
		}
		s, err := e.Status(ctx)
		if err != nil {
			return false, err
		}
		for _, w := range s.Workers {
			if w.Slug == slug && w.PID > 0 && w.Alive != nil && *w.Alive {
				sw.pid = w.PID
				return true, nil
			}
		}
		return false, fmt.Errorf("워커 PID가 아직 없음: %+v", s.Workers)
	})
	if err != nil {
		sw.stop()
		return nil, err
	}
	return sw, nil
}

// stop은 steward와 워커를 끝내고 거둔다. 시나리오가 실패해도 프로세스를 남기지 않는다.
func (sw *startedWorker) stop() {
	if sw.cmd.Process != nil {
		_ = syscall.Kill(-sw.cmd.Process.Pid, syscall.SIGKILL)
	}
	if sw.pid > 0 {
		_ = syscall.Kill(-sw.pid, syscall.SIGKILL)
		_ = syscall.Kill(sw.pid, syscall.SIGKILL)
	}
	select {
	case <-sw.done:
	case <-time.After(5 * time.Second):
	}
	if sw.pid > 0 {
		Reap(sw.pid)
	}
}

func scenarioSilentHang(ctx context.Context, e *Env) (string, time.Duration, error) {
	// 출력 없이 오래 멈춘 워커. stdin은 steward가 비워 주므로 sleep으로 무출력 대기를 재현한다.
	if err := e.FakeCLI("claude", `exec sleep 300`); err != nil {
		return "", 0, err
	}
	if _, err := e.AddWorker(ctx, "hung", "claude"); err != nil {
		return "", 0, err
	}
	sw, err := e.startHeadless(ctx, "hung")
	if err != nil {
		return "", 0, err
	}
	defer sw.stop()

	s, err := e.Status(ctx)
	if err != nil {
		return "", 0, err
	}
	if len(s.Attention) != 0 {
		return "", 0, fmt.Errorf("방금 시작한 워커에 확인 필요 항목이 있음(오탐): %s", s.Kinds())
	}
	// 실제로 staleIdleMinutes(1분)를 기다리지 않고 headless 로그의 마지막 출력 시각만 2분 전으로 돌린다.
	// workers.json의 updatedAt은 그 뒤에 지금으로 갱신해, 실행 중 상태 변경·세션 id 기록으로 기록이 바뀐 뒤
	// 출력이 멈춘 경우를 재현한다(status는 updatedAt을 활동으로 보지 않으므로 시작 직후 갱신과 경쟁하지 않는다).
	logPath := filepath.Join(e.StateDir, "logs", "hung.log")
	past := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(logPath, past, past); err != nil {
		return "", 0, fmt.Errorf("headless 로그 시각을 바꾸지 못함: %w", err)
	}
	if err := e.setWorkerUpdatedAt("hung", time.Now()); err != nil {
		return "", 0, fmt.Errorf("workers.json updatedAt을 바꾸지 못함: %w", err)
	}
	start := time.Now()
	var last Snapshot
	err = Poll(ctx, 10*time.Second, 100*time.Millisecond, func() (bool, error) {
		var err error
		last, err = e.Status(ctx)
		return err == nil && last.HasAttention("no_output", "hung"), err
	})
	elapsed := time.Since(start)
	if err != nil {
		return "", elapsed, fmt.Errorf("no_output이 드러나지 않음 %s: %v", last.Kinds(), err)
	}
	if last.HasAttention("process_gone", "hung") || last.HasAttention("stale", "hung") {
		return "", elapsed, fmt.Errorf("살아 있는 워커가 process_gone·stale로 보임: %s", last.Kinds())
	}
	return fmt.Sprintf("시작 직후 Attention 0건 → updatedAt 갱신 뒤 로그 무출력 2분(staleIdleMinutes 1) 후 no_output(PID %d 생존) %s", sw.pid, last.Kinds()), elapsed, nil
}

// setWorkerUpdatedAt은 slug 워커의 updatedAt을 at으로 바꾼다(steward와 같은 잠금으로 workers.json을 고침).
func (e *Env) setWorkerUpdatedAt(slug string, at time.Time) error {
	found := false
	err := state.Open(e.StateDir).UpdateWorkers(func(list []state.Worker) ([]state.Worker, error) {
		for i := range list {
			if list[i].Slug == slug {
				list[i].UpdatedAt, found = at.UTC(), true
			}
		}
		return list, nil
	})
	if err == nil && !found {
		err = fmt.Errorf("워커 %s 기록이 없음", slug)
	}
	return err
}

// scenarioKilled는 하위 프로세스 수거자(BecomeSubreaper, TestFaultInjection 시작 시 설정)가 있어야
// 죽은 워커를 거둬 alive=false로 볼 수 있다.
func scenarioKilled(ctx context.Context, e *Env) (string, time.Duration, error) {
	if err := e.FakeCLI("claude", `echo "started"
exec sleep 300`); err != nil {
		return "", 0, err
	}
	if _, err := e.AddWorker(ctx, "crash", "claude"); err != nil {
		return "", 0, err
	}
	sw, err := e.startHeadless(ctx, "crash")
	if err != nil {
		return "", 0, err
	}
	defer sw.stop()

	// steward(worker start)가 PID를 정리하지 못하게 먼저 죽이고, 고아가 된 워커를 SIGKILL로 죽인다.
	start := time.Now()
	if err := syscall.Kill(sw.cmd.Process.Pid, syscall.SIGKILL); err != nil {
		return "", 0, err
	}
	select {
	case <-sw.done:
		sw.done <- nil
	case <-time.After(5 * time.Second):
		return "", 0, errors.New("SIGKILL 뒤에도 steward가 끝나지 않음")
	}
	if err := syscall.Kill(sw.pid, syscall.SIGKILL); err != nil {
		return "", 0, fmt.Errorf("워커 PID %d SIGKILL 실패: %w", sw.pid, err)
	}
	Reap(sw.pid)

	var last Snapshot
	err = Poll(ctx, 10*time.Second, 50*time.Millisecond, func() (bool, error) {
		var err error
		last, err = e.Status(ctx)
		return err == nil && last.HasAttention("process_gone", "crash"), err
	})
	elapsed := time.Since(start)
	if err != nil {
		return "", elapsed, fmt.Errorf("process_gone이 드러나지 않음 %s: %v", last.Kinds(), err)
	}
	for _, w := range last.Workers {
		if w.Slug == "crash" && (w.PID != sw.pid || w.Alive == nil || *w.Alive) {
			return "", elapsed, fmt.Errorf("workers.json의 PID 기록이 기대와 다름: %+v", w)
		}
	}
	return fmt.Sprintf("steward·워커 SIGKILL 후 workers.json PID %d 남음(alive=false), Attention process_gone", sw.pid), elapsed, nil
}

func scenarioCorruptState(ctx context.Context, e *Env) (string, time.Duration, error) {
	if _, err := e.AddWorker(ctx, "intact", "claude"); err != nil {
		return "", 0, err
	}
	if r, err := e.Steward(ctx, e.Repo, "route", "report", "--cli", "codex", "--status", "limited"); err != nil || r.Code != 0 {
		return "", 0, fmt.Errorf("route report 실패: %v %s", err, r)
	}
	cases := []struct {
		file, content, wantErr, intactSection, intactText string
	}{
		{"limits.json", `{"version":1,"limits":[{"cli":`, "cooldown records", "Workers", "intact"},
		{"workers.json", `{"version":99,"workers":[]}`, "version 99", "CLI usage", "✗ cooldown"},
	}
	var total time.Duration
	var notes []string
	for _, c := range cases {
		path := filepath.Join(e.StateDir, c.file)
		orig, err := os.ReadFile(path)
		if err != nil {
			return "", total, err
		}
		if err := os.WriteFile(path, []byte(c.content), 0o600); err != nil {
			return "", total, err
		}
		start := time.Now()
		s, err := e.Status(ctx)
		if err != nil {
			return "", total, fmt.Errorf("%s 손상 시 status --json 실패: %w", c.file, err)
		}
		r, err := e.Steward(ctx, e.Repo, "status", "--no-color", "--width", "120")
		total += time.Since(start)
		if err != nil {
			return "", total, err
		}
		if !s.HasAttention("state_error", "") || len(s.Errors) != 1 || !strings.Contains(s.Errors[0], c.wantErr) {
			return "", total, fmt.Errorf("%s: state_error 기대, attention %s errors %q", c.file, s.Kinds(), s.Errors)
		}
		switch c.file {
		case "limits.json":
			if len(s.Workers) != 1 || s.Workers[0].Slug != "intact" {
				return "", total, fmt.Errorf("limits.json 손상인데 워커 섹션이 비정상: %+v", s.Workers)
			}
		case "workers.json":
			cooling := false
			for _, cl := range s.CLIs {
				cooling = cooling || (cl.CLI == "codex" && !cl.Available)
			}
			if !cooling {
				return "", total, fmt.Errorf("workers.json 손상인데 CLI 쿨다운 섹션이 비정상: %+v", s.CLIs)
			}
		}
		if r.Code != 0 || !strings.Contains(r.Stdout, "state error") || !sectionContains(r.Stdout, c.intactSection, c.intactText) {
			return "", total, fmt.Errorf("%s 손상 시 화면 출력이 기대와 다름(%s 섹션에 %q):\n%s", c.file, c.intactSection, c.intactText, r)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != c.content {
			return "", total, fmt.Errorf("status가 손상된 %s를 바꾸거나 옮김: %v", c.file, err)
		}
		notes = append(notes, fmt.Sprintf("%s → state_error, %s 정상", c.file, c.intactSection))
		if err := os.WriteFile(path, orig, 0o600); err != nil {
			return "", total, err
		}
	}
	return strings.Join(notes, "; ") + ", 파일 그대로(status는 옮기지 않음)", total, nil
}

// sectionContains는 화면 출력에서 title로 시작하는 섹션(■ 머리줄부터 다음 ■ 전까지)에 text가 있는지 본다.
func sectionContains(out, title, text string) bool {
	for _, sec := range strings.Split(out, "■ ")[1:] {
		if strings.HasPrefix(sec, title) {
			return strings.Contains(sec, text)
		}
	}
	return false
}

// rotationLimit은 internal/state의 회전 기준(internal/state/events.go:20의 maxEventsBytes, 1MB)이다.
const rotationLimit = 1 << 20

func scenarioRotation(ctx context.Context, e *Env) (string, time.Duration, error) {
	const writers, perWriter = 8, 25
	// 회전 기준 바로 아래까지 유효한 이벤트로 채워, 동시 쓰기 도중에 회전이 일어나게 한다.
	// 동시 쓰기 총량(약 30KB)이 기준보다 훨씬 작아 회전은 한 번만 일어난다(events.jsonl.1은 한 세대만 남김).
	path := filepath.Join(e.StateDir, "events.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, err
	}
	w := bufio.NewWriter(f)
	prefill, size := 0, 0
	at := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	for {
		line := fmt.Sprintf(`{"version":1,"at":%q,"type":"worker_added","slug":"pre-%06d","detail":"prefill"}`+"\n", at, prefill)
		if size+len(line) > rotationLimit-12<<10 {
			break
		}
		w.WriteString(line)
		size += len(line)
		prefill++
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}

	start := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, writers*perWriter)
	for p := 0; p < writers; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				slug := fmt.Sprintf("rot-p%d-i%02d", p, i)
				r, err := e.Steward(ctx, e.Repo, "review", "record", "--slug", slug, "--cli", "claude", "--model", "claude-opus-5-5")
				if err == nil && (r.Code != 0 || strings.Contains(r.Stderr, "이벤트를 기록하지 못했습니다")) {
					err = fmt.Errorf("review record %s: %s", slug, r)
				}
				if err != nil {
					errs <- err
					return
				}
			}
		}(p)
	}
	wg.Wait()
	elapsed := time.Since(start)
	close(errs)
	if err := <-errs; err != nil {
		return "", elapsed, err
	}

	rotated, err := os.Stat(path + ".1")
	if err != nil {
		return "", elapsed, fmt.Errorf("회전이 일어나지 않음(events.jsonl.1 없음): %w", err)
	}
	// .1에 동시 쓰기 중 기록된 이벤트가 있어야 회전이 미리 채운 이벤트 뒤·동시 쓰기 도중에 일어난 것이다.
	old, _, err := e.readEventFile("events.jsonl.1")
	if err != nil {
		return "", elapsed, err
	}
	rotatedConcurrent := 0
	for _, ev := range old {
		if strings.HasPrefix(ev.Slug, "rot-") {
			rotatedConcurrent++
		}
	}
	if rotatedConcurrent == 0 {
		return "", elapsed, errors.New("events.jsonl.1에 동시 쓰기 이벤트가 없음(회전이 동시 쓰기 도중에 일어나지 않음)")
	}
	cur, err := os.Stat(path)
	if err != nil {
		return "", elapsed, err
	}
	if cur.Size() > rotationLimit {
		return "", elapsed, fmt.Errorf("회전 뒤 events.jsonl이 기준보다 큼: %d", cur.Size())
	}
	events, bad, err := e.readEvents()
	if err != nil {
		return "", elapsed, err
	}
	seen := map[string]int{}
	for _, ev := range events {
		seen[ev.Slug]++
	}
	var missing, dup []string
	for i := 0; i < prefill; i++ {
		check(seen, fmt.Sprintf("pre-%06d", i), &missing, &dup)
	}
	for p := 0; p < writers; p++ {
		for i := 0; i < perWriter; i++ {
			check(seen, fmt.Sprintf("rot-p%d-i%02d", p, i), &missing, &dup)
		}
	}
	want := prefill + writers*perWriter
	if bad > 0 || len(missing) > 0 || len(dup) > 0 || len(events) != want {
		return "", elapsed, fmt.Errorf("파싱 오류 %d줄, 유실 %d건 %v, 중복 %d건 %v, 합계 %d/%d",
			bad, len(missing), head(missing), len(dup), head(dup), len(events), want)
	}
	s, err := e.Status(ctx)
	if err != nil {
		return "", elapsed, err
	}
	if len(s.Errors) != 0 {
		return "", elapsed, fmt.Errorf("회전 뒤 status 오류: %q", s.Errors)
	}
	return fmt.Sprintf("%d개 프로세스×%d건 동시 기록 중 회전 1회(.1 %dKB에 동시 기록 %d건, 현재 %dKB), %d/%d건 보존, 유실·파싱 오류 0",
		writers, perWriter, rotated.Size()>>10, rotatedConcurrent, cur.Size()>>10, len(events), want), elapsed, nil
}

func check(seen map[string]int, slug string, missing, dup *[]string) {
	switch n := seen[slug]; {
	case n == 0:
		*missing = append(*missing, slug)
	case n > 1:
		*dup = append(*dup, slug)
	}
}

func head(s []string) []string {
	if len(s) > 5 {
		return s[:5]
	}
	return s
}
