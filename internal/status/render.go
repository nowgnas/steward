package status

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	colorCyan   = "\x1b[36m"
)

// RenderOptions는 대시보드 표시 방식이다.
type RenderOptions struct {
	Color    bool
	Watch    bool
	Interval time.Duration
	// Width는 화면 폭(표시 칸 수)이다. 0이면 DefaultWidth.
	Width int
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
	renderWorkers(&b, p, s)
	renderCLIs(&b, p, s)
	renderWorktrees(&b, p, s)
	renderEvents(&b, p, s)
	_, err := io.WriteString(w, b.String())
	return err
}

func renderHeader(b *strings.Builder, p painter, s Snapshot, o RenderOptions) {
	title := " steward 상태 "
	line := "시각 " + s.GeneratedAt.In(route.KST).Format("2006-01-02 15:04:05 KST")
	if o.Watch {
		line += fmt.Sprintf(" · %s마다 갱신 · Ctrl+C로 종료", o.Interval)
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
	section(b, p, fmt.Sprintf("확인 필요 (%d)", len(s.Attention)), color)
	if len(s.Attention) == 0 {
		note(b, p, "확인할 항목이 없습니다.")
		return
	}
	rows := make([][]cell, 0, len(s.Attention))
	for _, a := range s.Attention {
		label, c := attentionLabel(a.Kind)
		rows = append(rows, []cell{{label, c}, {orDash(a.Slug), colorBold}, {a.Message, ""}})
	}
	for i, line := range tableLines(p, nil, rows) {
		b.WriteString(line)
		if next := s.Attention[i].Next; next != "" {
			writeWrapped(b, p, 6, "→ ", StripControl(next), colorDim)
		}
	}
}

func attentionLabel(kind string) (string, string) {
	switch kind {
	case AttentionStateError:
		return "✖ 상태 오류", colorRed
	case AttentionBlocked:
		return "✖ 막힘", colorRed
	case AttentionReviewGate:
		return "✖ 리뷰 게이트", colorRed
	case AttentionProcessGone:
		return "✖ 프로세스 없음", colorRed
	case AttentionStale:
		return "▲ 유휴 초과", colorYellow
	case AttentionReview:
		return "● 사람 리뷰 대기", colorYellow
	}
	return "● " + kind, colorYellow
}

func renderWorkers(b *strings.Builder, p painter, s Snapshot) {
	active := 0
	for _, w := range s.Workers {
		if worker.Active(w.Status) {
			active++
		}
	}
	title := fmt.Sprintf("워커 (활성 %d", active)
	if s.MaxWorkers > 0 {
		title += fmt.Sprintf("/%d", s.MaxWorkers)
	}
	section(b, p, title+")", colorCyan)
	if len(s.Workers) == 0 {
		note(b, p, "워커 기록이 없습니다. steward worker add <slug> --cli <cli>로 기록하세요.")
		return
	}
	// 브랜치가 모두 steward/<slug>면 slug와 같은 정보라 열을 빼 경로 자리를 넓힌다.
	showBranch := false
	for _, w := range s.Workers {
		if w.Branch != "" && w.Branch != "steward/"+w.Slug {
			showBranch = true
		}
	}
	header := []string{"slug", "상태", "CLI(모델)", "경과", "PID", "worktree"}
	if showBranch {
		header = []string{"slug", "상태", "CLI(모델)", "경과", "PID", "브랜치", "worktree"}
	}
	rows := make([][]cell, 0, len(s.Workers))
	for _, w := range s.Workers {
		cli := w.CLI
		if w.Model != "" {
			cli += "(" + w.Model + ")"
		}
		elapsed := ShortDuration(time.Duration(w.ElapsedSeconds) * time.Second)
		elapsedColor := ""
		if w.Stale {
			elapsed += " (유휴 " + ShortDuration(time.Duration(w.IdleSeconds)*time.Second) + ")"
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
	for _, w := range s.Workers {
		if len(w.Notes) > 0 {
			note(b, p, fmt.Sprintf("메모 %s: %s", w.Slug, strings.Join(w.Notes, " · ")))
		}
	}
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
		return cell{fmt.Sprintf("%d 실행 중", w.PID), colorGreen}
	}
	return cell{fmt.Sprintf("%d 없음", w.PID), colorRed}
}

func renderCLIs(b *strings.Builder, p painter, s Snapshot) {
	section(b, p, "CLI 사용량 · 쿨다운", colorCyan)
	header := []string{"CLI", "모델", "상태", "남은 시간", "해제 시각"}
	rows := make([][]cell, 0, len(s.CLIs))
	for _, c := range s.CLIs {
		if c.Available {
			rows = append(rows, []cell{{c.CLI, colorBold}, {c.Model, ""}, {"✓ 가능", colorGreen}, {"-", colorDim}, {"-", colorDim}})
			continue
		}
		rows = append(rows, []cell{
			{c.CLI, colorBold}, {c.Model, ""}, {"✗ 쿨다운", colorRed},
			{ShortDuration(time.Duration(c.RemainingSeconds) * time.Second), colorYellow},
			{c.Until.In(route.KST).Format("01-02 15:04 KST"), ""},
		})
	}
	writeTable(b, p, header, rows)
}

func renderWorktrees(b *strings.Builder, p painter, s Snapshot) {
	section(b, p, fmt.Sprintf("Git worktree (%d)", len(s.Worktrees)), colorCyan)
	switch {
	case !s.Repo.InRepo:
		note(b, p, "git 저장소 밖입니다. --repo <경로>로 저장소를 지정하세요.")
		return
	case s.Repo.Error != "":
		b.WriteString("  " + p.paint(colorRed, "worktree를 확인하지 못했습니다: "+StripControl(s.Repo.Error)) + "\n")
		return
	}
	note(b, p, fmt.Sprintf("저장소 %s (기본 브랜치 %s)", filepath.Base(s.Repo.Path), s.Repo.Base))
	if len(s.Worktrees) == 0 {
		note(b, p, "steward/ worktree가 없습니다.")
		return
	}
	header := []string{"slug", "정리", "경로", "사유"}
	rows := make([][]cell, 0, len(s.Worktrees))
	for _, w := range s.Worktrees {
		clean := cell{"유지", colorDim}
		if w.Cleanable {
			clean = cell{"정리 가능", colorGreen}
		}
		rows = append(rows, []cell{{w.Slug, colorBold}, clean, {displayPath(w.Path), colorDim}, {orDash(w.Reason), ""}})
	}
	writeTable(b, p, header, rows)
}

func renderEvents(b *strings.Builder, p painter, s Snapshot) {
	if len(s.Events) == 0 {
		section(b, p, "최근 이벤트", colorCyan)
		note(b, p, "이벤트가 없습니다.")
		return
	}
	section(b, p, fmt.Sprintf("최근 이벤트 (%d)", len(s.Events)), colorCyan)
	header := []string{"시각", "종류", "slug", "요약"}
	rows := make([][]cell, 0, len(s.Events))
	for _, e := range s.Events {
		rows = append(rows, []cell{
			{e.At.In(route.KST).Format("01-02 15:04:05"), colorDim},
			{e.Type, eventColor(e.Type)},
			{orDash(e.Slug), colorBold},
			{eventSummary(e), ""},
		})
	}
	writeTable(b, p, header, rows)
}

func eventColor(t string) string {
	switch t {
	case state.EventWorkerRunFailed, state.EventCLILimited, state.EventReviewFailed, state.EventReviewUnknown, state.EventNotifyFailed:
		return colorRed
	case state.EventWorkerRunCompleted, state.EventCLIRecovered, state.EventReviewPassed, state.EventReviewSaved, state.EventNotifySent:
		return colorGreen
	}
	return ""
}

func eventSummary(e state.Event) string {
	var parts []string
	for _, s := range []string{e.CLI, e.Status, e.Detail} {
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
// 예: steward | 확인필요 1 | 워커 2(진행1 사람리뷰1) | CLI: claude✓ codex✗(14m) agy✓ | wt 2
func Compact(s Snapshot, color bool) string {
	p := painter{color: color}
	parts := []string{p.paint(colorBold, "steward")}

	att := fmt.Sprintf("확인필요 %d", len(s.Attention))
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
	workers := fmt.Sprintf("워커 %d", total)
	var detail []string
	for _, st := range worker.Statuses() {
		if counts[st] > 0 {
			// 한 줄 요약은 공백으로 항목을 나누므로 라벨 안의 공백을 뺀다(예: 에이전트리뷰1 사람리뷰1).
			label := strings.ReplaceAll(worker.StatusLabel(st), " ", "")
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
	if p == home {
		return "~"
	}
	if rel, err := filepath.Rel(home, p); err == nil && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		return "~/" + rel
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
func wrapText(s string, width int) []string {
	if width < minWrapWidth || DisplayWidth(s) <= width {
		return []string{s}
	}
	var lines []string
	rs := []rune(s)
	for len(rs) > 0 {
		w, cut, brk := 0, 0, -1
		for cut < len(rs) {
			cw := DisplayWidth(string(rs[cut]))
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
func DisplayWidth(s string) int {
	n := 0
	for _, r := range s {
		switch {
		case r >= 0x1100 && r <= 0x115F, r >= 0x2E80 && r <= 0xA4CF, r >= 0xAC00 && r <= 0xD7A3,
			r >= 0xF900 && r <= 0xFAFF, r >= 0xFE30 && r <= 0xFE4F, r >= 0xFF00 && r <= 0xFF60, r >= 0xFFE0 && r <= 0xFFE6:
			n += 2
		default:
			n++
		}
	}
	return n
}
