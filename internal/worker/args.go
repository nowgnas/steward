package worker

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/nowgnas/steward/internal/config"
)

// optKind는 옵션이 값을 받는 방식이다.
type optKind int

const (
	optFlag     optKind = iota // 값을 받지 않음
	optValue                   // 값 하나가 꼭 필요함(`--x v`, `--x=v`, `-xv`, `-x=v`)
	optOptional                // 값이 있을 수도 있음(다음 인자가 '-'로 시작하지 않으면 값)
	optVariadic                // 값을 여러 개 받음('-'로 시작하는 다음 인자 전까지)
)

// optSpec은 허용 옵션 하나다. values가 있으면 값은 그중 하나여야 한다.
// tools면 값을 claude 허용 도구 목록으로 보고 항목마다 checkAllowedTools로 거른다.
type optSpec struct {
	kind   optKind
	values []string
	tools  bool
}

// subcommands는 CLI가 첫 위치 인자로 받는 하위 명령의 허용 목록이다. enter에 있는 하위 명령만 들어가고, 값은 그
// 하위 명령 아래 단계다(nil이면 더 보지 않음). 하위 명령 이름 모양(subcommandShape)인데 enter에 없는 첫 위치
// 인자는 거부한다. 숨은 하위 명령(codex stdio-to-uds·cloud-tasks, claude daemon 등)은 --help에 나오지 않아
// 이름을 아는 것만 막는 방식으로는 따라잡을 수 없다. 그래서 한 단어 지시문도 거부된다.
//
// known은 --help에 나오거나 확인된 하위 명령 이름이다. 옵션 값으로 건너뛴 인자가 이 이름이면 거부한다
// (CLI가 그 옵션을 값 없이 읽으면 하위 명령으로 실행된다). 값은 모양으로 막을 수 없어(`--model opus`) 이름으로 본다.
type subcommands struct {
	enter map[string]*subcommands
	known map[string]bool
}

// subcommandShape는 하위 명령 이름처럼 보이는 인자다(영문자로 시작하는 영숫자·'-'·'_' 한 단어).
var subcommandShape = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// argPolicy는 CLI 하나의 worker run 허용 인자다.
type argPolicy struct {
	long  map[string]optSpec // 앞의 '-' 없는 이름
	short map[byte]optSpec
	// goFlags면 Go flag 패키지처럼 `-name`과 `--name`이 같은 긴 옵션이고 짧은 옵션 묶음이 없다(agy).
	goFlags bool
	sub     *subcommands
}

func names(s ...string) map[string]bool {
	m := make(map[string]bool, len(s))
	for _, n := range s {
		m[n] = true
	}
	return m
}

