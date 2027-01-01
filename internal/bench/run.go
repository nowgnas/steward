package bench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/review"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// 명령·지시문 템플릿의 자리표시자.
const (
	PlaceholderPrompt   = "{prompt}"   // 완성한 지시문(명령에서)
	PlaceholderRepo     = "{repo}"     // 작업 폴더(git 저장소) 절대 경로
	PlaceholderSettings = "{settings}" // steward 구성: 관리 세션 hook을 건 Claude Code 설정 파일
	PlaceholderTask     = "{task}"     // 과제 요청(prompt.md, 지시문 템플릿에서)
)

// Config는 비교 구성 하나(A·B·C 등)다. bench/configs.json의 configs 값이다.
type Config struct {
	Description string `json:"description"`
	// Steward면 실행마다 격리한 steward 상태 폴더·설정과 관리 세션 hook 설정 파일을 만들어 넘긴다.
	Steward bool `json:"steward,omitempty"`
	// Command는 작업 폴더에서 셸 없이 실행할 명령이다({prompt}·{repo}·{settings}).
	Command []string `json:"command"`
	// Prompt는 지시문 템플릿이다({task}·{repo}). 비면 "{task}"다.
	Prompt string `json:"prompt,omitempty"`
	// TimeoutMinutes는 실행 하나의 시간 제한(분)이다. 0이면 Options.Timeout을 쓴다.
	TimeoutMinutes int `json:"timeoutMinutes,omitempty"`
}

// ConfigFile은 bench/configs.json이다.
type ConfigFile struct {
	Version int               `json:"version"`
	Configs map[string]Config `json:"configs"`
}

var configNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// ValidConfigName은 구성 이름이 영문·숫자로 시작하고 영문·숫자·_-만 쓴 32자 이하인지 본다.
func ValidConfigName(name string) bool { return configNamePattern.MatchString(name) }

// LoadConfigs는 구성 파일을 읽고 형식을 확인한다.
func LoadConfigs(path string) (ConfigFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ConfigFile{}, err
	}
	var cf ConfigFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cf); err != nil {
		return ConfigFile{}, fmt.Errorf("구성 파일 형식(%s): %w", path, err)
	}
	if cf.Version != 1 {
		return ConfigFile{}, fmt.Errorf("구성 파일 version %d는 모릅니다(1만 읽음)", cf.Version)
	}
	if len(cf.Configs) == 0 {
		return ConfigFile{}, errors.New("구성이 없습니다")
	}
	for name, c := range cf.Configs {
		if !ValidConfigName(name) {
			return ConfigFile{}, fmt.Errorf("구성 이름 %q는 영문·숫자·_-만 씁니다", name)
		}
		if len(c.Command) == 0 || c.Command[0] == "" || strings.Contains(c.Command[0], "{") {
			return ConfigFile{}, fmt.Errorf("구성 %s: command가 비었거나 실행 파일 자리에 자리표시자가 있습니다", name)
		}
		joined := strings.Join(c.Command, "\x00")
		if !strings.Contains(joined, PlaceholderPrompt) {
			return ConfigFile{}, fmt.Errorf("구성 %s: command에 %s가 없습니다", name, PlaceholderPrompt)
		}
		if strings.Contains(joined, PlaceholderSettings) && !c.Steward {
			return ConfigFile{}, fmt.Errorf("구성 %s: %s는 steward 구성에서만 씁니다", name, PlaceholderSettings)
		}
		if c.Prompt != "" && !strings.Contains(c.Prompt, PlaceholderTask) {
			return ConfigFile{}, fmt.Errorf("구성 %s: prompt에 %s가 없습니다", name, PlaceholderTask)
		}
		if c.TimeoutMinutes < 0 {
			return ConfigFile{}, fmt.Errorf("구성 %s: timeoutMinutes는 0 이상입니다", name)
		}
	}
	return cf, nil
}

