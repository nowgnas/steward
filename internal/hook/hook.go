// Package hook은 Claude Code PreToolUse hook으로 관리 세션의 쓰기를 막는다.
// 판단할 수 없는 입력은 모두 차단한다(fail-closed).
package hook

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

// DenyOutput은 차단할 때 stdout에 쓰는 JSON이다.
// 사유에 다음 행동(위임 방법)을 넣어 관리 세션이 스스로 우회로를 찾지 않게 한다.
const DenyOutput = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"steward는 관리만 합니다: 코드·문서 수정은 steward wt create <slug>로 worktree를 만든 뒤 그 worktree의 워커 세션에 맡겨 주세요. 메모는 상태 폴더의 notes/ 아래에만 쓸 수 있습니다."}}`

// SubagentDenyOutput은 관리 세션의 Task/Agent 서브에이전트 호출을 막을 때 쓰는 JSON이다.
// 서브에이전트는 같은 세션의 hook을 받아 쓰기는 막히지만 조사·문서 초안 같은 작업을 관리 세션 안에서 대신하게 되므로,
// 작업은 worktree 워커에 맡기도록 안내한다.
const SubagentDenyOutput = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"steward는 관리만 합니다: 관리 세션에서는 Task/Agent 서브에이전트를 쓰지 않습니다. 조사·문서 작성·코드 수정 같은 작업은 steward wt create <slug>로 worktree를 만들고 steward worker add <slug> --cli <cli>로 기록한 뒤 steward worker start <slug> --prompt-file <경로>로 그 worktree의 워커 세션에 맡겨 주세요. 메모는 상태 폴더의 notes/ 아래에만 쓸 수 있습니다."}}`

// subagentTools는 서브에이전트를 띄우는 도구다. 기본은 차단이고 설정 allowedTools에 넣으면 허용된다.
var subagentTools = map[string]bool{"Task": true, "Agent": true}

// maxInput은 stdin에서 읽을 최대 크기다. 넘으면 판단 불가로 차단한다.
const maxInput = 8 << 20

var readOnlyTools = map[string]bool{
	"Read": true, "Grep": true, "Glob": true, "LS": true, "WebFetch": true, "WebSearch": true,
	"TodoWrite": true, "TodoRead": true, "AskUserQuestion": true,
	"Skill": true, "NotebookRead": true, "ExitPlanMode": true, "EnterPlanMode": true,
	// 이미 허용 판정을 받고 실행 중인 백그라운드 셸의 출력 조회·중지.
	"BashOutput": true, "TaskOutput": true, "KillShell": true, "KillBash": true,
	"ListMcpResourcesTool": true, "ReadMcpResourceTool": true,
}

// 쓰기 도구와 대상 경로가 들어 있는 tool_input 키.
var writeTools = map[string]string{
	"Edit": "file_path", "Write": "file_path", "MultiEdit": "file_path", "NotebookEdit": "notebook_path",
}

// Input은 PreToolUse 입력 중 판정에 쓰는 필드다.
type Input struct {
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
	Cwd       string          `json:"cwd"`
}

// Run은 stdin의 PreToolUse JSON을 판정하고, 차단이면 DenyOutput을 stdout에 쓴다.
// 어떤 경우에도 오류로 끝나지 않는다(종료 코드는 항상 0이어야 한다).
func Run(stdin io.Reader, stdout io.Writer, loadConfig func() (config.Config, error)) {
	run(stdin, stdout, loadConfig, appendDenial, touchSession)
}

