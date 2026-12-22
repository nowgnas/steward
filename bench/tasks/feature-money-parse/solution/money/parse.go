package money

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Parse는 Format 형식("1,234.56", "-0.05", "12")의 금액을 센트로 읽는다.
// 빈 문자열, 숫자·쉼표·소수점이 아닌 글자, 소수점 아래 세 자리 이상은 오류다.
func Parse(s string) (int64, error) {
	neg := strings.HasPrefix(s, "-")
	body := strings.TrimPrefix(s, "-")
	whole, frac, hasDot := strings.Cut(body, ".")
	whole = strings.ReplaceAll(whole, ",", "")
	if whole == "" || (hasDot && frac == "") || len(frac) > 2 || !digits(whole) || !digits(frac) {
		return 0, fmt.Errorf("금액 형식이 아닙니다: %q", s)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("금액이 너무 큽니다: %q", s)
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	if w > (1<<63-1-f)/100 {
		return 0, errors.New("금액이 너무 큽니다")
	}
	v := w*100 + f
	if neg {
		v = -v
	}
	return v, nil
}

func digits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
