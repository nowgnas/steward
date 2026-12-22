// Package money는 센트 단위 금액을 다룬다.
package money

import (
	"fmt"
	"strconv"
)

// Format은 센트 단위 금액을 천 단위 쉼표가 들어간 "1,234.56" 형식으로 쓴다.
func Format(cents int64) string {
	whole := cents / 100
	frac := cents % 100
	return group(whole) + "." + fmt.Sprintf("%02d", frac)
}

// group은 n에 천 단위 쉼표를 넣는다.
func group(n int64) string {
	s := strconv.FormatInt(n, 10)
	out := make([]byte, 0, len(s)+len(s)/3)
	for i := 0; i < len(s); i++ {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	return string(out)
}
