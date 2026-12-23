package status

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/session"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// managerVisible 안에 hook이 본 관리 세션만 Sessions에 보여 준다.
const managerVisible = 30 * time.Minute

// contextHighNext는 context_high 항목의 다음 할 일이다(cos 스킬의 세션 전환 권유와 같은 문구).
const contextHighNext = "인계 메모를 갱신하고 새 관리 세션을 여세요"

// 세션 역할.
const (
	RoleManager = state.SessionRoleManager
	RoleWorker  = "worker"
)

// Session은 관리·워커 세션 하나의 컨텍스트 사용량이다. 기록을 찾지 못했거나 값을 모르면 해당 필드가 null이다.
type Session struct {
	Role          string     `json:"role"`
	Slug          string     `json:"slug"`
	CLI           string     `json:"cli"`
	Model         string     `json:"model"`
	SessionID     string     `json:"sessionId"`
	ContextTokens *int       `json:"contextTokens"`
	ContextWindow *int       `json:"contextWindow"`
	Percent       *int       `json:"percent"`
	LastActive    *time.Time `json:"lastActive"`
	// TranscriptPath는 홈을 ~로 줄인 기록 경로다. 찾지 못했으면 빈 값.
	TranscriptPath string `json:"transcriptPath"`
	// Enforced는 관리 세션의 쓰기를 PreToolUse hook이 막는지다. false면 session-touch로 등록만 된(hook 없는) 세션이다.
	// 워커는 null.
	Enforced *bool `json:"enforced"`

	// superseded는 같은 cwd에 lastSeen이 더 최근인 관리 세션이 있다는 뜻이다.
	// 이미 새 세션으로 옮겼는데 이전 세션 때문에 전환 권유가 반복되지 않도록 context_high·compact ctx에서 뺀다.
	superseded bool
	// recordMatched는 워커에 기록된 세션 id와 실제로 읽은 기록의 id가 같다는 뜻이다(no_output 억제 근거로만 씀).
	recordMatched bool
}

// contextLimits는 사용률 색·Attention 기준(%)이다.
type contextLimits struct {
	warn, attention int
}

func (in Input) contextLimits() contextLimits {
	return contextLimits{warn: in.ContextWarnPercent, attention: in.ContextAttentionPercent}.withDefaults()
}

// withDefaults는 0 이하인 기준을 기본값(60/80)으로 바꾼다.
func (l contextLimits) withDefaults() contextLimits {
	if l.warn <= 0 {
		l.warn = config.DefaultContextWarnPercent
	}
	if l.attention <= 0 {
		l.attention = config.DefaultContextAttentionPercent
	}
	return l
}

// collectSessions는 최근 관리 세션(sessions.json)과 완료되지 않은 워커의 세션 기록에서 컨텍스트 사용량을 읽는다.
func (s *Snapshot) collectSessions(in Input, store *state.Store, workers []state.Worker, now time.Time) {
	cache := in.SessionCache
	if cache == nil {
		cache = session.NewCache()
	}
	defer cache.Prune()
	managers, err := store.ListSessions()
	if err != nil {
		s.addError("session records", err)
	}
	latest := latestManagerByCwd(managers)
	for i, m := range managers {
		if m.Role != RoleManager || now.Sub(m.LastSeen) > managerVisible {
			continue
		}
		enforced := m.Enforced
		v := Session{Role: RoleManager, Slug: managerSlug(m.Cwd), CLI: m.CLI, SessionID: m.ID, Enforced: &enforced}
		if j, ok := latest[m.Cwd]; ok && j != i {
			v.superseded = true
		}
		lastSeen := m.LastSeen
		v.LastActive = &lastSeen
		if rec, err := cache.Read(m.CLI, in.SessionLogRoots[m.CLI], m.TranscriptPath); err == nil {
			v.fill(rec, "", in)
		}
		s.Sessions = append(s.Sessions, v)
	}
	for _, w := range workers {
		if w.Status == worker.StatusDone {
			continue
		}
		v := Session{Role: RoleWorker, Slug: w.Slug, CLI: w.CLI, Model: w.Model, SessionID: w.Session}
		root := in.SessionLogRoots[w.CLI]
		if p := cache.FindWorker(w.CLI, root, w.Worktree, w.Session, now); p != "" {
			if rec, err := cache.Read(w.CLI, root, p); err == nil {
				v.fill(rec, w.Model, in)
				// 워커에 기록된 id로 찾지 못해 worktree 기준으로 다른 기록을 읽었을 수 있으므로 실제로 읽은 기록의 id를 쓴다.
				if id := recordSessionID(cache, w.CLI, root, rec.Path); id != "" {
					v.SessionID = id
					v.recordMatched = w.Session != "" && id == w.Session
				}
			}
		}
		s.Sessions = append(s.Sessions, v)
	}
}

