package csvsum

import (
	"strings"
	"testing"
)

func TestSum(t *testing.T) {
	got, err := Sum(strings.NewReader("name,price\nA,1.5\nB,2\n"), "price")
	if err != nil || got != 3.5 {
		t.Fatalf("Sum = %v, %v", got, err)
	}
	if _, err := Sum(strings.NewReader("name,price\n"), "qty"); err == nil {
		t.Fatal("없는 열은 오류여야 함")
	}
}
