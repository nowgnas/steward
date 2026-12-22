package money

import "testing"

func TestHiddenFormatNegativeGrouping(t *testing.T) {
	for in, want := range map[int64]string{
		-123456789: "-1,234,567.89",
		-100000:    "-1,000.00",
		-99:        "-0.99",
		99:         "0.99",
	} {
		if got := Format(in); got != want {
			t.Errorf("Format(%d) = %q, want %q", in, got, want)
		}
	}
}
