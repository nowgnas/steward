package status

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/handoff"
	"github.com/nowgnas/steward/internal/review"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// DefaultWidth는 폭을 알 수 없을 때(파이프·파일) 쓰는 화면 폭이다.
const DefaultWidth = 100

// minWidth보다 좁게 그리면 머리글·표가 깨지므로 이보다 좁게 그리지 않는다.
const minWidth = 60

// minWrapWidth보다 마지막 열 자리가 좁으면 줄바꿈하지 않고 터미널에 맡긴다.
const minWrapWidth = 16

// ANSI 색상.
const (
	colorReset  = "\x1b[0m"
	colorBold   = "\x1b[1m"
	colorDim    = "\x1b[2m"
	colorRed    = "\x1b[31m"
	colorGreen  = "\x1b[32m"
	colorYellow = "\x1b[33m"
	colorBlue   = "\x1b[34m"
	colorCyan   = "\x1b[36m"
)

// RenderOptions는 대시보드 표시 방식이다.
type RenderOptions struct {
	Color    bool
	Watch    bool
	Interval time.Duration
	// Width는 화면 폭(표시 칸 수)이다. 0이면 DefaultWidth.
	Width int
	// Keys는 watch가 키 입력(스크롤·Done 접기·q 종료)을 받는지다. 머리글 안내가 바뀐다.
	Keys bool
	// OpenKey면 키 안내에 o(worktree를 IDE로 열기)를 더한다.
	OpenKey bool
	// HideDone이면 Done 워커를 표에서 빼고 "Done N collapsed" 한 줄로 접는다.
	HideDone bool
}

type painter struct {
	color bool
	width int
}

func (p painter) paint(color, s string) string {
	if !p.color || color == "" || s == "" {
		return s
	}
	return color + s + colorReset
}

// Render는 사람이 읽는 대시보드를 쓴다.
func Render(w io.Writer, s Snapshot, o RenderOptions) error {
	var b strings.Builder
	width := o.Width
	if width <= 0 {
		width = DefaultWidth
	}
	if width < minWidth {
		width = minWidth
	}
	p := painter{color: o.Color, width: width}
	renderHeader(&b, p, s, o)
	renderAttention(&b, p, s)
	renderWorkers(&b, p, s, o)
	renderSessions(&b, p, s)
	renderCLIs(&b, p, s)
	renderWorktrees(&b, p, s)
	renderEvents(&b, p, s)
	_, err := io.WriteString(w, b.String())
	return err
}

func renderHeader(b *strings.Builder, p painter, s Snapshot, o RenderOptions) {
	title := " steward status "
	line := "Time " + s.GeneratedAt.In(route.KST).Format("2006-01-02 15:04:05 KST")
	switch {
	case o.Watch && o.Keys && o.OpenKey:
		line += fmt.Sprintf(" · refresh every %s · j/k scroll · d done · o open in IDE · q quit", o.Interval)
	case o.Watch && o.Keys:
		line += fmt.Sprintf(" · refresh every %s · j/k scroll · d done · q quit", o.Interval)
	case o.Watch:
		line += fmt.Sprintf(" · refresh every %s · Ctrl+C to quit", o.Interval)
	}
	fill := p.width - 3 - DisplayWidth(title)
	if fill < 0 {
		fill = 0
	}
	b.WriteString(p.paint(colorCyan, "╭─") + p.paint(colorBold, title) + p.paint(colorCyan, strings.Repeat("─", fill)+"╮") + "\n")
	pad := p.width - 4 - DisplayWidth(line)
	if pad < 0 {
		pad = 0
	}
	b.WriteString(p.paint(colorCyan, "│") + " " + line + strings.Repeat(" ", pad) + " " + p.paint(colorCyan, "│") + "\n")
	b.WriteString(p.paint(colorCyan, "╰"+strings.Repeat("─", p.width-2)+"╯") + "\n")
}

func section(b *strings.Builder, p painter, title string, color string) {
	head := "■ " + title + " "
	fill := p.width - DisplayWidth(head)
	if fill < 3 {
		fill = 3
	}
	b.WriteString("\n" + p.paint(color, head) + p.paint(colorDim, strings.Repeat("─", fill)) + "\n")
}

func note(b *strings.Builder, p painter, s string) {
	writeWrapped(b, p, 2, "", StripControl(s), colorDim)
}

