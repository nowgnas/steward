package money

import "testing"

func TestHiddenParseEdges(t *testing.T) {
	for _, in := range []string{"-", ".", "1.2.3", "1a", "--1", "1.", " 1"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q)는 오류여야 함", in)
		}
	}
	for _, c := range []int64{0, 7, 123456, 100000000} {
		got, err := Parse(Format(c))
		if err != nil || got != c {
			t.Errorf("Parse(Format(%d)) = %d, %v", c, got, err)
		}
	}
}