// argPolicies는 CLI별 허용 옵션 목록이다(각 CLI --help 기준: codex-cli 0.167, Claude Code 2.1, cursor-agent 2026.11, agy).
// 목록에 없는 옵션은 모두 거부한다. hook이 steward 명령을 전부 허용하므로, 차단 목록으로는 별칭(`--yolo`),
// 붙여 쓴 형태(`-sdanger-full-access`), 설정 덧씌우기(`-c`, `-p`, `--settings`), 플러그인·MCP 로드처럼
// 샌드박스·권한 경계를 푸는 새 옵션을 따라잡을 수 없다.
//
// 넣은 옵션은 worker start가 조립하는 옵션(StartArgv)과 모델·출력 형식·세션 이어가기처럼 권한을 바꾸지 않는
// 옵션뿐이다. 권한·승인·샌드박스·설정 파일·프로필·기능 플래그·플러그인·MCP·에이전트 정의·원격 연결·작업 폴더를
// 바꾸는 옵션과 worktree 밖 경로에 파일을 쓰는 옵션(codex `-o`, claude `--debug-file`)은 넣지 않는다.
//
// stdin·제어 채널로 권한·설정을 바꿀 수 있는 옵션도 넣지 않는다: claude·agy `--input-format`(stream-json이면
// stdin의 control 요청으로 set_permission_mode·apply_flag_settings·mcp_set_servers가 된다. 관리 세션은 파일을
// stdin으로 넘길 수 있다), claude `--permission-prompts`·`--replay-user-messages`·`--sdk-url`, agy `-i`(대화형).
//
// 값을 검사하는 옵션: codex `-s/--sandbox`는 read-only·workspace-write만, claude `--permission-mode`는
// acceptEdits·default·plan·manual만(bypassPermissions·dontAsk·auto 거부), cursor `--sandbox`는 enabled만,
// agy `--mode`는 accept-edits·plan만. claude `--allowedTools`는 checkAllowedTools로 항목을 거른다.
var argPolicies = map[string]argPolicy{
	config.CLICodex: {
		long: map[string]optSpec{
			"model":               {kind: optValue},
			"image":               {kind: optVariadic},
			"sandbox":             {kind: optValue, values: []string{"read-only", "workspace-write"}},
			"json":                {kind: optFlag},
			"color":               {kind: optValue},
			"skip-git-repo-check": {kind: optFlag},
			"ephemeral":           {kind: optFlag},
			"last":                {kind: optFlag},
			"all":                 {kind: optFlag},
			"no-alt-screen":       {kind: optFlag},
			"help":                {kind: optFlag},
			"version":             {kind: optFlag},
		},
		short: map[byte]optSpec{
			'm': {kind: optValue},
			'i': {kind: optVariadic},
			's': {kind: optValue, values: []string{"read-only", "workspace-write"}},
			'h': {kind: optFlag},
			'V': {kind: optFlag},
		},
		sub: codexSubcommands,
	},
	config.CLIClaude: {
		long: map[string]optSpec{
			"print":                    {kind: optFlag},
			"model":                    {kind: optValue},
			"permission-mode":          {kind: optValue, values: []string{"acceptEdits", "default", "plan", "manual"}},
			"allowedTools":             {kind: optVariadic, tools: true},
			"allowed-tools":            {kind: optVariadic, tools: true},
			"disallowedTools":          {kind: optVariadic},
			"disallowed-tools":         {kind: optVariadic},
			"session-id":               {kind: optValue}, // 값 형식은 checkSessionArgs가 본다
			"resume":                   {kind: optOptional},
			"continue":                 {kind: optFlag},
			"fork-session":             {kind: optFlag},
			"output-format":            {kind: optValue},
			"include-partial-messages": {kind: optFlag},
			"verbose":                  {kind: optFlag},
			"effort":                   {kind: optValue},
			"max-turns":                {kind: optValue},
			"max-budget-usd":           {kind: optValue},
			"fallback-model":           {kind: optValue},
			"name":                     {kind: optValue},
			"no-session-persistence":   {kind: optFlag},
			"append-system-prompt":     {kind: optValue},
			"help":                     {kind: optFlag},
			"version":                  {kind: optFlag},
		},
		short: map[byte]optSpec{
			'p': {kind: optFlag},
			'c': {kind: optFlag},
			'r': {kind: optOptional},
			'n': {kind: optValue},
			'h': {kind: optFlag},
			'v': {kind: optFlag},
		},
		sub: &subcommands{known: names("agents", "attach", "auth", "auto-mode", "config", "daemon", "doctor",
			"gateway", "help", "import", "install", "kill", "logs", "mcp", "migrate-installer", "plugin", "plugins",
			"purge", "remote-control", "respawn", "rm", "setup-token", "stop", "ultrareview", "update", "upgrade")},
	},
	config.CLICursor: {
		long: map[string]optSpec{
			"print":                 {kind: optFlag},
			"output-format":         {kind: optValue},
			"stream-partial-output": {kind: optFlag},
			"mode":                  {kind: optValue, values: []string{"plan", "ask"}},
			"plan":                  {kind: optFlag},
			"resume":                {kind: optOptional},
			"continue":              {kind: optFlag},
			"model":                 {kind: optValue},
			"list-models":           {kind: optFlag},
			"sandbox":               {kind: optValue, values: []string{"enabled"}},
			"trust":                 {kind: optFlag}, // worker start가 steward가 만든 worktree에만 붙인다
			"help":                  {kind: optFlag},
			"version":               {kind: optFlag},
		},
		short: map[byte]optSpec{
			'p': {kind: optFlag},
			'h': {kind: optFlag},
			'v': {kind: optFlag},
		},
		sub: &subcommands{known: names("about", "acp", "agent", "bedrock", "create-chat", "generate-rule", "help",
			"install-shell-integration", "login", "logout", "ls", "mcp", "models", "persist", "plugin", "resume",
			"rule", "sandbox", "status", "team", "uninstall-shell-integration", "update", "whoami", "worker")},
	},
	// agy --help는 값을 받는지 표시하지 않는다. 값을 받는지 모르는 옵션은 값 없음으로 둔다. 실제로 값을 받으면
	// 다음 인자가 값으로 먹히지만, '-'로 시작하는 인자는 언제나 옵션으로 검사하므로 허용 목록 밖 옵션이 값으로
	// 숨어 지나가지 않는다. 위치 인자가 값으로 먹혀 그 뒤 인자가 하위 명령이 되는 경우(`-p "x y" mcp`)는
	// checkArgs가 goFlags CLI의 위치 인자마다 하위 명령 검사를 다시 해서 막는다.
	config.CLIAgy: {
		goFlags: true,
		long: map[string]optSpec{
			"p": {kind: optFlag}, "print": {kind: optFlag}, "prompt": {kind: optFlag},
			"model":                  {kind: optValue},
			"effort":                 {kind: optValue},
			"c":                      {kind: optFlag},
			"continue":               {kind: optFlag},
			"r":                      {kind: optValue},
			"conversation":           {kind: optValue},
			"resume":                 {kind: optValue},
			"output-format":          {kind: optValue},
			"print-timeout":          {kind: optValue},
			"mode":                   {kind: optValue, values: []string{"accept-edits", "plan"}},
			"sandbox":                {kind: optFlag},
			"disable-slash-commands": {kind: optFlag},
			"h":                      {kind: optFlag},
			"help":                   {kind: optFlag},
		},
		sub: &subcommands{known: names("acp", "agent", "agents", "agentview", "changelog", "conversations", "help",
			"install", "login", "logout", "mcp", "mic-serve", "models", "plugin", "plugins", "remote-control",
			"server", "update", "usage")},
	},
}

