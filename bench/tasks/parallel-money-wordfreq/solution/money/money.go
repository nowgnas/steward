// Package money는 센트 단위 금액을 다룬다.
package money

import (
	"fmt"
	"strconv"
)

// Format은 센트 단위 금액을 천 단위 쉼표가 들어간 "1,234.56" 형식으로 쓴다. 음수는 맨 앞에 '-'를 붙인다.
func Format(cents int64) string {
	sign := ""
	u := uint64(cents)
	if cents < 0 {
		sign = "-"
		u = uint64(-(cents + 1)) + 1
	}
	return sign + group(u/100) + "." + fmt.Sprintf("%02d", u%100)
}

// group은 n에 천 단위 쉼표를 넣는다.
func group(n uint64) string {
	s := strconv.FormatUint(n, 10)
	out := make([]byte, 0, len(s)+len(s)/3)
	for i := 0; i < len(s); i++ {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	return string(out)
}