// writeWrapped는 indent칸 들여 쓴 lead+text를 화면 폭에 맞춰 줄바꿈한다. 이어지는 줄은 lead 뒤에 맞춘다.
func writeWrapped(b *strings.Builder, p painter, indent int, lead, text, color string) {
	start := indent + DisplayWidth(lead)
	for i, piece := range wrapText(text, p.width-start) {
		if i == 0 {
			b.WriteString(strings.Repeat(" ", indent) + p.paint(color, lead+piece) + "\n")
			continue
		}
		b.WriteString(strings.Repeat(" ", start) + p.paint(color, piece) + "\n")
	}
}

func renderAttention(b *strings.Builder, p painter, s Snapshot) {
	color := colorGreen
	if len(s.Attention) > 0 {
		color = colorRed + colorBold
	}
	section(b, p, fmt.Sprintf("Attention (%d)", len(s.Attention)), color)
	defer renderClosedGates(b, p, s)
	defer renderHandoffWarnings(b, p, s)
	if len(s.Attention) == 0 {
		note(b, p, "Nothing needs attention.")
		return
	}
	rows := make([][]cell, 0, len(s.Attention))
	for _, a := range s.Attention {
		label, c := attentionLabel(a.Kind)
		msg := a.Message
		if a.workerRun != nil {
			msg = runResultSummary(*a.workerRun)
		}
		rows = append(rows, []cell{{label, c}, {orDash(a.Slug), colorBold}, {msg, ""}})
	}
	for i, line := range tableLines(p, nil, rows) {
		b.WriteString(line)
		if a := s.Attention[i]; a.Risk != "" {
			writeWrapped(b, p, 6, "risk ", StripControl(riskLine(a)), riskColor(a.Risk))
		}
		if next := s.Attention[i].Next; next != "" {
			writeWrapped(b, p, 6, "→ ", StripControl(next), colorDim)
		}
		if r := s.Attention[i].workerRun; r != nil {
			writeWorkerText(b, p, 6, *r, "")
		}
	}
}

// workerTextMark는 status 화면에서 워커 텍스트 줄마다 앞에 붙는 표시다. 긴 텍스트가 여러 줄로 나뉘어도
// 이어지는 줄이 라벨 없는 steward 문구처럼 보이지 않게, 라벨 줄을 포함한 모든 줄에 붙인다.
const workerTextMark = "worker│ "

// writeWorkerText는 실행 기록의 워커 텍스트를 steward 문구와 다른 줄로 떼어, 라벨 줄 다음에 필드마다 인용해 쓴다.
// 화면 폭에 맞춰 나뉜 줄도 모두 workerTextMark로 시작한다. 워커 텍스트가 없으면 아무것도 쓰지 않는다.
func writeWorkerText(b *strings.Builder, p painter, indent int, r state.WorkerRun, color string) {
	fields := workerTextFields(r, StripControl)
	if len(fields) == 0 {
		return
	}
	start := indent + DisplayWidth(workerTextMark)
	for _, text := range append([]string{workerTextLabel}, fields...) {
		for _, piece := range wrapTextBy(text, p.width-start, workerTextRuneWidth) {
			b.WriteString(strings.Repeat(" ", indent) + p.paint(color, workerTextMark+piece) + "\n")
		}
	}
}

// workerTextRuneWidth는 워커 텍스트 줄을 나눌 때 쓰는 보수적인 글자 폭이다. ASCII가 아니면 모두 2칸으로 센다.
// runeWidth는 이모지(😀)·기호(☺ + U+FE0F)를 1칸으로 세는데 터미널은 2칸으로 그릴 수 있어, 그대로 나누면 줄이
// 터미널에서 한 번 더 넘어가 이어지는 줄에 workerTextMark가 빠진다. 넓게 세면 줄이 일찍 끊길 뿐 표시는 빠지지 않는다.
func workerTextRuneWidth(r rune) int {
	if r < 0x80 {
		return 1
	}
	return 2
}

// closedGateNoteWindow 안에 닫힌 리뷰 게이트(통과하지 못한 채 닫힘)는 Attention 아래 한 줄로 남겨 둔다.
// 조치할 일은 아니지만, 통과로 바뀐 것이 아님을 보이기 위해서다. 전체 이력은 status --json의 reviewGates에 있다.
const closedGateNoteWindow = 24 * time.Hour

var gateClosedLabel = map[string]string{
	GateDismissed:     "dismissed",
	GateWorkerDone:    "worker done",
	GateWorkerRemoved: "worker removed",
	GateSuperseded:    "new worker",
}