// run은 판정 결과를 먼저 쓴 뒤 차단 이벤트와 관리 세션을 기록한다. 기록은 판정·출력에 영향을 주지 않는다.
func run(stdin io.Reader, stdout io.Writer, loadConfig func() (config.Config, error), record func(config.Config, state.Event), register func(config.Config, []byte)) {
	allow := false
	var cfg config.Config
	var cfgErr error
	var raw []byte
	detail := "invalid_input"
	defer func() {
		if recover() != nil {
			allow = false
		}
		if !allow {
			io.WriteString(stdout, denyOutput(raw, cfgErr)) //nolint:errcheck
			recordDenial(cfg, raw, detail, record)
		}
		if cfgErr == nil && len(raw) <= maxInput {
			registerQuietly(cfg, raw, register)
		}
	}()

	cfg, cfgErr = loadConfig()
	if cfgErr != nil {
		detail = "config_error"
	}
	var err error
	raw, err = io.ReadAll(io.LimitReader(stdin, maxInput+1))
	if err != nil || len(raw) > maxInput {
		return
	}
	allow = Decide(raw, cfg, cfgErr)
}

// recordDenial isolates all best-effort recording from the decision output.
func recordDenial(cfg config.Config, raw []byte, detail string, appendEvent func(config.Config, state.Event)) {
	defer func() { _ = recover() }()
	if detail == "config_error" || cfg.StateDir == "" {
		return
	}
	var in Input
	_ = json.Unmarshal(raw, &in)
	tool := "unknown"
	if safeToolName(in.ToolName) {
		tool = in.ToolName
		detail = "unknown_tool"
	}
	if _, ok := writeTools[in.ToolName]; ok {
		tool = in.ToolName
		detail = "write_tool"
	}
	kind := ""
	if in.ToolName == "Bash" {
		tool = "Bash"
		detail = "bash_unknown"
		if cmd, ok := stringField(in.ToolInput, "command"); ok {
			kind = bashPolicyFor(in, cfg).denialKind(cmd)
		}
	}
	appendEvent(cfg, state.Event{Type: state.EventHookDenied, Tool: tool, Detail: detail, Kind: kind})
}

// denyOutput은 차단 JSON을 고른다. 설정을 읽었고 서브에이전트 도구면 워커 위임 안내를, 나머지는 DenyOutput을 쓴다.
func denyOutput(raw []byte, cfgErr error) string {
	if cfgErr != nil {
		return DenyOutput
	}
	var in Input
	if json.Unmarshal(raw, &in) == nil && subagentTools[in.ToolName] {
		return SubagentDenyOutput
	}
	return DenyOutput
}

func registerQuietly(cfg config.Config, raw []byte, register func(config.Config, []byte)) {
	defer func() { _ = recover() }()
	register(cfg, raw)
}

func appendDenial(cfg config.Config, e state.Event) {
	_ = state.Open(cfg.StateDir).TryAppendEvent(e)
}

// Decide는 원본 입력과 설정 로드 결과로 허용 여부를 정한다.
func Decide(raw []byte, cfg config.Config, cfgErr error) bool {
	if cfgErr != nil {
		return false
	}
	var in Input
	if err := json.Unmarshal(raw, &in); err != nil {
		return false
	}
	return Evaluate(in, cfg)
}

// Evaluate는 해석된 입력을 판정한다. true면 허용이다.
func Evaluate(in Input, cfg config.Config) bool {
	name := in.ToolName
	if name == "" {
		return false
	}
	if readOnlyTools[name] || contains(cfg.AllowedTools, name) {
		return true
	}
	if key, ok := writeTools[name]; ok {
		return allowWrite(in, key, cfg)
	}
	if name == "Bash" {
		cmd, ok := stringField(in.ToolInput, "command")
		if !ok {
			return false
		}
		return bashPolicyFor(in, cfg).allow(cmd)
	}
	return false
}

func bashPolicyFor(in Input, cfg config.Config) bashPolicy {
	return bashPolicy{
		prefixes:   splitPrefixes(cfg.AllowedBashPrefixes),
		cwd:        in.Cwd,
		writeRoots: writeRoots(cfg),
		managers:   managerCommands(cfg.ManagerCommands),
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func stringField(raw json.RawMessage, key string) (string, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", false
	}
	v, ok := fields[key]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", false
	}
	return s, true
}

func splitPrefixes(prefixes []string) [][]string {
	out := make([][]string, 0, len(prefixes))
	for _, p := range prefixes {
		if f := strings.Fields(p); len(f) > 0 {
			out = append(out, f)
		}
	}
	return out
}

