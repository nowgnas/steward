package slug

import "testing"

func TestAcceptMakeMax(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"Hello World Again", 11, "hello-world"},
		{"Hello World Again", 12, "hello-world"},
		{"abc", 10, "abc"},
		{"Hello World", 11, "hello-world"},
	}
	for _, c := range cases {
		if got := MakeMax(c.in, c.max); got != c.want {
			t.Errorf("MakeMax(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
	}
}
