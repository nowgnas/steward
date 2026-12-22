package wordfreq

import "testing"

func TestAcceptTopExcluding(t *testing.T) {
	got := TopExcluding("the go the go the rust", 2, []string{"the"})
	if len(got) != 2 || got[0] != (Count{"go", 2}) || got[1] != (Count{"rust", 1}) {
		t.Fatalf("TopExcluding = %v", got)
	}
}
