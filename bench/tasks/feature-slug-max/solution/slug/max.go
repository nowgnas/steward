package slug

import "strings"

// MakeMax는 Make 결과를 max 글자 이하로 줄인다. 길면 max 글자 안의 마지막 '-' 앞까지 남기고,
// 첫 단어부터 max보다 길면 max 글자에서 자른다. max가 0 이하면 빈 문자열이다.
func MakeMax(s string, max int) string {
	if max <= 0 {
		return ""
	}
	out := Make(s)
	if len(out) <= max {
		return out
	}
	if out[max] == '-' {
		return out[:max]
	}
	if i := strings.LastIndexByte(out[:max], '-'); i > 0 {
		return out[:i]
	}
	return out[:max]
}
