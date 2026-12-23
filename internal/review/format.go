package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// 리뷰 결과의 두 묶음 표제어.
const (
	HeadingMustFix = "꼭 고칠 것"
	HeadingImprove = "개선할 것"
)

// ErrNoSections는 입력에 두 표제어가 하나도 없는 경우다.
var ErrNoSections = fmt.Errorf("리뷰 결과에 '## %s'·'## %s' 표제어가 없습니다", HeadingMustFix, HeadingImprove)

// Findings는 리뷰 결과의 두 묶음이다. JSON 입력·출력 형식이기도 하다.
type Findings struct {
	MustFix []string `json:"mustFix"`
	Improve []string `json:"improve"`
}

var (
	headingRe = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*\s*$`)
	itemRe    = regexp.MustCompile(`^( {0,3})(?:[-*+]|\d+[.)])\s+(.*)$`)
)

// Parse는 리뷰 결과를 읽는다. 첫 글자가 `{`면 JSON(mustFix·improve), 아니면 Markdown이다.
// Markdown은 두 표제어 아래의 목록 항목(-, *, +, 1.)을 모으고, 이어지는 줄은 같은 항목에 붙인다.
// 다른 표제어가 나오면 묶음이 끝난다. "없음" 항목은 버린다.
func Parse(input []byte) (Findings, error) {
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		// review format --json 출력(version, --slug의 risk·riskError 포함)도 다시 받는다. risk·riskError는
		// 그 시점 worktree의 참고 표시라 읽지 않고 버린다. 그 밖의 모르는 필드는 오류로 본다.
		var in struct {
			Version *int `json:"version"`
			Findings
			Risk      json.RawMessage `json:"risk"`
			RiskError json.RawMessage `json:"riskError"`
		}
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return Findings{}, fmt.Errorf("리뷰 결과 JSON 형식이 잘못되었습니다: %w", err)
		}
		// 객체 뒤에 다른 내용(두 번째 객체 등)이 있으면 그 내용을 버리지 않고 오류로 본다.
		var extra any
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			return Findings{}, errors.New("리뷰 결과 JSON 뒤에 다른 내용이 있습니다(객체 하나만 받습니다)")
		}
		if in.Version != nil && *in.Version != 1 {
			return Findings{}, fmt.Errorf("리뷰 결과 JSON의 version %d는 모릅니다(1만 읽습니다)", *in.Version)
		}
		return clean(in.Findings), nil
	}

	var f Findings
	var cur *[]string
	found := false
	inItem := false
	blank := false // 항목 안에서 빈 줄을 지났는지(다음 줄이 들여쓴 문단이면 같은 항목)
	fence := ""    // 코드 블록 안이면 여는 기호(``` 또는 ~~~)
	fenceIndent := 0
	itemIndent := 3 // 현재 항목 본문이 시작하는 칸(이어지는 줄은 이만큼만 뺀다)
	for _, line := range strings.Split(string(input), "\n") {
		line = strings.TrimRight(line, " \t\r")
		// 코드 블록 안의 줄(# 주석, 목록 기호, 빈 줄 포함)은 표제어·항목으로 보지 않고 현재 항목에 붙인다.
		// 코드의 상대 들여쓰기를 지키려고 여는 펜스의 들여쓰기만큼만 뺀다.
		if marker := fenceMarker(line); fence != "" || marker != "" {
			opening := fence == ""
			switch {
			case opening:
				fence, fenceIndent = marker, leadingSpaces(line)
			case marker != "" && strings.HasPrefix(marker, fence):
				fence = ""
			}
			text := stripSpaces(line, fenceIndent)
			if cur == nil {
				continue
			}
			if !inItem || len(*cur) == 0 {
				*cur = append(*cur, text)
				inItem, blank = true, false
				itemIndent = fenceIndent
				continue
			}
			if blank && opening {
				(*cur)[len(*cur)-1] += "\n"
			}
			(*cur)[len(*cur)-1] += "\n" + text
			blank = false
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil {
			title := strings.TrimRight(strings.TrimSpace(m[1]), ":：")
			switch title {
			case HeadingMustFix:
				cur, found = &f.MustFix, true
			case HeadingImprove:
				cur, found = &f.Improve, true
			default:
				cur = nil
			}
			inItem, blank = false, false
			continue
		}
		if cur == nil {
			continue
		}
		if strings.TrimSpace(line) == "" {
			blank = inItem
			continue
		}
		// 빈 줄 뒤라도 현재 항목 본문 시작 칸 이상 들여쓴 줄은 같은 항목의 다음 문단이다(빈 줄 보존).
		// 그보다 얕은 목록 기호는 같은 깊이의 새 항목이다.
		if blank && inItem && leadingSpaces(line) >= itemIndent && len(*cur) > 0 {
			(*cur)[len(*cur)-1] += "\n\n" + stripSpaces(line, itemIndent)
			blank = false
			continue
		}
		if blank {
			inItem, blank = false, false
		}
		// 목록 기호가 현재 항목 본문 시작 칸 이상으로 들여써졌으면 하위 목록이므로 현재 항목에 이어 붙인다.
		// 그보다 얕으면(목록 전체가 들여써진 경우 포함) 같은 깊이의 새 항목이다.
		if m := itemRe.FindStringSubmatch(line); m != nil && !(inItem && len(m[1]) >= itemIndent) {
			*cur = append(*cur, strings.TrimSpace(m[2]))
			inItem, blank = true, false
			itemIndent = displayCol(line, m[2])
			// 항목이 코드 블록으로 시작하면(1. ```go) 여기서 펜스가 열리고, 본문 시작 위치가 기준 들여쓰기다.
			if fence = fenceMarker(m[2]); fence != "" {
				fenceIndent = displayCol(line, m[2])
			}
			continue
		}
		text := strings.TrimSpace(line)
		if inItem && len(*cur) > 0 {
			(*cur)[len(*cur)-1] += "\n" + stripSpaces(line, itemIndent)
			continue
		}
		*cur = append(*cur, text) // 목록 기호 없는 문단도 한 항목으로 본다
		itemIndent = leadingSpaces(line)
		inItem = true
	}
	if !found {
		return Findings{}, ErrNoSections
	}
	return clean(f), nil
}