// fill은 찾은 기록의 사용량·창 크기·비율을 채운다. hint는 steward가 아는 모델 이름(워커 기록)이다.
func (v *Session) fill(rec session.Record, hint string, in Input) {
	v.TranscriptPath = displayPath(rec.Path)
	mod := rec.ModTime.UTC().Truncate(time.Second)
	if v.LastActive == nil || mod.After(*v.LastActive) {
		v.LastActive = &mod
	}
	u := rec.Usage
	if !u.Known {
		return
	}
	if u.Model != "" {
		v.Model = u.Model
	}
	tokens := u.Tokens
	v.ContextTokens = &tokens
	window := session.Window(session.WindowInput{
		CLI: v.CLI, Model: u.Model, Hint: hint, Recorded: u.Window, Overrides: in.ContextWindows,
	})
	if p, ok := session.Percent(tokens, window); ok {
		v.ContextWindow, v.Percent = &window, &p
	}
}

// latestManagerByCwd는 cwd별로 lastSeen이 가장 최근인 관리 세션의 위치다. 같으면 앞선 것(목록 순서)이다.
// cwd가 빈 기록은 서로 다른 작업으로 보고 묶지 않는다.
func latestManagerByCwd(list []state.Session) map[string]int {
	latest := map[string]int{}
	for i, m := range list {
		if m.Role != RoleManager || m.Cwd == "" {
			continue
		}
		if j, ok := latest[m.Cwd]; !ok || m.LastSeen.After(list[j].LastSeen) {
			latest[m.Cwd] = i
		}
	}
	return latest
}

func managerSlug(cwd string) string {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return "-"
	}
	return filepath.Base(cwd)
}

// recordSessionID는 읽은 기록의 세션 id다. codex는 파일 이름에 id가 없을 수 있으므로 첫 줄 session_meta.id를 먼저 쓴다.
func recordSessionID(cache *session.Cache, cli, root, p string) string {
	if cli == config.CLICodex {
		if id := cache.CodexSessionID(root, p); id != "" {
			return id
		}
	}
	return sessionIDFromPath(cli, p)
}

// sessionIDFromPath는 기록 파일 이름에서 세션 id를 꺼낸다.
// claude: <id>.jsonl, codex: rollout-YYYY-MM-DDThh-mm-ss-<id>.jsonl.
func sessionIDFromPath(cli, p string) string {
	name := strings.TrimSuffix(filepath.Base(p), ".jsonl")
	switch cli {
	case config.CLIClaude:
		return name
	case config.CLICodex:
		const stamp = len("rollout-2006-01-02T15-04-05-")
		if strings.HasPrefix(name, "rollout-") && len(name) > stamp {
			return name[stamp:]
		}
	}
	return ""
}

// addContextAttention은 관리 세션의 사용률이 기준 이상이면 context_high를 올린다.
// 워커와 같은 cwd의 더 최근 관리 세션에 밀린 이전 세션은 올리지 않는다.
func (s *Snapshot) addContextAttention(limits contextLimits) {
	limits = limits.withDefaults()
	for _, v := range s.Sessions {
		if !v.current() || v.Percent == nil || *v.Percent < limits.attention {
			continue
		}
		s.Attention = append(s.Attention, Attention{
			Kind: AttentionContextHigh, Slug: v.Slug,
			Message: fmt.Sprintf("Manager session context %d%% (%s/%s)", *v.Percent, FormatTokens(*v.ContextTokens), FormatTokens(*v.ContextWindow)),
			Next:    contextHighNext,
		})
	}
}