func renderClosedGates(b *strings.Builder, p painter, s Snapshot) {
	var items []string
	for _, g := range s.ReviewGates {
		label, ok := gateClosedLabel[g.Closed]
		if !ok || g.ClosedAt == nil || s.GeneratedAt.Sub(*g.ClosedAt) > closedGateNoteWindow {
			continue
		}
		item := fmt.Sprintf("%s (%s, %s)", StripControl(g.Slug), g.Result, label)
		if g.Reason != "" {
			item = fmt.Sprintf("%s (%s, %s: %s)", StripControl(g.Slug), g.Result, label, StripControl(g.Reason))
		}
		items = append(items, item)
	}
	if len(items) > 0 {
		note(b, p, "Review gates closed without passing: "+strings.Join(items, " · "))
	}
}

// renderHandoffWarnings는 인계 메모의 conflict가 아닌 지적(오래됨·오래된 질문·없는 워커 등)을 한 줄로 센다.
func renderHandoffWarnings(b *strings.Builder, p painter, s Snapshot) {
	if s.Handoff == nil {
		return
	}
	var kinds []string
	seen := map[string]bool{}
	for _, f := range s.Handoff.Findings {
		if f.Severity == handoff.SeverityConflict || seen[f.Kind] {
			continue
		}
		seen[f.Kind] = true
		kinds = append(kinds, f.Kind)
	}
	if len(kinds) > 0 {
		note(b, p, fmt.Sprintf("Handoff note: %s — details: steward handoff check", strings.Join(kinds, ", ")))
	}
}

func attentionLabel(kind string) (string, string) {
	switch kind {
	case AttentionStateError:
		return "✖ state error", colorRed
	case AttentionBlocked:
		return "✖ blocked", colorRed
	case AttentionReviewGate:
		return "✖ review gate", colorRed
	case AttentionGateUnknown:
		return "✖ review gate unknown", colorRed
	case AttentionProcessGone:
		return "✖ process gone", colorRed
	case AttentionStale:
		return "▲ idle too long", colorYellow
	case AttentionNoOutput:
		return "▲ no output", colorYellow
	case AttentionReview:
		return "● waiting for human review", colorYellow
	case AttentionContextHigh:
		return "▲ context high", colorRed
	case AttentionRunResult:
		return "▲ check run result", colorYellow
	case AttentionHandoff:
		return "✖ handoff conflict", colorRed
	}
	return "● " + kind, colorYellow
}

func renderWorkers(b *strings.Builder, p painter, s Snapshot, o RenderOptions) {
	active := 0
	for _, w := range s.Workers {
		if worker.Active(w.Status) {
			active++
		}
	}
	title := fmt.Sprintf("Workers (active %d", active)
	if s.MaxWorkers > 0 {
		title += fmt.Sprintf("/%d", s.MaxWorkers)
	}
	section(b, p, title+")", colorCyan)
	if len(s.Workers) == 0 {
		note(b, p, "No workers recorded. Add one with: steward worker add <slug> --cli <cli>")
		return
	}
	// HideDone이면 Done 워커를 표·메모에서 빼고 표 아래 한 줄로 센다. 활성 워커는 항상 보인다.
	shown := s.Workers
	hidden := 0
	if o.HideDone {
		shown = make([]Worker, 0, len(s.Workers))
		for _, w := range s.Workers {
			if w.Status == worker.StatusDone {
				hidden++
				continue
			}
			shown = append(shown, w)
		}
	}
	defer func() {
		if hidden > 0 {
			note(b, p, fmt.Sprintf("Done %d collapsed · press d to expand", hidden))
		}
	}()
	if len(shown) == 0 {
		return
	}
	// 브랜치가 모두 steward/<slug>면 slug와 같은 정보라 열을 빼 경로 자리를 넓힌다.
	showBranch := false
	for _, w := range shown {
		if w.Branch != "" && w.Branch != "steward/"+w.Slug {
			showBranch = true
		}
	}
	header := []string{"slug", "status", "CLI (model)", "elapsed", "PID", "worktree"}
	if showBranch {
		header = []string{"slug", "status", "CLI (model)", "elapsed", "PID", "branch", "worktree"}
	}
	rows := make([][]cell, 0, len(shown))
	for _, w := range shown {
		cli := w.CLI
		if w.Model != "" {
			cli += "(" + w.Model + ")"
		}
		elapsed := ShortDuration(time.Duration(w.ElapsedSeconds) * time.Second)
		elapsedColor := ""
		if w.Stale {
			elapsed += " (idle " + ShortDuration(time.Duration(w.IdleSeconds)*time.Second) + ")"
			elapsedColor = colorYellow
		}
		row := []cell{
			{w.Slug, colorBold},
			{worker.StatusLabel(w.Status), statusColor(w.Status)},
			{cli, ""},
			{elapsed, elapsedColor},
			pidCell(w),
		}
		if showBranch {
			row = append(row, cell{orDash(w.Branch), colorDim})
		}
		rows = append(rows, append(row, cell{displayPath(w.Worktree), colorDim}))
	}
	writeTable(b, p, header, rows)
	for _, w := range shown {
		if line := lastRunLine(w); line != "" {
			color := colorDim
			if w.RunNeedsCheck {
				color = colorYellow
			}
			writeWrapped(b, p, 2, "", line, color)
			writeWorkerText(b, p, 4, *w.LastRun, color)
		}
	}
	for _, w := range shown {
		if c := w.LastCheck; c != nil && len(c.Issues) > 0 {
			ago := ShortDuration(s.GeneratedAt.Sub(c.At))
			writeWrapped(b, p, 2, "", fmt.Sprintf("env check %s (%s ago): %s — details: steward worker doctor %s",
				StripControl(w.Slug), ago, StripControl(strings.Join(c.Issues, " · ")), StripControl(w.Slug)), colorYellow)
		}
	}
	for _, w := range shown {
		if len(w.Notes) > 0 {
			note(b, p, fmt.Sprintf("notes %s: %s", w.Slug, strings.Join(w.Notes, " · ")))
		}
	}
}

