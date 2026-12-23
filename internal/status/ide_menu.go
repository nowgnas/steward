package status

import (
	"fmt"
	"io"
	"strings"
)

// ideMenu는 status --watch의 o 메뉴다. 먼저 worktree를 고르고, 이어서 열 앱을 고른다.
type ideMenu struct {
	worktrees []Worktree
	ides      []IDE
	// wt가 nil이면 worktree를 고르는 단계, 아니면 앱을 고르는 단계다.
	wt  *Worktree
	sel int
}

// ideChoice는 메뉴에서 확정한 worktree와 앱이다.
type ideChoice struct {
	slug, path string
	ide        IDE
}

func (m *ideMenu) count() int {
	if m.wt == nil {
		return len(m.worktrees)
	}
	return len(m.ides)
}

// handle은 키 하나를 처리한다. 앱까지 고르면 choice를, 메뉴를 닫아야 하면(취소·확정) closed를 돌려준다.
func (m *ideMenu) handle(k key) (choice *ideChoice, closed bool) {
	n := m.count()
	switch k {
	case keyDown:
		if n > 0 {
			m.sel = (m.sel + 1) % n
		}
	case keyUp:
		if n > 0 {
			m.sel = (m.sel - 1 + n) % n
		}
	case keyTop, keyPageUp:
		m.sel = 0
	case keyEnd, keyPageDown:
		m.sel = n - 1
	case keyQuit, keyEscape:
		return nil, true
	case keyEnter:
		if n == 0 {
			return nil, true
		}
		if m.wt == nil {
			wt := m.worktrees[m.sel]
			m.wt, m.sel = &wt, 0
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

// lines는 높이 height에 맞춘 메뉴 화면 줄이다. 항목이 화면보다 많으면 고른 항목이 보이도록 잘라 보여 준다.
func (m *ideMenu) lines(height int) []string {
	var title string
	var items []string
	if m.wt == nil {
		title = "Open in IDE — choose a worktree"
		w := 0
		for _, wt := range m.worktrees {
			w = max(w, DisplayWidth(StripControl(wt.Slug)))
		}
		for _, wt := range m.worktrees {
			slug := StripControl(wt.Slug)
			items = append(items, slug+strings.Repeat(" ", w-DisplayWidth(slug))+"  "+StripControl(displayPath(wt.Path)))
		}
	} else {
		title = fmt.Sprintf("Open %s (%s) — choose an app", StripControl(m.wt.Slug), StripControl(displayPath(m.wt.Path)))
		for _, ide := range m.ides {
			items = append(items, ide.Name)
		}
	}
	// 제목·빈 줄·안내 줄을 뺀 만큼 항목을 보여 준다.
	rows := len(items)
	if height > 0 && height-3 < rows {
		rows = max(height-3, 1)
	}
	start := 0
	if m.sel >= rows {
		start = m.sel - rows + 1
	}
	out := []string{title, ""}
	for i := start; i < start+rows && i < len(items); i++ {
		mark := "  "
		if i == m.sel {
			mark = "> "
		}
		out = append(out, mark+items[i])
	}
	hint := menuHint
	if rows < len(items) {
		hint = fmt.Sprintf("%d/%d · %s", m.sel+1, len(items), menuHint)
	}
	return append(out, hint)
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
