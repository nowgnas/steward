package slug

import "testing"

func TestHiddenMakeEdges(t *testing.T) {
	for in, want := range map[string]string{
		"":          "",
		"!!!":       "",
		"ABC  123 ": "abc-123",
		"x":         "x",
	} {
		if got := Make(in); got != want {
			t.Errorf("Make(%q) = %q, want %q", in, got, want)
		}
	}
}