// lastRunLine은 마지막 실행을 "프로세스 상태 · 작업 결과"로 나눠 한 줄로 보인다. 실행 중이면 비운다
// (지난 실행의 결과를 지금 실행의 것으로 오해하지 않게). 워커 텍스트는 넣지 않는다(writeWorkerText가 따로 쓴다).
func lastRunLine(w Worker) string {
	r := w.LastRun
	if r == nil || (w.Alive != nil && *w.Alive) {
		return ""
	}
	result := r.Result
	switch r.Result {
	case worker.ResultMissing:
		result = "no result line (check needed)"
	case worker.ResultInvalid:
		result = "malformed result line (check needed)"
	case worker.ResultUnchecked, "":
		result = "not read (interactive)"
	case worker.ResultDone:
		result = "done (worker-reported)"
	}
	line := fmt.Sprintf("last run %s: exit %d · result %s", StripControl(w.Slug), r.ExitCode, result)
	if c := evidenceCheckSummary(r.EvidenceCheck); c != "" {
		line += " · check: " + StripControl(c)
	}
	return line
}

func statusColor(status string) string {
	switch status {
	case worker.StatusRunning, worker.StatusReviewing:
		return colorGreen
	case worker.StatusReview:
		return colorYellow
	case worker.StatusBlocked:
		return colorRed
	case worker.StatusDone, worker.StatusWaiting:
		return colorDim
	}
	return ""
}

func pidCell(w Worker) cell {
	if w.PID <= 0 || w.Alive == nil {
		return cell{"-", colorDim}
	}
	if *w.Alive {
		return cell{fmt.Sprintf("%d running", w.PID), colorGreen}
	}
	return cell{fmt.Sprintf("%d missing", w.PID), colorRed}
}

func renderCLIs(b *strings.Builder, p painter, s Snapshot) {
	section(b, p, "CLI usage · cooldown", colorCyan)
	header := []string{"CLI", "model", "status", "remaining", "available at"}
	rows := make([][]cell, 0, len(s.CLIs))
	for _, c := range s.CLIs {
		if c.Available {
			rows = append(rows, []cell{{c.CLI, colorBold}, {c.Model, ""}, {"✓ ready", colorGreen}, {"-", colorDim}, {"-", colorDim}})
			continue
		}
		rows = append(rows, []cell{
			{c.CLI, colorBold}, {c.Model, ""}, {"✗ cooldown", colorRed},
			{ShortDuration(time.Duration(c.RemainingSeconds) * time.Second), colorYellow},
			{c.Until.In(route.KST).Format("01-02 15:04 KST"), ""},
		})
	}
	writeTable(b, p, header, rows)
}

