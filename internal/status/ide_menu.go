package status

import (
	"fmt"
	"io"
	"strings"
)

// ideMenu는 status --watch의 o 메뉴다. 먼저 열 대상(워커의 worktree)을 고르고, 이어서 열 앱을 고른다.
type ideMenu struct {
	targets []OpenTarget
	ides    []IDE
	// wt가 nil이면 대상을 고르는 단계, 아니면 앱을 고르는 단계다.
	wt  *OpenTarget
	sel int
	// msg는 열 수 없는 대상을 골랐을 때 안내 줄 위에 보이는 이유다. 다음 키에서 지운다.
	msg string
	// page는 마지막으로 그린 화면에 보인 항목 수다(PgDn·PgUp·space·b가 이만큼 움직임). 0이면 끝까지 움직인다.
	page int
}

// ideChoice는 메뉴에서 확정한 worktree와 앱이다.
type ideChoice struct {
	slug, path string
	ide        IDE
}

func (m *ideMenu) count() int {
	if m.wt == nil {
		return len(m.targets)
	}
	return len(m.ides)
}

// handle은 키 하나를 처리한다. 앱까지 고르면 choice를, 메뉴를 닫아야 하면(취소·확정) closed를 돌려준다.
func (m *ideMenu) handle(k key) (choice *ideChoice, closed bool) {
	n := m.count()
	m.msg = ""
	switch k {
	case keyDown:
		if n > 0 {
			m.sel = (m.sel + 1) % n
		}
	case keyUp:
		if n > 0 {
			m.sel = (m.sel - 1 + n) % n
		}
	case keyTop:
		m.sel = 0
	case keyEnd:
		m.sel = n - 1
	case keyPageDown, keyPageUp:
		step := m.page
		if step <= 0 {
			step = n
		}
		if k == keyPageUp {
			step = -step
		}
		m.sel = min(max(m.sel+step, 0), n-1)
	case keyQuit, keyEscape:
		return nil, true
	case keyEnter:
		if n == 0 {
			return nil, true
		}
		if m.wt == nil {
			t := m.targets[m.sel]
			if t.Unavailable != "" {
				// 열 수 없는 대상은 이유만 보여 주고 메뉴에 머문다.
				m.msg = fmt.Sprintf("Cannot open %s: %s", StripControl(t.Slug), t.Unavailable)
				return nil, false
			}
			m.wt, m.sel = &t, 0
			return nil, false
		}
		return &ideChoice{slug: m.wt.Slug, path: m.wt.Path, ide: m.ides[m.sel]}, true
	}
	if m.sel < 0 {
		m.sel = 0
	}
	return nil, false
}

// menuHint는 메뉴 맨 아래 키 안내다.
const menuHint = "j/k·↑/↓ move · Enter select · Esc/q cancel"

