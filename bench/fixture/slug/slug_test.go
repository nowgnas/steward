package slug

import "testing"

func TestMakeSimple(t *testing.T) {
	for in, want := range map[string]string{
		"Hello World": "hello-world",
		"Go 1.23":     "go-1-23",
		"abc":         "abc",
	} {
		if got := Make(in); got != want {
			t.Errorf("Make(%q) = %q, want %q", in, got, want)
		}
	}
}