// writeRoots는 관리 세션이 쓸 수 있는 루트(상태 폴더의 notes/ + AllowedWritePaths)를
// 심볼릭 링크를 푼 절대 경로로 돌려준다. 상태 폴더의 나머지(worktrees.json 등 steward가
// 관리하는 기록)는 steward 명령으로만 바뀌어야 하므로 포함하지 않는다.
func writeRoots(cfg config.Config) []string {
	var roots []string
	for _, r := range append([]string{config.NotesDir(cfg.StateDir)}, cfg.AllowedWritePaths...) {
		if r == "" || !filepath.IsAbs(r) {
			continue
		}
		root, err := canonicalPath(r)
		if err != nil {
			continue
		}
		roots = append(roots, root)
	}
	return roots
}

// allowWrite는 쓰기 대상이 허용 루트 아래일 때만 허용한다.
func allowWrite(in Input, key string, cfg config.Config) bool {
	p, ok := stringField(in.ToolInput, key)
	if !ok {
		return false
	}
	return WriteAllowed(cfg, in.Cwd, p)
}

// WriteAllowed는 관리 세션의 쓰기 도구(Edit·Write 등)가 cwd에서 경로 p에 쓸 때 hook이 허용하는지 돌려준다.
// 판정은 pre-tool-use와 같다(project doctor가 진단에 쓴다).
func WriteAllowed(cfg config.Config, cwd, p string) bool {
	if p == "" {
		return false
	}
	// filepath.Clean은 `링크/..`를 글자로 지워 OS 해석과 달라질 수 있으므로 ..는 받지 않는다.
	if hasComponent(p, "..") {
		return false
	}
	if !filepath.IsAbs(p) {
		if !filepath.IsAbs(cwd) {
			return false
		}
		p = filepath.Join(cwd, p)
	}
	target, err := canonicalPath(p)
	if err != nil {
		return false
	}
	// 허용 루트 안에 git 저장소(.git/config의 core.fsmonitor 등)를 만들어 두고
	// `git -C <그곳> status`로 명령을 실행시키는 우회를 막는다.
	if hasComponent(target, ".git") {
		return false
	}
	for _, root := range writeRoots(cfg) {
		if isStrictlyUnder(root, target) {
			return true
		}
	}
	return false
}

// hasComponent는 경로 구성 요소 중 name과 같은 것이 있는지 본다.
func hasComponent(p, name string) bool {
	for _, c := range strings.Split(filepath.ToSlash(p), "/") {
		if c == name {
			return true
		}
	}
	return false
}

// underAny는 경로 p(심볼릭 링크 해제 전)가 roots 중 하나와 같거나 그 아래인지 본다.
// 판단할 수 없으면 true(위험)로 본다.
func underAny(p string, roots []string) bool {
	target, err := canonicalPath(p)
	if err != nil {
		return true
	}
	for _, root := range roots {
		if target == root || isStrictlyUnder(root, target) {
			return true
		}
	}
	return false
}

// canonicalPath는 경로를 정리하고, 존재하는 가장 깊은 조상(대상 자체가 있으면 대상)의
// 심볼릭 링크를 풀어 남은 경로와 합친다. 심볼릭 링크로 허용 루트 밖을 가리키는 우회를 막는다.
func canonicalPath(p string) (string, error) {
	p = filepath.Clean(p)
	existing := p
	var rest []string
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", err
		}
		rest = append(rest, filepath.Base(existing))
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	for i := len(rest) - 1; i >= 0; i-- {
		resolved = filepath.Join(resolved, rest[i])
	}
	return resolved, nil
}

// isStrictlyUnder는 target이 root 자신이 아니라 root 아래에 있을 때 true다.
// 문자열 접두사가 아니라 filepath.Rel로 비교해 `steward-evil` 같은 함정을 막는다.
func isStrictlyUnder(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Tool identifiers only; arbitrary malformed input must never become telemetry.
func safeToolName(s string) bool {
	if len(s) == 0 || len(s) > 80 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}
