package wordfreq

import "testing"

func TestHiddenTopNonPositive(t *testing.T) {
	for _, n := range []int{0, -1} {
		if got := Top("a b", n); len(got) != 0 {
			t.Errorf("Top(n=%d) = %v, want 빈 결과", n, got)
		}
	}
	if got := Top("", 3); len(got) != 0 {
		t.Errorf("빈 글: %v", got)
	}
}