// lines는 높이 height·폭 width에 맞춘 메뉴 화면 줄이다(0이면 모름). 항목이 화면보다 많으면 고른 항목이 보이도록
// 잘라 보여 주고, 아주 낮은 화면에서는 제목·빈 줄·안내 줄을 차례로 뺀다. 폭보다 긴 줄은 자른다(경로는 앞쪽을 줄임).
func (m *ideMenu) lines(height, width int) []string {
	var title string
	var items []string
	if m.wt == nil {
		title = "Open in IDE — choose a worktree"
		// 칸: 이름, 상태, 저장소, 경로(열 수 없으면 이유). 상태·저장소가 모두 비면 그 칸은 그리지 않는다.
		ws, wst, wr := 0, 0, 0
		for _, t := range m.targets {
			ws = max(ws, DisplayWidth(StripControl(t.Slug)))
			wst = max(wst, DisplayWidth(StripControl(t.Status)))
			wr = max(wr, DisplayWidth(StripControl(t.Repo)))
		}
		// 폭이 좁아 경로 칸에 8칸, 또는 가장 긴 열 수 없는 이유가 남지 않으면 저장소 칸, 그다음 상태 칸을 뺀다.
		need := 8
		for _, t := range m.targets {
			if t.Unavailable != "" {
				need = max(need, DisplayWidth("("+t.Unavailable+")"))
			}
		}
		colW := func(w int) int {
			if w == 0 {
				return 0
			}
			return w + 2
		}
		if width > 0 && 2+ws+2+colW(wst)+colW(wr)+need > width {
			wr = 0
		}
		if width > 0 && 2+ws+2+colW(wst)+need > width {
			wst = 0
		}
		pad := func(s string, w int) string {
			if w == 0 {
				return ""
			}
			return s + strings.Repeat(" ", w-DisplayWidth(s)) + "  "
		}
		for _, t := range m.targets {
			slug := StripControl(t.Slug)
			head := slug + strings.Repeat(" ", ws-DisplayWidth(slug)) + "  " +
				pad(StripControl(t.Status), wst) + pad(StripControl(t.Repo), wr)
			path := StripControl(displayPath(t.Path))
			room := width - 2 - DisplayWidth(head) // 표시 줄은 "> " + head + path다.
			if t.Unavailable != "" {
				// 열 수 없는 이유는 잘리지 않게 남기고, 남는 폭이 있을 때만 그 앞에 경로를 붙인다.
				reason := "(" + t.Unavailable + ")"
				switch {
				case t.Path == "":
					path = reason
				case width <= 0:
					path += " " + reason
				case room-DisplayWidth(reason)-1 >= 8:
					path = shortenLeft(path, room-DisplayWidth(reason)-1) + " " + reason
				default:
					path = reason
				}
			} else if width > 0 {
				// 넘치면 경로의 앞쪽을 줄여 끝(worktree 폴더 이름)을 남긴다.
				path = shortenLeft(path, room)
			}
			items = append(items, head+path)
		}
	} else {
		title = appTitle(StripControl(m.wt.Slug), StripControl(displayPath(m.wt.Path)), width)
		for _, ide := range m.ides {
			items = append(items, ide.Name)
		}
	}
	// 화면 높이에 따라 제목·빈 줄(위)과 안내 줄(아래)을 둘지 정하고, 남은 행에 항목을 보여 준다.
	var head []string
	showHint := true
	switch {
	case height <= 0 || height >= 4:
		head = []string{title, ""}
	case height == 3:
		head = []string{title}
	case height == 2:
	default: // 1행이면 고른 항목만
		showHint = false
	}
	if height == 1 && m.msg != "" {
		// 1행이면 열 수 없는 이유를 고른 항목 대신 보인다.
		m.page = 1
		return []string{truncateEnd(m.msg, max(width, 0))}
	}
	// 열 수 없는 이유(msg)는 안내 줄 위 한 행에 보인다. 항목이 화면을 채우면 그 행을 먼저 비워 두고,
	// 그럴 자리도 없는 낮은 화면이면 이번 한 번은 안내 줄 대신 보인다.
	showMsg := m.msg != "" && showHint
	msgRow := showMsg
	rows := len(items)
	if height > 0 {
		avail := height - len(head)
		if showHint {
			avail--
		}
		if showMsg {
			msgRow = avail >= 2
			if msgRow {
				avail--
			}
		}
		rows = min(rows, max(avail, 1))
	}
	m.page = rows
	start := 0
	if m.sel >= rows {
		start = m.sel - rows + 1
	}
	out := append([]string(nil), head...)
	for i := start; i < start+rows && i < len(items); i++ {
		mark := "  "
		if i == m.sel {
			mark = "> "
		}
		out = append(out, mark+items[i])
	}
	if msgRow {
		out = append(out, m.msg)
	}
	if showHint {
		hint := menuHint
		if rows < len(items) {
			hint = fmt.Sprintf("%d/%d · %s", m.sel+1, len(items), menuHint)
		}
		if showMsg && !msgRow {
			hint = m.msg
		}
		out = append(out, hint)
	}
	if width > 0 {
		for i, l := range out {
			out[i] = truncateEnd(l, width)
		}
	}
	return out
}

// truncateEnd는 s가 표시 폭 w를 넘으면 뒤를 자르고 "…"을 붙인다.
func truncateEnd(s string, w int) string {
	if w <= 0 || DisplayWidth(s) <= w {
		return s
	}
	rs := []rune(s)
	for len(rs) > 0 && DisplayWidth(string(rs))+1 > w {
		rs = rs[:len(rs)-1]
	}
	return string(rs) + "…"
}

// appTitle은 앱 단계 제목이다. 뒤를 자르면 앱을 고르는 단계라는 것이 사라지므로, 폭이 모자라면
// 경로 앞쪽을 줄이고, 경로에 8칸도 남지 않으면 경로를 빼고, 그래도 넘치면 slug 뒤를 줄인다.
// width가 0보다 크면 돌려주는 제목은 항상 width 칸 안에 든다.
func appTitle(slug, path string, width int) string {
	const tail = " — choose an app"
	full := "Open " + slug + " (" + path + ")" + tail
	if width <= 0 || DisplayWidth(full) <= width {
		return full
	}
	if room := width - DisplayWidth("Open "+slug+" ()"+tail); room >= 8 {
		return "Open " + slug + " (" + shortenLeft(path, room) + ")" + tail
	}
	if DisplayWidth("Open "+slug+tail) <= width {
		return "Open " + slug + tail
	}
	// slug도 3칸("x…" 이상)이 남지 않을 만큼 좁으면 앱을 고르라는 말만 남긴다.
	if room := width - DisplayWidth("Open "+tail); room >= 3 {
		return "Open " + truncateEnd(slug, room) + tail
	}
	// 이보다 좁으면(13칸 미만) 이 문구도 폭에 맞게 자른다. 호출자가 아니라 여기서도 폭을 넘지 않게 해 둔다.
	return truncateEnd("Choose an app", width)
}

// shortenLeft는 s가 표시 폭 w를 넘으면 앞을 잘라 "…"을 붙인다(경로 끝을 남김). w가 너무 작으면 그대로 둔다.
func shortenLeft(s string, w int) string {
	if w < 8 || DisplayWidth(s) <= w {
		return s
	}
	rs := []rune(s)
	for len(rs) > 0 && DisplayWidth(string(rs))+1 > w {
		rs = rs[1:]
	}
	return "…" + string(rs)
}

// drawMenu는 메뉴 줄을 화면 처음부터 그리고 그 아래 남은 대시보드는 지운다.
func drawMenu(w io.Writer, lines []string) error {
	var b strings.Builder
	b.WriteString(cursorHome)
	b.WriteString(strings.Join(lines, clearLineEnd+"\n"))
	b.WriteString(clearLineEnd + clearDown)
	_, err := io.WriteString(w, b.String())
	return err
}