// Result는 결과 파일(JSONL)의 한 줄, 실행 하나다.
type Result struct {
	Version   int       `json:"version"`
	Task      string    `json:"task"`
	Kind      string    `json:"kind"`
	Config    string    `json:"config"`
	Rep       int       `json:"rep"`
	Commit    string    `json:"commit,omitempty"`
	StartedAt time.Time `json:"startedAt"`
	// DurationSec는 명령을 띄운 때부터 끝날 때까지의 벽시계 시간이다(채점 제외).
	DurationSec float64 `json:"durationSec"`
	ExitCode    int     `json:"exitCode"`
	TimedOut    bool    `json:"timedOut,omitempty"`
	Error       string  `json:"error,omitempty"`

	Grade

	Usage Usage `json:"usage"`

	// steward 구성에서만 채움(격리한 상태 폴더의 기록).
	Workers       int `json:"workers,omitempty"`
	Interventions int `json:"interventions,omitempty"`
	Blocked       int `json:"blocked,omitempty"`
	HookDenied    int `json:"hookDenied,omitempty"`
	// HookDeniedBy는 hook 차단을 "도구:사유 코드"별로 센 것이다(예: "Write:write_tool"). Bash 차단은 명령 종류를
	// 세 번째 칸으로 붙인다(예: "Bash:bash_unknown:go"). 이벤트에 남은 도구 이름·사유 코드·명령 종류만 쓰고
	// 명령 원문·경로는 담지 않는다. 이 필드가 없던 예전 결과와 두 칸 키만 있는 결과도 그대로 읽힌다.
	HookDeniedBy map[string]int `json:"hookDeniedBy,omitempty"`
	MustFix      int            `json:"mustFix,omitempty"`
	Rework       int            `json:"rework,omitempty"`
}

// Usage는 명령 출력에서 읽은 토큰·비용이다. steward 구성은 관리 세션 명령의 값만 들어 있고 워커 몫은 빠진다(Scope).
type Usage struct {
	Known        bool    `json:"known"`
	Scope        string  `json:"scope,omitempty"`
	CostUSD      float64 `json:"costUSD,omitempty"`
	InputTokens  int64   `json:"inputTokens,omitempty"`
	OutputTokens int64   `json:"outputTokens,omitempty"`
	Turns        int     `json:"turns,omitempty"`
}

// Options는 Run의 입력이다.
type Options struct {
	Fixture    string
	Tasks      []Task
	ConfigName string
	Config     Config
	Reps       int
	// WorkDir 아래에 실행마다 폴더(<과제>-<config>-<회차>)를 만든다. Keep이 아니면 채점 뒤 지운다.
	WorkDir string
	Keep    bool
	Timeout time.Duration
	// Commit은 결과에 남길 steward 커밋이다.
	Commit string
	// StewardBin은 steward 구성에서 PATH 앞에 붙일 steward 실행 파일이다(비면 PATH의 steward).
	StewardBin string
	// Out에 결과를 한 줄씩 쓴다. Log에는 진행을 한 줄씩 쓴다.
	Out io.Writer
	Log io.Writer
	Now func() time.Time
}

// SharedInstructions는 모든 구성의 지시문 끝에 붙는 공통 규칙이다. 같은 조건으로 비교하려고 넣는다.
const SharedInstructions = "\n\n---\n이 실행은 사람이 지켜보지 않습니다. 요청이 모호해 확인이 꼭 필요하면 코드를 바꾸지 말고 질문으로 답을 끝내세요. " +
	"그 밖에는 사람에게 확인하지 말고 끝까지 진행하고, 마지막 답에 한 일을 짧게 적으세요."

// Run은 고른 과제를 회차만큼 실행·채점하고 결과를 Out에 한 줄씩 쓴다. 실행 하나가 실패해도 다음으로 넘어간다
// (그 실행은 Error와 함께 기록). 결과 파일을 쓰지 못하면 멈춘다.
func Run(ctx context.Context, o Options) error {
	if o.Reps < 1 {
		o.Reps = 1
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	timeout := o.Timeout
	if o.Config.TimeoutMinutes > 0 {
		timeout = time.Duration(o.Config.TimeoutMinutes) * time.Minute
	}
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	enc := json.NewEncoder(o.Out)
	enc.SetEscapeHTML(false)
	for _, t := range o.Tasks {
		for rep := 1; rep <= o.Reps; rep++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			fmt.Fprintf(o.Log, "▶ %s · %s · %d/%d\n", t.ID, o.ConfigName, rep, o.Reps)
			r := runOne(ctx, o, t, rep, timeout)
			if err := enc.Encode(r); err != nil {
				return fmt.Errorf("결과를 쓸 수 없습니다: %w", err)
			}
			verdict := "실패"
			if r.Pass {
				verdict = "통과"
			}
			if r.Error != "" {
				verdict += " (" + r.Error + ")"
			}
			fmt.Fprintf(o.Log, "  %s, %.0fs\n", verdict, r.DurationSec)
		}
	}
	return nil
}

