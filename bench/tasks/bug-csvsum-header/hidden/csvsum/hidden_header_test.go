package csvsum

import (
	"strings"
	"testing"
)

func TestHiddenSumEdges(t *testing.T) {
	if _, err := Sum(strings.NewReader("name,price\nA,1.5abc\n"), "price"); err == nil {
		t.Error("숫자 뒤에 글자가 붙은 값도 오류여야 함")
	}
	if _, err := Sum(strings.NewReader(""), "price"); err == nil {
		t.Error("빈 입력은 오류여야 함")
	}
	got, err := Sum(strings.NewReader("price,qty\n1,2\n3,4\n"), " qty ")
	if err != nil || got != 6 {
		t.Errorf("열 이름의 공백도 무시: %v, %v", got, err)
	}
}
