package wordfreq

import (
	"reflect"
	"testing"
)

func TestHiddenTopExcludingCase(t *testing.T) {
	got := TopExcluding("The the THE go", 5, []string{"The"})
	if len(got) != 1 || got[0] != (Count{"go", 1}) {
		t.Fatalf("대소문자 무시: %v", got)
	}
	text := "go go rust"
	if a, b := TopExcluding(text, 5, nil), Top(text, 5); !reflect.DeepEqual(a, b) {
		t.Fatalf("stop이 nil이면 Top과 같아야 함: %v vs %v", a, b)
	}
}