// codexSubcommands는 codex의 하위 명령이다. exec(별칭 e)·resume과 exec resume만 허용한다.
var codexSubcommands = &subcommands{
	known: names("agents", "app-server", "apply", "a", "archive", "cloud", "cloud-tasks", "completion", "debug",
		"delete", "doctor", "e", "exec", "exec-server", "execpolicy", "features", "fork", "help", "login", "logout",
		"mcp", "mcp-server", "migrate-nfs-db", "migrate-rollouts", "plugin", "queue", "remote-control",
		"responses-api-proxy", "resume", "review", "sandbox", "stdio-to-uds", "unarchive", "update"),
	enter: map[string]*subcommands{
		"exec":   codexExecSubcommands,
		"e":      codexExecSubcommands,
		"resume": nil,
	},
}

var codexExecSubcommands = &subcommands{
	known: names("fork", "help", "resume", "review"),
	enter: map[string]*subcommands{"resume": nil},
}

// checkArgs는 cli 명령의 인자(argv[1:])가 허용 목록 안인지 본다.
//   - '-'로 시작하는 인자는 언제나 옵션으로 보고 허용 목록에 있어야 한다(값으로 건너뛰지 않음).
//   - 값을 받는 옵션은 '-'로 시작하지 않는 다음 인자 하나(가변 인자 옵션은 여러 개)를 값으로 건너뛴다.
//     붙여 쓴 형태(`--model=x`, `-mx`, `-m=x`)와 짧은 옵션 묶음(`-pc`)도 같은 규칙으로 읽는다.
//   - 옵션이 아닌 인자는 지시문 등 위치 인자다. 단 첫 위치 인자가 하위 명령 이름 모양이면 허용한 하위 명령만
//     받는다(subcommands). 허용 하위 명령이 없는 CLI(claude·cursor·agy)는 한 단어 영문 지시문을 거부한다.
//   - '--' 뒤는 모두 위치 인자다(첫 인자에 같은 하위 명령 검사만 한다).
//
// approvedTools는 사용자가 설정 workerAllowedTools로 승인한 항목이다(넓은 권한 경고가 있어도 허용).
func checkArgs(cli string, args, approvedTools []string) error {
	p, ok := argPolicies[cli]
	if !ok {
		return fmt.Errorf("%w: %s의 허용 인자 목록이 없습니다", ErrCommandNotAllowed, cli)
	}
	sub := p.sub
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest := args[i+1:]
			if p.goFlags {
				// 값 여부를 모르는 CLI는 '--' 뒤 인자도 모두 첫 위치 인자일 수 있다(아래 위치 인자 검사와 같은 이유).
				for _, r := range rest {
					if _, err := p.sub.positional(cli, r); err != nil {
						return err
					}
				}
				return nil
			}
			if sub != nil && len(rest) > 0 {
				if _, err := sub.positional(cli, rest[0]); err != nil {
					return err
				}
			}
			return nil
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			next, err := sub.positional(cli, a)
			if err != nil {
				return err
			}
			sub = next
			// goFlags(agy)는 옵션이 값을 받는지 모른다. 값 없음으로 둔 옵션(-p 등)이 실제로는 앞 위치 인자를
			// 값으로 먹으면 그 뒤 인자가 첫 위치 인자, 곧 하위 명령이 된다(`agy -p "x y" mcp`).
			// 그래서 위치 인자마다 하위 명령 검사를 다시 한다.
			if p.goFlags {
				sub = p.sub
			}
			continue
		}
		values, err := p.option(cli, args, i, approvedTools)
		if err != nil {
			return err
		}
		// 값으로 건너뛴 인자가 하위 명령 이름이면, CLI가 그 인자를 값으로 읽지 않을 때 하위 명령이 실행된다.
		for _, v := range args[i+1 : i+1+values] {
			if sub.forbidden(v) {
				return fmt.Errorf("%w: %s %s 하위 명령은 worker run으로 실행할 수 없습니다", ErrCommandNotAllowed, cli, v)
			}
		}
		i += values
	}
	return nil
}

