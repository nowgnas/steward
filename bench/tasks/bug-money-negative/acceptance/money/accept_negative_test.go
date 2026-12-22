package money

import "testing"

func TestAcceptFormatNegative(t *testing.T) {
	for in, want := range map[int64]string{
		-150:    "-1.50",
		-5:      "-0.05",
		-123400: "-1,234.00",
	} {
		if got := Format(in); got != want {
			t.Errorf("Format(%d) = %q, want %q", in, got, want)
		}
	}
}
