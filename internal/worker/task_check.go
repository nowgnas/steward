package worker

import (
	"regexp"
	"strings"
)

const (
	TaskSectionGoal         = "goal"
	TaskSectionScope        = "scope"
	TaskSectionAcceptance   = "acceptance"
	TaskSectionVerification = "verification"
	TaskSectionStop         = "stop"
)

var requiredTaskSections = []string{
	TaskSectionGoal,
	TaskSectionScope,
	TaskSectionAcceptance,
	TaskSectionVerification,
	TaskSectionStop,
}

var taskSectionMissingMessage = map[string]string{
	TaskSectionGoal:         "목표 섹션이 없거나 비어 있습니다",
	TaskSectionScope:        "범위 섹션이 없거나 비어 있습니다",
	TaskSectionAcceptance:   "완료 기준 섹션이 없거나 비어 있습니다",
	TaskSectionVerification: "검증 명령 섹션이 없거나 비어 있습니다",
	TaskSectionStop:         "멈출 조건 섹션이 없거나 비어 있습니다",
}

type TaskCheckWarning struct {
	Kind    string `json:"kind"`
	Section string `json:"section,omitempty"`
	Message string `json:"message"`
}

// TaskCheck는 지시문에 필수 섹션이 있는지 보고, checkTools이면 허용 도구 밖 검증 명령 경고를 붙인다.
func TaskCheck(prompt string, tools []string, checkTools bool) (warnings []TaskCheckWarning) {
	for _, key := range requiredTaskSections {
		if !taskSectionFilled(prompt, key) {
			warnings = append(warnings, TaskCheckWarning{
				Kind:    "missing",
				Section: key,
				Message: taskSectionMissingMessage[key],
			})
		}
	}
	if checkTools {
		for _, msg := range VerificationWarnings(prompt, tools) {
			warnings = append(warnings, TaskCheckWarning{Kind: "tool", Message: msg})
		}
	}
	return warnings
}

// TaskCheckMissingMessages는 허용 도구 검사 없이 빠진 섹션 경고 문구만 돌려준다(worker start dry-run용).
func TaskCheckMissingMessages(prompt string) []string {
	var out []string
	for _, w := range TaskCheck(prompt, nil, false) {
		out = append(out, w.Message)
	}
	return out
}

var (
	atxHeading  = regexp.MustCompile(`^\s{0,3}(#{1,6})\s+(.+?)\s*#*\s*$`)
	boldHeading = regexp.MustCompile(`^\s*\*\*([^*]+)\*\*\s*:?\s*(.*)$`)
	listItem    = regexp.MustCompile(`^\s*[-*+]\s+(.+)$`)
	labelLine   = regexp.MustCompile(`^\s*([^:#][^:]*?)\s*:\s*(.*)$`)
)

func taskSectionFilled(prompt, want string) bool {
	content := taskSectionBodies(prompt)[want]
	return strings.TrimSpace(content) != ""
}

func taskSectionBodies(prompt string) map[string]string {
	bodies := make(map[string]string)
	var current string
	var buf []string
	fence := ""
	flush := func() {
		if current == "" {
			buf = nil
			return
		}
		text := strings.TrimSpace(strings.Join(buf, "\n"))
		if text != "" {
			if prev, ok := bodies[current]; ok && strings.TrimSpace(prev) != "" {
				// 첫 비어 있지 않은 내용을 유지한다.
			} else {
				bodies[current] = text
			}
		}
		buf = nil
	}
	for _, line := range strings.Split(prompt, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker := trimmed[:3]
			if fence == "" {
				fence = marker
			} else if fence == marker {
				fence = ""
			}
			if current != "" {
				buf = append(buf, line)
			}
			continue
		}
		if fence != "" {
			if current != "" {
				buf = append(buf, line)
			}
			continue
		}
		if key, inline, ok := taskSectionHeader(line); ok {
			flush()
			current = key
			if strings.TrimSpace(inline) != "" {
				buf = append(buf, inline)
			}
			continue
		}
		if current != "" {
			buf = append(buf, line)
		}
	}
	flush()
	return bodies
}

func taskSectionHeader(line string) (key, inline string, ok bool) {
	if m := atxHeading.FindStringSubmatch(line); m != nil {
		if key, ok := taskSectionKey(normalizeTaskSectionTitle(m[2])); ok {
			return key, "", true
		}
		return "", "", false
	}
	if m := boldHeading.FindStringSubmatch(line); m != nil {
		if key, ok := taskSectionKey(normalizeTaskSectionTitle(m[1])); ok {
			return key, m[2], true
		}
	}
	if m := listItem.FindStringSubmatch(line); m != nil {
		if key, inline, ok := taskLabelSection(m[1]); ok {
			return key, inline, true
		}
	}
	if m := labelLine.FindStringSubmatch(line); m != nil {
		if key, ok := taskSectionKey(normalizeTaskSectionTitle(m[1])); ok {
			return key, m[2], true
		}
	}
	return "", "", false
}

func taskLabelSection(text string) (key, inline string, ok bool) {
	text = strings.TrimSpace(text)
	if m := boldHeading.FindStringSubmatch(text); m != nil {
		if key, ok := taskSectionKey(normalizeTaskSectionTitle(m[1])); ok {
			return key, m[2], true
		}
	}
	if i := strings.Index(text, ":"); i >= 0 {
		label := strings.TrimSpace(text[:i])
		rest := strings.TrimSpace(text[i+1:])
		if key, ok := taskSectionKey(normalizeTaskSectionTitle(label)); ok {
			return key, rest, true
		}
	}
	if key, ok := taskSectionKey(normalizeTaskSectionTitle(text)); ok {
		return key, "", true
	}
	return "", "", false
}

func normalizeTaskSectionTitle(title string) string {
	title = strings.TrimSpace(title)
	title = strings.Trim(title, "*_")
	title = strings.TrimSpace(title)
	return strings.ToLower(title)
}

func taskSectionKey(norm string) (string, bool) {
	for key, syns := range taskSectionSynonyms {
		for _, syn := range syns {
			if sectionTitleMatches(norm, syn) {
				return key, true
			}
		}
	}
	return "", false
}

func sectionTitleMatches(norm, syn string) bool {
	syn = strings.ToLower(syn)
	if norm == syn {
		return true
	}
	if strings.HasPrefix(norm, syn+" ") || strings.HasPrefix(norm, syn+"(") || strings.HasPrefix(norm, syn+"（") {
		return true
	}
	if strings.HasSuffix(norm, " "+syn) {
		return true
	}
	return false
}

var taskSectionSynonyms = map[string][]string{
	TaskSectionGoal: {
		"목표", "목적", "goal", "goals",
	},
	TaskSectionScope: {
		"범위", "범위 밖", "비범위", "scope", "out of scope", "non-scope", "non scope",
	},
	TaskSectionAcceptance: {
		"완료 기준", "완료 조건", "done means", "acceptance criteria", "acceptance",
	},
	TaskSectionVerification: {
		"검증", "검증 명령", "검증 방법", "test plan", "verification", "tests",
	},
	TaskSectionStop: {
		"멈출 조건", "중단 조건", "멈추고 물어볼", "stop and ask", "stop conditions", "when to stop", "stop",
	},
}
