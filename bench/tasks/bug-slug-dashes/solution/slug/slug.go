// Package slug는 제목을 URL 조각으로 바꾼다.
package slug

import "strings"

// Make는 s를 소문자 영문·숫자와 '-'로 된 조각으로 바꾼다.
// 영문·숫자가 아닌 글자가 이어지면 '-' 하나로 바꾸고, 앞뒤의 '-'는 지운다.
func Make(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if !dash {
				b.WriteRune('-')
				dash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}
