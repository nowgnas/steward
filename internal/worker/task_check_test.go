package worker

import (
	"strings"
	"testing"
)

func completeTaskPrompt() string {
	return strings.TrimSpace("# 작업\n\n## 목표\n버그를 고친다\n\n## 범위\n모듈 A만\n범위 밖: 배포\n\n## 완료 기준\n테스트가 통과한다\n\n## 검증 명령\n`go test ./...`\n\n## 멈출 조건\n요구가 모호하면 물어본다")
}

func TestTaskCheckComplete(t *testing.T) {
	w := TaskCheck(completeTaskPrompt(), nil, false)
	if len(w) != 0 {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTaskCheckMissingSections(t *testing.T) {
	prompt := strings.TrimSpace(`
## 목표
작업한다

## 범위
여기만

## 멈출 조건
물어본다
`)
	got := TaskCheck(prompt, nil, false)
	if len(got) != 2 {
		t.Fatalf("warnings=%v want 2", got)
	}
	if got[0].Section != TaskSectionAcceptance || got[1].Section != TaskSectionVerification {
		t.Fatalf("sections=%q %q", got[0].Section, got[1].Section)
	}
}

func TestTaskCheckToolWarnings(t *testing.T) {
	prompt := completeTaskPrompt() + "\n\n추가: `make e2e`"
	got := TaskCheck(prompt, []string{"Bash(go test ./...)"}, true)
	var tools int
	for _, w := range got {
		if w.Kind == "tool" {
			tools++
		}
	}
	if tools != 1 {
		t.Fatalf("tool warnings=%d got=%v", tools, got)
	}
}

func TestTaskCheckSectionLabels(t *testing.T) {
	prompt := strings.TrimSpace("목표: 한 줄 목표\n범위: 안/밖\n완료 기준: 끝났다고 본다\n검증 명령: `gofmt -l .`\n멈추고 물어볼: 모호할 때")
	if w := TaskCheck(prompt, nil, false); len(w) != 0 {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTaskCheckIgnoresFencedHeadings(t *testing.T) {
	prompt := strings.TrimSpace("## 목표\n내용\n\n```\n## 검증 명령\n```\n\n## 범위\nx\n\n## 완료 기준\ny\n\n## 멈출 조건\nz")
	if w := TaskCheck(prompt, nil, false); len(w) != 1 || w[0].Section != TaskSectionVerification {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTaskCheckEmptySection(t *testing.T) {
	prompt := strings.TrimSpace("## 목표\n있음\n\n## 범위\n\n## 완료 기준\n있음\n\n## 검증 명령\n`go vet ./...`\n\n## 멈출 조건\n있음")
	if w := TaskCheck(prompt, nil, false); len(w) != 1 || w[0].Section != TaskSectionScope {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTaskCheckScopeListDoesNotStartGoalSection(t *testing.T) {
	prompt := strings.TrimSpace(`
## 목표
고친다

## 범위
- 목표 외 변경 금지
모듈만

## 완료 기준
끝

## 검증 명령
` + "`go test ./...`" + `

## 멈출 조건
물어본다`)
	if w := TaskCheck(prompt, nil, false); len(w) != 0 {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTaskCheckAcceptanceLabelLikeGoalPhrase(t *testing.T) {
	prompt := strings.TrimSpace(`
## 목표
x

## 범위
y

## 완료 기준
목표 달성: 테스트 통과

## 검증 명령
` + "`go test ./...`" + `

## 멈출 조건
ask`)
	if w := TaskCheck(prompt, nil, false); len(w) != 0 {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTaskCheckNonRequiredHeadingEndsSection(t *testing.T) {
	prompt := strings.TrimSpace(`
## 목표
a

## 범위
b

## 완료 기준
c

## 검증 명령

참고: internal/foo.go

## 멈출 조건
ask`)
	w := TaskCheck(prompt, nil, false)
	if len(w) != 1 || w[0].Section != TaskSectionVerification {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTaskCheckNonRequiredATXEndsSection(t *testing.T) {
	prompt := strings.TrimSpace(`
## 목표
a

## 범위
b

## 완료 기준
c

## 검증 명령

## 참고
internal/foo.go

## 멈출 조건
ask`)
	w := TaskCheck(prompt, nil, false)
	if len(w) != 1 || w[0].Section != TaskSectionVerification {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTaskCheckListSectionHeadersExact(t *testing.T) {
	prompt := strings.TrimSpace("- 목표: 한 줄\n- 범위: 안/밖\n- 완료 기준: 끝\n- 검증 명령: `gofmt -l .`\n- 멈출 조건: 모호할 때")
	if w := TaskCheck(prompt, nil, false); len(w) != 0 {
		t.Fatalf("warnings=%v", w)
	}
}