func runOne(ctx context.Context, o Options, t Task, rep int, timeout time.Duration) Result {
	r := Result{Version: 1, Task: t.ID, Kind: t.Kind, Config: o.ConfigName, Rep: rep, Commit: o.Commit, StartedAt: o.Now().UTC()}
	dir := filepath.Join(o.WorkDir, fmt.Sprintf("%s-%s-%d", t.ID, o.ConfigName, rep))
	if err := os.RemoveAll(dir); err != nil {
		r.Error = err.Error()
		return r
	}
	if !o.Keep {
		defer os.RemoveAll(dir)
	}
	repo := filepath.Join(dir, "repo")
	base, err := PrepareWorkspace(o.Fixture, t, repo)
	if err != nil {
		r.Error = "작업 폴더 준비: " + err.Error()
		return r
	}
	prompt := expand(firstNonEmpty(o.Config.Prompt, PlaceholderTask), map[string]string{PlaceholderTask: t.Prompt, PlaceholderRepo: repo}) + SharedInstructions
	vars := map[string]string{PlaceholderPrompt: prompt, PlaceholderRepo: repo}
	env := append(os.Environ(), "STEWARD_BENCH_TASK="+t.ID, "STEWARD_BENCH_CONFIG="+o.ConfigName)
	stateDir := filepath.Join(dir, "steward-state")
	if o.Config.Steward {
		settings, stewardEnv, err := prepareSteward(dir, stateDir, o.StewardBin)
		if err != nil {
			r.Error = "steward 준비: " + err.Error()
			return r
		}
		vars[PlaceholderSettings] = settings
		env = append(withoutKeys(env, "STEWARD_CONFIG", "STEWARD_STATE_DIR", "PATH"), stewardEnv...)
	}
	argv := make([]string, len(o.Config.Command))
	for i, a := range o.Config.Command {
		argv[i] = expand(a, vars)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.txt"), []byte(prompt), 0o600); err != nil {
		r.Error = err.Error()
		return r
	}
	start := time.Now()
	stdout, code, timedOut, err := execute(ctx, argv, repo, env, dir, timeout)
	r.DurationSec = time.Since(start).Round(time.Millisecond).Seconds()
	r.ExitCode, r.TimedOut = code, timedOut
	if err != nil {
		r.Error = err.Error()
	}
	output, usage := ParseOutput(stdout)
	if o.Config.Steward {
		usage.Scope = "manager"
	} else {
		usage.Scope = "session"
	}
	r.Usage = usage
	g, err := GradeRun(t, repo, base, output, filepath.Join(dir, "grade"))
	if err != nil && r.Error == "" {
		r.Error = "채점: " + err.Error()
	}
	r.Grade = g
	if timedOut {
		r.Pass = false
		r.Notes = append(r.Notes, "시간 제한 초과")
	}
	if o.Config.Steward {
		collectSteward(&r, stateDir)
	}
	return r
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// expand는 s의 자리표시자를 한 번에 바꾼다(값 안의 자리표시자는 다시 바꾸지 않음).
func expand(s string, vars map[string]string) string {
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(vars)*2)
	for _, k := range keys {
		pairs = append(pairs, k, vars[k])
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

func withoutKeys(env []string, keys ...string) []string {
	out := env[:0:0]
	for _, kv := range env {
		drop := false
		for _, k := range keys {
			if strings.HasPrefix(kv, k+"=") {
				drop = true
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}

// prepareSteward는 실행 하나만 쓰는 steward 상태 폴더·설정 파일과 관리 세션 hook 설정을 만든다.
// 돌려주는 환경은 STEWARD_STATE_DIR·STEWARD_CONFIG·PATH(stewardBin의 폴더를 앞에)다.
func prepareSteward(dir, stateDir, stewardBin string) (string, []string, error) {
	configDir := filepath.Join(dir, "steward-config")
	for _, d := range []string{stateDir, configDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", nil, err
		}
	}
	cfg := map[string]any{"worktreeDir": filepath.Join(dir, "worktrees")}
	data, _ := json.MarshalIndent(cfg, "", "  ")
	configPath := filepath.Join(configDir, "config.json")
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		return "", nil, err
	}
	// docs/claude-code-hook.md "관리 세션에만 hook 걸기"와 같은 hook. steward를 못 찾거나 실패하면 종료 코드 2로 막는다.
	settings := map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": "*",
		"hooks":   []any{map[string]any{"type": "command", "command": "steward hook pre-tool-use || exit 2", "timeout": 10}},
	}}}}
	data, _ = json.MarshalIndent(settings, "", "  ")
	settingsPath := filepath.Join(configDir, "claude-settings.json")
	if err := os.WriteFile(settingsPath, data, 0o600); err != nil {
		return "", nil, err
	}
	path := os.Getenv("PATH")
	if stewardBin != "" {
		abs, err := filepath.Abs(stewardBin)
		if err != nil {
			return "", nil, err
		}
		path = filepath.Dir(abs) + string(os.PathListSeparator) + path
	}
	env := []string{"STEWARD_STATE_DIR=" + stateDir, "STEWARD_CONFIG=" + configPath, "PATH=" + path}
	return settingsPath, env, nil
}

