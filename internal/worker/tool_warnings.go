package worker

import (
	"fmt"
	"regexp"
	"strings"
)

// 단순한 명령만 판단한다. 인용·셸 연산·변수·여러 줄·복합 명령은 해석하지 않는다.
var verificationCommand = regexp.MustCompile(`^(go test [A-Za-z0-9_./=:@%+ -]+|make [A-Za-z0-9_][A-Za-z0-9_.-]*|gofmt [A-Za-z0-9_./=:@%+ -]+|\./gradlew [A-Za-z0-9_./=:@%+ -]+)$`)

// VerificationWarnings는 인식한 코드 스팬의 검증 명령이 허용되지 않으면 한 번씩 경고한다.
// Claude 권한 엔진을 재현하지 않으며, 해석이 불확실한 규칙은 경고를 생략한다.
func VerificationWarnings(prompt string, tools []string) []string {
	var out []string
	seen := make(map[string]bool)
	fence := ""
	for _, line := range strings.Split(prompt, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker := trimmed[:3]
			if fence == "" {
				fence = marker
			} else if fence == marker {
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		for _, span := range inlineCodeSpans(line) {
			cmd := strings.TrimSpace(span)
			if !verificationCommand.MatchString(cmd) || seen[cmd] {
				continue
			}
			seen[cmd] = true
			if !commandMayBeAllowed(cmd, tools) {
				out = append(out, fmt.Sprintf("지시문의 검증 명령 %q가 최종 허용 도구 목록에 없습니다(승인이 필요할 수 있습니다)", cmd))
			}
		}
	}
	return out
}

func commandMayBeAllowed(cmd string, tools []string) bool {
	for _, tool := range tools {
		if tool == "Bash" {
			return true
		}
		rule, ok := strings.CutPrefix(tool, "Bash(")
		if !ok || !strings.HasSuffix(rule, ")") {
			continue
		}
		rule = strings.TrimSuffix(rule, ")")
		if rule == cmd || rule == "*" || rule == ":*" {
			return true
		}
		if strings.HasSuffix(rule, ":*") {
			prefix := strings.TrimSuffix(rule, ":*")
			if cmd == prefix || strings.HasPrefix(cmd, prefix+" ") {
				return true
			}
			rule = prefix
		}
		// 앞/중간 와일드카드나 이스케이프는 정확한 CLI 매칭을 알 수 없으므로 경고하지 않는다.
		if strings.ContainsAny(rule, "*?\\") {
			return true
		}
	}
	return false
}

// inlineCodeSpans는 같은 길이의 backtick으로 닫힌 한 줄 코드 스팬만 읽는다.
func inlineCodeSpans(line string) []string {
	var spans []string
	for i := 0; i < len(line); {
		if line[i] != '`' {
			i++
			continue
		}
		start := i
		for i < len(line) && line[i] == '`' {
			i++
		}
		width, content := i-start, i
		for i < len(line) {
			if line[i] != '`' {
				i++
				continue
			}
			close := i
			for i < len(line) && line[i] == '`' {
				i++
			}
			if i-close == width {
				spans = append(spans, line[content:close])
				break
			}
		}
	}
	return spans
}
