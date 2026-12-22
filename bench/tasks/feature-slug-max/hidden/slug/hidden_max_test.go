package slug

import "testing"

func TestHiddenMakeMaxEdges(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"Supercalifragilistic", 5, "super"},
		{"abc def", 0, ""},
		{"abc def", -3, ""},
		{"ab cd ef", 5, "ab-cd"},
		{"ab cd ef", 6, "ab-cd"},
	}
	for _, c := range cases {
		if got := MakeMax(c.in, c.max); got != c.want {
			t.Errorf("MakeMax(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}