// positional은 첫 위치 인자 a를 보고 다음 단계를 돌려준다. 허용한 하위 명령이면 그 아래 단계, 하위 명령 이름
// 모양이 아니면(지시문) nil(더 보지 않음)이고, 하위 명령 이름 모양인데 허용 목록에 없으면 거부한다.
func (s *subcommands) positional(cli, a string) (*subcommands, error) {
	if s == nil {
		return nil, nil
	}
	if next, ok := s.enter[a]; ok {
		return next, nil
	}
	if !subcommandShape.MatchString(a) {
		return nil, nil
	}
	allowed := slices.Sorted(maps.Keys(s.enter))
	hint := "허용하는 하위 명령이 없습니다"
	if len(allowed) > 0 {
		hint = "허용 하위 명령: " + strings.Join(allowed, ", ")
	}
	return nil, fmt.Errorf("%w: %s의 첫 위치 인자 %q는 하위 명령으로 실행될 수 있어 거부합니다(%s). 지시문이면 두 단어 이상으로 쓰세요",
		ErrCommandNotAllowed, cli, a, hint)
}

func (s *subcommands) forbidden(a string) bool {
	if s == nil || !s.known[a] {
		return false
	}
	_, ok := s.enter[a]
	return !ok
}

// option은 args[i]의 옵션(묶음)을 검사하고 값으로 건너뛸 뒤 인자 수를 돌려준다.
func (p argPolicy) option(cli string, args []string, i int, approved []string) (int, error) {
	a := args[i]
	if p.goFlags || strings.HasPrefix(a, "--") {
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		spec, ok := p.long[name]
		shown := "--" + name
		if p.goFlags {
			shown = "-" + name
		}
		if !ok || name == "" {
			return 0, notAllowedOption(shown)
		}
		return spec.take(shown, value, hasValue, args, i, approved)
	}
	for j := 1; j < len(a); j++ {
		shown := "-" + a[j:j+1]
		spec, ok := p.short[a[j]]
		if !ok {
			return 0, notAllowedOption(shown)
		}
		if spec.kind == optFlag {
			continue
		}
		rest := strings.TrimPrefix(a[j+1:], "=")
		return spec.take(shown, rest, rest != "", args, i, approved)
	}
	return 0, nil
}

