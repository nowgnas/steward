package wordfreq

import "strings"

// TopExcluding은 Top과 같지만 stop에 든 단어(대소문자 무시)는 세지 않는다.
func TopExcluding(text string, n int, stop []string) []Count {
	skip := map[string]bool{}
	for _, s := range stop {
		skip[strings.ToLower(s)] = true
	}
	var kept []string
	for _, w := range words(text) {
		if !skip[w] {
			kept = append(kept, w)
		}
	}
	return Top(strings.Join(kept, " "), n)
}
