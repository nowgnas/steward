package money

import "testing"

func TestAcceptParse(t *testing.T) {
	for in, want := range map[string]int64{
		"1,234.56": 123456,
		"12":       1200,
		"12.3":     1230,
		"0.05":     5,
		"-0.05":    -5,
	} {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "12.345"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q)는 오류여야 함", in)
		}
	}
}
