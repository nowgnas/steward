package csvsum

import (
	"strings"
	"testing"
)

func TestAcceptSumTrimsSpaces(t *testing.T) {
	got, err := Sum(strings.NewReader(" name , price \nA, 1.5\nB,2 \n"), "price")
	if err != nil || got != 3.5 {
		t.Fatalf("Sum = %v, %v", got, err)
	}
}

func TestAcceptSumRejectsNonNumber(t *testing.T) {
	if _, err := Sum(strings.NewReader("name,price\nA,1\nB,x\n"), "price"); err == nil {
		t.Fatal("숫자가 아닌 값은 오류여야 함")
	}
}