func notAllowedOption(name string) error {
	return fmt.Errorf("%w: %s 옵션은 worker run 허용 목록에 없습니다. 워커 샌드박스·권한·설정은 steward가 정합니다", ErrCommandNotAllowed, name)
}

// take는 옵션 값을 검사하고 건너뛸 뒤 인자 수를 돌려준다. inline이 있으면 값은 붙여 쓴 value다.
func (s optSpec) take(name, value string, inline bool, args []string, i int, approved []string) (int, error) {
	if s.kind == optFlag {
		if inline {
			return 0, fmt.Errorf("%w: %s 옵션은 값을 받지 않습니다", ErrCommandNotAllowed, name)
		}
		return 0, nil
	}
	var vals []string
	if inline {
		vals = append(vals, value)
	}
	for j := i + 1; j < len(args) && !strings.HasPrefix(args[j], "-"); j++ {
		if inline && s.kind != optVariadic {
			break
		}
		vals = append(vals, args[j])
		if s.kind != optVariadic {
			break
		}
	}
	if len(vals) == 0 && s.kind != optOptional {
		return 0, fmt.Errorf("%w: %s 옵션에 값이 없습니다('-'로 시작하는 값은 받지 않습니다)", ErrCommandNotAllowed, name)
	}
	for _, v := range vals {
		if s.values != nil && !slices.Contains(s.values, v) {
			return 0, fmt.Errorf("%w: %s %q는 쓸 수 없습니다(가능한 값: %s)", ErrCommandNotAllowed, name, v, strings.Join(s.values, ", "))
		}
		if s.tools {
			if err := checkAllowedTools(name, v, approved); err != nil {
				return 0, err
			}
		}
	}
	skipped := len(vals)
	if inline {
		skipped--
	}
	return skipped, nil
}

// checkAllowedTools는 claude `--allowedTools` 값 하나(쉼표·공백 구분 목록)를 항목으로 나눠 설정
// workerAllowedTools와 같은 기준으로 거른다. 형식이 깨진 항목(config.ValidateWorkerAllowedTools)과 넓은 권한
// 항목(config.WorkerAllowedToolsWarnings: 제한 없는 Bash, git push, 셸·인터프리터·네트워크 명령, 앞·중간
// 와일드카드)은 거부한다. 설정에서는 사용자가 승인한 것으로 보고 경고만 내므로, 사용자가 설정에 적은
// 항목(approved)은 경고가 있어도 허용한다(worker start가 설정 목록을 그대로 넘긴다).
//
// 옵션 자체는 막지 않는다: worker start(claude headless)가 `--allowedTools`로 기본 목록을 넘기고,
// `--permission-mode acceptEdits`만으로는 검증·커밋 명령이 승인 대기로 거부된다.
func checkAllowedTools(name, value string, approved []string) error {
	for _, t := range splitTools(value) {
		if slices.Contains(approved, t) {
			continue
		}
		one := map[string][]string{config.CLIClaude: {t}}
		if err := config.ValidateWorkerAllowedTools(one); err != nil {
			return fmt.Errorf("%w: %s 항목: %v", ErrCommandNotAllowed, name, err)
		}
		if reason := nonBashToolRisk(t); reason != "" {
			return fmt.Errorf("%w: %s %q는 %s. 필요하면 사람이 설정 workerAllowedTools.claude 또는 해당 workerAllowedToolsByRepo 항목에 적어야 합니다",
				ErrCommandNotAllowed, name, t, reason)
		}
		if w := config.WorkerAllowedToolsWarnings(config.CLIClaude, []string{t}); len(w) > 0 {
			return fmt.Errorf("%w: %s %q는 넓은 권한을 엽니다(%s). 필요하면 사람이 설정 workerAllowedTools.claude 또는 해당 workerAllowedToolsByRepo 항목에 적어야 합니다",
				ErrCommandNotAllowed, name, t, strings.Join(w, "; "))
		}
	}
	return nil
}