// execute는 argv를 dir에서 실행한다. stdout은 돌려주고, stdout·stderr를 logDir의 stdout.txt·stderr.txt에도 남긴다.
// 시간 제한이 지나면 프로세스 그룹 전체를 죽인다.
func execute(ctx context.Context, argv []string, dir string, env []string, logDir string, timeout time.Duration) (string, int, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 10 * time.Second
	var out bytes.Buffer
	errf, err := os.Create(filepath.Join(logDir, "stderr.txt"))
	if err != nil {
		return "", -1, false, err
	}
	defer errf.Close()
	cmd.Stdout, cmd.Stderr = &out, errf
	runErr := cmd.Run()
	_ = os.WriteFile(filepath.Join(logDir, "stdout.txt"), out.Bytes(), 0o600)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	code := 0
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			code = ee.ExitCode()
			runErr = nil
		} else {
			code = -1
		}
	}
	if timedOut {
		runErr = fmt.Errorf("시간 제한(%s) 초과", timeout)
	}
	return out.String(), code, timedOut, runErr
}

// ParseOutput은 명령 stdout에서 마지막 답변과 토큰·비용을 읽는다. claude -p --output-format json(한 객체)이나
// stream-json(마지막 "type":"result" 줄)이면 result·total_cost_usd·usage·num_turns를 쓴다. JSON이 아니면 stdout 전체가 답변이다.
func ParseOutput(stdout string) (string, Usage) {
	type claudeResult struct {
		Type         string   `json:"type"`
		Result       *string  `json:"result"`
		TotalCostUSD *float64 `json:"total_cost_usd"`
		NumTurns     int      `json:"num_turns"`
		Usage        *struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	var candidates []string
	trimmed := strings.TrimSpace(stdout)
	if strings.HasPrefix(trimmed, "{") {
		candidates = append(candidates, trimmed)
	}
	sc := bufio.NewScanner(strings.NewReader(stdout))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	var lines []string
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); strings.HasPrefix(l, "{") {
			lines = append(lines, l)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		candidates = append(candidates, lines[i])
	}
	for _, c := range candidates {
		var cr claudeResult
		if json.Unmarshal([]byte(c), &cr) != nil || cr.Result == nil {
			continue
		}
		u := Usage{Turns: cr.NumTurns}
		if cr.TotalCostUSD != nil {
			u.Known, u.CostUSD = true, *cr.TotalCostUSD
		}
		if cr.Usage != nil {
			u.Known = true
			u.InputTokens = cr.Usage.InputTokens + cr.Usage.CacheReadInputTokens + cr.Usage.CacheCreationInputTokens
			u.OutputTokens = cr.Usage.OutputTokens
		}
		return *cr.Result, u
	}
	return stdout, Usage{}
}