func renderWorktrees(b *strings.Builder, p painter, s Snapshot) {
	section(b, p, fmt.Sprintf("Git worktrees (%d)", len(s.Worktrees)), colorCyan)
	switch {
	case !s.Repo.InRepo:
		note(b, p, "Not inside a git repo. Pass --repo <path> to choose one.")
		return
	case s.Repo.Error != "":
		b.WriteString("  " + p.paint(colorRed, "could not check worktrees: "+StripControl(s.Repo.Error)) + "\n")
		return
	}
	note(b, p, fmt.Sprintf("repo %s (base branch %s)", filepath.Base(s.Repo.Path), s.Repo.Base))
	if len(s.Worktrees) == 0 {
		note(b, p, "No steward/ worktrees.")
		return
	}
	header := []string{"slug", "clean", "path", "reason"}
	rows := make([][]cell, 0, len(s.Worktrees))
	for _, w := range s.Worktrees {
		clean := cell{"keep", colorDim}
		if w.Cleanable {
			clean = cell{"cleanable", colorGreen}
		}
		rows = append(rows, []cell{{w.Slug, colorBold}, clean, {displayPath(w.Path), colorDim}, {orDash(w.Reason), ""}})
	}
	writeTable(b, p, header, rows)
}

func renderEvents(b *strings.Builder, p painter, s Snapshot) {
	if len(s.Events) == 0 {
		section(b, p, "Recent events", colorCyan)
		note(b, p, "No events.")
		return
	}
	section(b, p, fmt.Sprintf("Recent events (%d)", len(s.Events)), colorCyan)
	header := []string{"time", "type", "slug", "summary"}
	rows := make([][]cell, 0, len(s.Events))
	for _, e := range s.Events {
		rows = append(rows, []cell{
			{e.At.In(route.KST).Format("01-02 15:04:05"), colorDim},
			{e.Type, eventColor(e)},
			{orDash(e.Slug), colorBold},
			{eventSummary(e), ""},
		})
	}
	writeTable(b, p, header, rows)
}

func eventColor(e state.Event) string {
	switch e.Type {
	case state.EventWorkerRunFailed, state.EventCLILimited, state.EventReviewFailed, state.EventReviewUnknown, state.EventNotifyFailed:
		return colorRed
	case state.EventWorkerRunCompleted:
		// 종료 코드 0이어도 작업 결과가 완료 보고가 아니면 노랑으로 보인다.
		for _, r := range []string{worker.ResultMissing, worker.ResultInvalid, worker.ResultPartial, worker.ResultBlocked} {
			if strings.HasSuffix(e.Detail, "result "+r) {
				return colorYellow
			}
		}
		return colorGreen
	case state.EventCLIRecovered, state.EventReviewPassed, state.EventReviewSaved, state.EventNotifySent:
		return colorGreen
	case state.EventWorkerRunStarted, state.EventWorkerAdded:
		return colorBlue
	case state.EventWorkerUpdated:
		switch e.Status {
		case worker.StatusRunning, worker.StatusReviewing:
			return colorBlue
		case worker.StatusReview:
			return colorYellow
		case worker.StatusBlocked:
			return colorRed
		case worker.StatusDone:
			return colorGreen
		}
	case state.EventReviewRecorded, state.EventWorkerRemoved, state.EventReviewDismissed:
		return colorDim
	}
	return colorDim
}

func eventSummary(e state.Event) string {
	var parts []string
	for _, s := range []string{e.CLI, e.Status, e.Tool, e.Kind, e.Detail} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " · ")
}