// workerFileTools는 worker run `--allowedTools`에 설정 승인 없이 받는 Bash 외 도구다. 파일 읽기·편집·검색과
// 할 일 목록뿐이다. MCP 도구(mcp__*), 네트워크 도구(WebFetch·WebSearch), 하위 에이전트·스킬처럼 목록에 없는
// 도구는 무엇을 여는지 이 저장소가 판단할 수 없어 거부한다(설정에 적으면 허용).
var workerFileTools = map[string]bool{
	"Read": true, "Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true, "NotebookRead": true,
	"Glob": true, "Grep": true, "LS": true, "TodoWrite": true,
}

// nonBashToolRisk는 Bash 외 항목 t를 받지 않을 이유를 돌려준다(받으면 ""). Bash 항목은 WorkerAllowedToolsWarnings가 본다.
// 파일 도구의 경로 규칙은 worktree 안 상대 경로만 받는다. 절대 경로(`/x`, claude 문법의 `//x`), 홈(`~`),
// 상위 폴더(`..`), 변수(`$`)가 든 규칙은 worktree 밖 파일을 여는 데 쓰일 수 있어 거부한다. 규칙 없는 이름(`Edit`)은
// worker start 기본·설정 목록과 같은 방식이라 받는다.
func nonBashToolRisk(t string) string {
	name, rule, hasRule := strings.Cut(t, "(")
	if strings.EqualFold(name, "Bash") {
		return ""
	}
	if !workerFileTools[name] {
		return "worker run이 설정 승인 없이 받는 도구(" + strings.Join(slices.Sorted(maps.Keys(workerFileTools)), ", ") + ")가 아닙니다"
	}
	if !hasRule {
		return ""
	}
	rule = strings.TrimSuffix(rule, ")")
	switch {
	case strings.HasPrefix(rule, "/"), strings.HasPrefix(rule, "~"), strings.ContainsRune(rule, '$'), strings.ContainsRune(rule, '\\'):
		return "worktree 밖 경로를 가리킬 수 있는 규칙입니다(절대 경로·홈·변수)"
	case slices.Contains(strings.Split(rule, "/"), ".."):
		return "상위 폴더(..)를 가리키는 규칙입니다"
	}
	return ""
}

// splitTools는 claude 허용 도구 목록을 괄호 밖의 쉼표·공백으로 나눈다(`Bash(git commit -m:*)`는 한 항목).
func splitTools(v string) []string {
	var out []string
	depth, start := 0, 0
	flush := func(end int) {
		if t := v[start:end]; t != "" {
			out = append(out, t)
		}
	}
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '(':
			depth++
		case c == ')' && depth > 0:
			depth--
		case depth == 0 && (c == ',' || c == ' ' || c == '\t' || c == '\n'):
			flush(i)
			start = i + 1
		}
	}
	flush(len(v))
	return out
}