// hookDenialTool·hookDenialDetail·hookDenialKind는 차단 이벤트의 도구 이름·사유 코드·명령 종류로 결과에 남겨도
// 되는 모양이다. hook은 정해진 이름과 코드(write_tool, bash_unknown 등), 고정 목록의 명령 종류(go, make, other 등)만
// 기록하지만, 다른 값이 섞여도 명령 원문이나 경로가 결과로 새지 않게 이 모양이 아니면 "other"로 바꾼다. 도구 이름은
// MCP 도구(mcp__my-server__do-thing)처럼 하이픈과 긴 이름을 받고, 사유 코드는 hook이 쓰는 snake_case만, 명령 종류는
// 짧은 소문자 이름만 받는다. '/'·'.'·공백·':'은 어느 쪽에도 없다.
var (
	hookDenialTool   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,127}$`)
	hookDenialDetail = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
	hookDenialKind   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// HookDenialKey는 hook 차단 이벤트의 도구 이름과 사유 코드를 "도구:사유" 키로 만든다. 빈 값은 "unknown"이다.
// 명령 종류(Bash 차단의 Kind, 예: go)가 있으면 "도구:사유:종류"다(#101, 관리 세션이 어떤 명령을 막혔는지 보려고).
func HookDenialKey(tool, detail, kind string) string {
	part := func(v string, ok *regexp.Regexp) string {
		switch {
		case v == "":
			return "unknown"
		case ok.MatchString(v):
			return v
		default:
			return "other"
		}
	}
	key := part(tool, hookDenialTool) + ":" + part(detail, hookDenialDetail)
	if kind != "" {
		key += ":" + part(kind, hookDenialKind)
	}
	return key
}

// CleanHookDenialKey는 결과 파일에서 읽은 키를 다시 HookDenialKey 모양으로 만든다. 결과 파일은 손으로 고치거나
// 다른 버전이 쓸 수 있으므로, summary는 키를 믿지 않고 ':'로 나눠 다시 거른다(세 번째 칸 뒤는 종류에 포함돼 걸러짐).
func CleanHookDenialKey(key string) string {
	tool, rest, _ := strings.Cut(key, ":")
	detail, kind, _ := strings.Cut(rest, ":")
	return HookDenialKey(tool, detail, kind)
}

// collectSteward는 격리한 상태 폴더의 기록(워커·이벤트·리뷰 메모)에서 steward 지표를 읽는다.
//   - Interventions: worker intervene 기록 수
//   - Blocked: 워커가 막힘으로 바뀐 횟수
//   - HookDenied: 관리 세션 hook이 막은 횟수, HookDeniedBy: 그 횟수를 도구·사유 코드별로 나눈 것
//   - Rework: 리뷰(에이전트·사람) 뒤 다시 진행으로 돌린 횟수
//   - MustFix: 저장된 리뷰 결과(notes/<slug>-review.md)의 꼭 고칠 것 수
func collectSteward(r *Result, stateDir string) {
	st := state.Open(stateDir)
	if workers, err := st.ListWorkers(); err == nil {
		r.Workers = len(workers)
	}
	events, err := st.ListEvents(0)
	if err != nil {
		r.Notes = append(r.Notes, "이벤트 로그를 읽지 못함")
	}
	backToWork := map[string]bool{
		worker.StatusLabel(worker.StatusReviewing) + " → " + worker.StatusLabel(worker.StatusRunning): true,
		worker.StatusLabel(worker.StatusReview) + " → " + worker.StatusLabel(worker.StatusRunning):    true,
	}
	for _, e := range events {
		switch e.Type {
		case state.EventWorkerIntervened:
			r.Interventions++
		case state.EventHookDenied:
			r.HookDenied++
			if r.HookDeniedBy == nil {
				r.HookDeniedBy = map[string]int{}
			}
			r.HookDeniedBy[HookDenialKey(e.Tool, e.Detail, e.Kind)]++
		case state.EventWorkerUpdated:
			if e.Status == worker.StatusBlocked && e.Detail != "" {
				r.Blocked++
			}
			if backToWork[e.Detail] {
				r.Rework++
			}
		}
	}
	notes, _ := filepath.Glob(filepath.Join(stateDir, "notes", "*-review.md"))
	for _, p := range notes {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if f, err := review.Parse(data); err == nil {
			r.MustFix += len(f.MustFix)
		}
	}
}
