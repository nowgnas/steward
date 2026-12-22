package money

import "testing"

func TestFormat(t *testing.T) {
	for in, want := range map[int64]string{
		0:        "0.00",
		5:        "0.05",
		123456:   "1,234.56",
		10000000: "100,000.00",
	} {
		if got := Format(in); got != want {
			t.Errorf("Format(%d) = %q, want %q", in, got, want)
		}
	}
}
