package wordfreq

import "testing"

func TestTopCounts(t *testing.T) {
	got := Top("go go go rust rust zig", 2)
	if len(got) != 2 || got[0] != (Count{"go", 3}) || got[1] != (Count{"rust", 2}) {
		t.Fatalf("Top = %v", got)
	}
}
