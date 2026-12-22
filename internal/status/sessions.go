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
}

// contextLimits는 사용률 색·Attention 기준(%)이다.
type contextLimits struct {
	warn, attention int
}

func (in Input) contextLimits() contextLimits {
	l := contextLimits{warn: in.ContextWarnPercent, attention: in.ContextAttentionPercent}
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
	managers, err := store.ListSessions()
	if err != nil {
		s.addError("session records", err)
	}
	for _, m := range managers {
		if m.Role != RoleManager || now.Sub(m.LastSeen) > managerVisible {
			continue
		}
		v := Session{Role: RoleManager, Slug: managerSlug(m.Cwd), CLI: m.CLI, SessionID: m.ID}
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
				if v.SessionID == "" {
					v.SessionID = sessionIDFromPath(w.CLI, rec.Path)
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
		CLI: v.CLI, Model: u.Model, Hint: hint, Recorded: u.Window, Tokens: u.Tokens, Overrides: in.ContextWindows,
	})
	if p, ok := session.Percent(tokens, window); ok {
		v.ContextWindow, v.Percent = &window, &p
	}
}

func managerSlug(cwd string) string {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return "-"
	}
	return filepath.Base(cwd)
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

// addContextAttention은 관리 세션의 사용률이 기준 이상이면 context_high를 올린다. 워커는 올리지 않는다.
func (s *Snapshot) addContextAttention(limits contextLimits) {
	for _, v := range s.Sessions {
		if v.Role != RoleManager || v.Percent == nil || *v.Percent < limits.attention {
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

// contextColor는 사용률 색이다: warn 이상 노랑, attention 이상 빨강.
func contextColor(v Session, l contextLimits) string {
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

// maxManagerPercent는 비율이 계산된 관리 세션 중 가장 높은 사용률이다.
func maxManagerPercent(list []Session) (int, bool) {
	best, ok := 0, false
	for _, v := range list {
		if v.Role == RoleManager && v.Percent != nil && (!ok || *v.Percent > best) {
			best, ok = *v.Percent, true
		}
	}
	return best, ok
}

func renderSessions(b *strings.Builder, p painter, s Snapshot) {
	section(b, p, fmt.Sprintf("Sessions (%d)", len(s.Sessions)), colorCyan)
	if len(s.Sessions) == 0 {
		note(b, p, "No active sessions. The manager session appears after its next tool call (steward hook).")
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
			{v.Role, ""}, {orDash(v.Slug), colorBold}, {orDash(v.CLI), ""},
			{contextText(v), contextColor(v, s.contextLimits)}, last,
		})
	}
	writeTable(b, p, header, rows)
}