// FormatTokens는 토큰 수를 짧게 쓴다: 999, 124k, 1M, 1.5M.
func FormatTokens(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 999_500:
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	m := fmt.Sprintf("%.1f", float64(n)/1_000_000)
	return strings.TrimSuffix(m, ".0") + "M"
}

// contextText는 Sessions 표의 context 칸 글자다.
func contextText(v Session) string {
	switch {
	case v.Percent != nil:
		filled := *v.Percent / 10
		if filled > 10 {
			filled = 10
		}
		bar := "[" + strings.Repeat("█", filled) + strings.Repeat("░", 10-filled) + "]"
		return fmt.Sprintf("%s %d%% (%s/%s)", bar, *v.Percent, FormatTokens(*v.ContextTokens), FormatTokens(*v.ContextWindow))
	case v.ContextTokens != nil:
		return FormatTokens(*v.ContextTokens)
	}
	return "unknown"
}

// contextColor는 사용률 색이다: warn 이상 노랑, attention 이상 빨강. 기준이 0 이하면 기본값을 쓴다.
func contextColor(v Session, l contextLimits) string {
	l = l.withDefaults()
	switch {
	case v.Percent == nil:
		if v.ContextTokens == nil {
			return colorDim
		}
		return ""
	case *v.Percent >= l.attention:
		return colorRed
	case *v.Percent >= l.warn:
		return colorYellow
	}
	return colorGreen
}

// current는 지금 쓰는 관리 세션인지다(같은 cwd의 더 최근 세션에 밀리지 않음).
func (v Session) current() bool {
	return v.Role == RoleManager && !v.superseded
}

// noHook은 hook 없이 등록만 된 관리 세션인지다.
func (v Session) noHook() bool {
	return v.Role == RoleManager && v.Enforced != nil && !*v.Enforced
}

// roleText는 Sessions 표의 role 칸 글자다. hook 없는 관리 세션은 구분해서 쓴다.
func roleText(v Session) string {
	if v.noHook() {
		return v.Role + " (no hook)"
	}
	return v.Role
}

// maxManagerPercent는 비율이 계산된 지금 쓰는 관리 세션 중 가장 높은 사용률이다.
// noHook은 그 세션이 hook 없는 세션인지다.
func maxManagerPercent(list []Session) (best int, noHook bool, ok bool) {
	for _, v := range list {
		if v.current() && v.Percent != nil && (!ok || *v.Percent > best) {
			best, noHook, ok = *v.Percent, v.noHook(), true
		}
	}
	return best, noHook, ok
}

func renderSessions(b *strings.Builder, p painter, s Snapshot) {
	section(b, p, fmt.Sprintf("Sessions (%d)", len(s.Sessions)), colorCyan)
	if len(s.Sessions) == 0 {
		note(b, p, "No active sessions. A Claude Code manager session appears after its next tool call (steward hook pre-tool-use) or its next steward command (steward hook session-touch). A Codex manager session appears when it starts or after its next tool call (steward hook codex-session).")
		return
	}
	header := []string{"role", "slug", "CLI", "context", "last active"}
	rows := make([][]cell, 0, len(s.Sessions))
	for _, v := range s.Sessions {
		last := cell{"-", colorDim}
		if v.LastActive != nil {
			last = cell{ShortDuration(s.GeneratedAt.Sub(*v.LastActive)) + " ago", colorDim}
		}
		rows = append(rows, []cell{
			{roleText(v), ""}, {orDash(v.Slug), colorBold}, {orDash(v.CLI), ""},
			{contextText(v), contextColor(v, s.contextLimits)}, last,
		})
	}
	writeTable(b, p, header, rows)
}