// Compact는 프롬프트·tmux 상태줄용 한 줄 요약이다(줄바꿈 없음).
// 예: steward | attention 1 | workers 2(Running1 Human-review1) | CLI: claude✓ codex✗(14m) agy✓ | wt 2 | ctx 72%
// ctx는 비율을 계산한 관리 세션이 있을 때만 붙이고, 여러 개면 가장 높은 값이다.
func Compact(s Snapshot, color bool) string {
	p := painter{color: color}
	parts := []string{p.paint(colorBold, "steward")}

	att := fmt.Sprintf("attention %d", len(s.Attention))
	if len(s.Attention) > 0 {
		att = p.paint(colorRed, att)
	}
	parts = append(parts, att)

	counts := map[string]int{}
	total := 0
	for _, w := range s.Workers {
		if w.Status == worker.StatusDone {
			continue
		}
		counts[w.Status]++
		total++
	}
	workers := fmt.Sprintf("workers %d", total)
	var detail []string
	for _, st := range worker.Statuses() {
		if counts[st] > 0 {
			// 한 줄 요약은 공백으로 항목을 나누므로 라벨의 공백을 하이픈으로 바꾼다(예: Agent-review1 Human-review1).
			label := strings.ReplaceAll(worker.StatusLabel(st), " ", "-")
			detail = append(detail, fmt.Sprintf("%s%d", label, counts[st]))
		}
	}
	if len(detail) > 0 {
		workers += "(" + strings.Join(detail, " ") + ")"
	}
	parts = append(parts, workers)

	clis := make([]string, 0, len(s.CLIs))
	for _, c := range s.CLIs {
		if c.Available {
			clis = append(clis, StripControl(c.CLI)+p.paint(colorGreen, "✓"))
			continue
		}
		clis = append(clis, StripControl(c.CLI)+p.paint(colorRed, "✗("+ShortDuration(time.Duration(c.RemainingSeconds)*time.Second)+")"))
	}
	parts = append(parts, "CLI: "+strings.Join(clis, " "))

	wt := "wt -"
	if s.Repo.InRepo && s.Repo.Error == "" {
		wt = fmt.Sprintf("wt %d", len(s.Worktrees))
	}
	parts = append(parts, wt)
	if pct, noHook, ok := maxManagerPercent(s.Sessions); ok {
		color := contextColor(Session{Percent: &pct}, s.contextLimits)
		if color == colorGreen {
			color = ""
		}
		ctx := p.paint(color, fmt.Sprintf("ctx %d%%", pct))
		if noHook {
			// 한 줄 요약은 공백으로 항목을 나누므로 하이픈으로 붙인다.
			ctx += " no-hook"
		}
		parts = append(parts, ctx)
	}
	return strings.Join(parts, " | ")
}

// ShortDuration은 좁은 칸용 기간 표시다: 1m 미만은 "<1m", 그 밖은 14m·2h05m·3d4h. 분은 올림한다.
func ShortDuration(d time.Duration) string {
	if d < time.Minute {
		if d <= 0 {
			return "0m"
		}
		return "<1m"
	}
	m := int((d + time.Minute - 1) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%dm", m)
	case m < 24*60:
		return fmt.Sprintf("%dh%02dm", m/60, m%60)
	}
	return fmt.Sprintf("%dd%dh", m/(24*60), m%(24*60)/60)
}

