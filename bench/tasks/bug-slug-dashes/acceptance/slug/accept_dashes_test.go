package slug

import "testing"

func TestAcceptMakeCollapsesDashes(t *testing.T) {
	for in, want := range map[string]string{
		"Hello,  World!": "hello-world",
		"--a--b--":       "a-b",
		"a & b":          "a-b",
	} {
		if got := Make(in); got != want {
			t.Errorf("Make(%q) = %q, want %q", in, got, want)
		}
	}
}