// fenceMarker는 줄이 코드 블록 경계(``` 또는 ~~~로 시작, 앞 공백 무시)면 그 기호를 돌려준다.
func fenceMarker(line string) string {
	t := strings.TrimLeft(line, " ")
	for _, m := range []string{"```", "~~~"} {
		if strings.HasPrefix(t, m) {
			n := len(t) - len(strings.TrimLeft(t, m[:1]))
			return t[:n]
		}
	}
	return ""
}

func leadingSpaces(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

// stripSpaces는 앞 공백을 최대 n칸 뺀다.
func stripSpaces(s string, n int) string {
	if k := leadingSpaces(s); k < n {
		n = k
	}
	return s[n:]
}

// displayCol은 line에서 sub가 시작하는 바이트 위치다(목록 기호 뒤 본문 시작 칸).
func displayCol(line, sub string) int {
	if i := strings.LastIndex(line, sub); i >= 0 {
		return i
	}
	return 0
}

func clean(f Findings) Findings {
	keep := func(items []string) []string {
		out := []string{}
		for _, it := range items {
			it = strings.TrimSpace(it)
			if it == "" || strings.TrimRight(it, ".") == "없음" {
				continue
			}
			out = append(out, it)
		}
		return out
	}
	return Findings{MustFix: keep(f.MustFix), Improve: keep(f.Improve)}
}

// Markdown은 두 묶음을 번호 목록으로 쓴다. 항목이 없으면 "없음"이다.
func Markdown(f Findings) string {
	var b strings.Builder
	section := func(title string, items []string) {
		fmt.Fprintf(&b, "## %s\n\n", title)
		if len(items) == 0 {
			b.WriteString("- 없음\n")
			return
		}
		for i, it := range items {
			lines := strings.Split(it, "\n")
			prefix := fmt.Sprintf("%d. ", i+1)
			indent := strings.Repeat(" ", len(prefix)) // 이어지는 줄은 본문 시작 칸에 맞춘다(10번부터 4칸)
			b.WriteString(prefix + lines[0] + "\n")
			for _, l := range lines[1:] {
				if l == "" {
					b.WriteString("\n")
					continue
				}
				b.WriteString(indent + l + "\n")
			}
		}
	}
	section(HeadingMustFix, f.MustFix)
	b.WriteString("\n")
	section(HeadingImprove, f.Improve)
	return b.String()
}