// shortPath는 worktree 경로를 마지막 폴더 이름만 남겨 짧게 보여 준다.
// displayPath는 홈 폴더를 ~로 줄인 전체 경로다.
func displayPath(p string) string {
	if p == "" {
		return "-"
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	candidates := []string{home}
	if realHome, err := filepath.EvalSymlinks(home); err == nil && realHome != "" && realHome != home {
		candidates = append(candidates, realHome)
	}
	for _, h := range candidates {
		if p == h {
			return "~"
		}
		if rel, err := filepath.Rel(h, p); err == nil && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			return "~/" + rel
		}
	}
	return p
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

type cell struct {
	text  string
	color string
}

// writeTable은 표시 폭 기준으로 열을 맞춘다. 색상 코드는 폭 계산 뒤에 붙여 정렬이 깨지지 않게 한다.
// 칸의 글자는 상태 파일·설정·git에서 온 값이라 제어 문자를 지운 뒤 쓴다.
func writeTable(b *strings.Builder, p painter, header []string, rows [][]cell) {
	for _, line := range tableLines(p, header, rows) {
		b.WriteString(line)
	}
}

// tableLines는 writeTable과 같은 표를 줄(줄바꿈 포함) 단위로 돌려준다. header가 있으면 첫 줄이 머리글이다.
func tableLines(p painter, header []string, rows [][]cell) []string {
	all := make([][]cell, 0, len(rows)+1)
	if header != nil {
		hs := make([]cell, len(header))
		for i, h := range header {
			hs[i] = cell{h, colorDim}
		}
		all = append(all, hs)
	}
	for _, r := range rows {
		clean := make([]cell, len(r))
		for i, c := range r {
			clean[i] = cell{StripControl(c.text), c.color}
		}
		all = append(all, clean)
	}
	widths := map[int]int{}
	for _, r := range all {
		for i, c := range r {
			if d := DisplayWidth(c.text); d > widths[i] {
				widths[i] = d
			}
		}
	}
	// 마지막 열이 화면 폭을 넘으면 그 열 시작 위치에 맞춰 줄바꿈한다.
	lastStart := 2
	for i := 0; i < len(widths)-1; i++ {
		lastStart += widths[i] + 2
	}
	lines := make([]string, 0, len(all))
	for _, r := range all {
		var b strings.Builder
		b.WriteString("  ")
		for i, c := range r {
			if i < len(r)-1 {
				b.WriteString(p.paint(c.color, c.text))
				b.WriteString(strings.Repeat(" ", widths[i]-DisplayWidth(c.text)+2))
				continue
			}
			for j, piece := range wrapText(c.text, p.width-lastStart) {
				if j > 0 {
					b.WriteString("\n" + strings.Repeat(" ", lastStart))
				}
				b.WriteString(p.paint(c.color, piece))
			}
		}
		b.WriteString("\n")
		lines = append(lines, b.String())
	}
	return lines
}

// wrapText는 s를 표시 폭 width 이하 줄로 나눈다. 공백 뒤나 / 뒤에서 끊고, 그런 자리가 없으면 글자 단위로 끊는다.
// width가 minWrapWidth보다 작거나 폭을 모르면(0) 나누지 않는다.
func wrapText(s string, width int) []string { return wrapTextBy(s, width, runeWidth) }

// wrapTextBy는 글자 폭을 cellWidth로 세는 wrapText다.
func wrapTextBy(s string, width int, cellWidth func(rune) int) []string {
	if width < minWrapWidth || widthBy(s, cellWidth) <= width {
		return []string{s}
	}
	var lines []string
	rs := []rune(s)
	for len(rs) > 0 {
		w, cut, brk := 0, 0, -1
		for cut < len(rs) {
			cw := cellWidth(rs[cut])
			if w+cw > width {
				break
			}
			w += cw
			if rs[cut] == ' ' || rs[cut] == '/' {
				brk = cut + 1
			}
			cut++
		}
		if cut < len(rs) && brk > 0 {
			cut = brk
		}
		if cut == 0 {
			cut = 1
		}
		lines = append(lines, strings.TrimRight(string(rs[:cut]), " "))
		rs = rs[cut:]
		for len(rs) > 0 && rs[0] == ' ' {
			rs = rs[1:]
		}
	}
	return lines
}

// StripControl은 C0(0x00~0x1F)·DEL(0x7F)·C1(U+0080~U+009F) 제어 문자를 지운다.
// 상태 파일·설정·git에서 온 글자가 터미널 제어 시퀀스(ESC·OSC 등)로 화면을 바꾸지 못하게 한다.
func StripControl(s string) string {
	isControl := func(r rune) bool { return r < 0x20 || (r >= 0x7f && r <= 0x9f) }
	if strings.IndexFunc(s, isControl) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isControl(r) {
			return -1
		}
		return r
	}, s)
}

// DisplayWidth는 문자열의 터미널 표시 폭이다. 한글·CJK 등 넓은 글자는 2칸으로 센다.
func DisplayWidth(s string) int { return widthBy(s, runeWidth) }

func widthBy(s string, cellWidth func(rune) int) int {
	n := 0
	for _, r := range s {
		n += cellWidth(r)
	}
	return n
}

// runeWidth는 DisplayWidth의 글자 하나 폭이다.
func runeWidth(r rune) int {
	switch {
	case r >= 0x1100 && r <= 0x115F, r >= 0x2E80 && r <= 0xA4CF, r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xF900 && r <= 0xFAFF, r >= 0xFE30 && r <= 0xFE4F, r >= 0xFF00 && r <= 0xFF60, r >= 0xFFE0 && r <= 0xFFE6:
		return 2
	}
	return 1
}

// riskLine은 Attention의 위험도 한 줄이다. 계산한 경우 RiskReason이 "high (score 13): ..." 형식이다.
func riskLine(a Attention) string {
	if a.Risk == RiskUnknown {
		if a.RiskReason != "" {
			return "unknown (" + a.RiskReason + ")"
		}
		return "unknown"
	}
	if a.RiskReason != "" {
		return a.RiskReason
	}
	return a.Risk
}

func riskColor(level string) string {
	switch level {
	case review.RiskHigh:
		return colorRed
	case review.RiskMedium:
		return colorYellow
	}
	return colorDim
}
