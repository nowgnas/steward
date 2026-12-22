package wordfreq

import (
	"reflect"
	"testing"
)

func TestAcceptTopTiesSorted(t *testing.T) {
	want := []Count{{"a", 2}, {"b", 2}, {"c", 2}, {"d", 1}}
	for i := 0; i < 50; i++ {
		if got := Top("c b a d a b c", 4); !reflect.DeepEqual(got, want) {
			t.Fatalf("Top = %v, want %v", got, want)
		}
	}
}
