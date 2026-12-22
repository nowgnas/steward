// Package wordfreq는 글에서 많이 나온 단어를 센다.
package wordfreq

import (
	"sort"
	"strings"
	"unicode"
)

// Count는 단어와 나온 횟수다.
type Count struct {
	Word string
	N    int
}

// Top은 text에서 많이 나온 단어 n개를 많은 순으로 돌려준다. 횟수가 같으면 단어의 사전 순이다.
// 단어는 소문자로 세고, 글자·숫자가 아닌 문자로 나눈다. n이 0 이하면 빈 결과다.
func Top(text string, n int) []Count {
	if n <= 0 {
		return []Count{}
	}
	m := map[string]int{}
	for _, w := range words(text) {
		m[w]++
	}
	out := make([]Count, 0, len(m))
	for w, c := range m {
		out = append(out, Count{Word: w, N: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Word < out[j].Word
	})
	if n < len(out) {
		out = out[:n]
	}
	return out
}

func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}
