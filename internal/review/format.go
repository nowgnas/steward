package review

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	itemRe    = regexp.MustCompile(`^\s{0,3}(?:[-*+]|\d+[.)])\s+(.*)$`)
)

// Parse는 리뷰 결과를 읽는다. 첫 글자가 `{`면 JSON(mustFix·improve), 아니면 Markdown이다.
// Markdown은 두 표제어 아래의 목록 항목(-, *, +, 1.)을 모으고, 이어지는 줄은 같은 항목에 붙인다.
// 다른 표제어가 나오면 묶음이 끝난다. "없음" 항목은 버린다.
func Parse(input []byte) (Findings, error) {
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var f Findings
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			return Findings{}, fmt.Errorf("리뷰 결과 JSON 형식이 잘못되었습니다: %w", err)
		}
		return clean(f), nil
	}

	var f Findings
	var cur *[]string
	found := false
	inItem := false
	for _, line := range strings.Split(string(input), "\n") {
		line = strings.TrimRight(line, " \t\r")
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
			inItem = false
			continue
		}
		if cur == nil {
			continue
		}
		if strings.TrimSpace(line) == "" {
			inItem = false
			continue
		}
		if m := itemRe.FindStringSubmatch(line); m != nil {
			*cur = append(*cur, strings.TrimSpace(m[1]))
			inItem = true
			continue
		}
		text := strings.TrimSpace(line)
		if inItem && len(*cur) > 0 {
			(*cur)[len(*cur)-1] += "\n" + text
			continue
		}
		*cur = append(*cur, text) // 목록 기호 없는 문단도 한 항목으로 본다
		inItem = true
	}
	if !found {
		return Findings{}, ErrNoSections
	}
	return clean(f), nil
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
			fmt.Fprintf(&b, "%d. %s\n", i+1, lines[0])
			for _, l := range lines[1:] {
				b.WriteString("   " + l + "\n")
			}
		}
	}
	section(HeadingMustFix, f.MustFix)
	b.WriteString("\n")
	section(HeadingImprove, f.Improve)
	return b.String()
}
