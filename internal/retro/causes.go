package retro

import "fmt"

// 원인 후보 id.
const (
	CauseTaskSpec     = "task-spec"
	CauseVerify       = "verify"
	CauseResultLine   = "result-line"
	CauseHookBoundary = "hook-boundary"
	CauseUnattributed = "unattributed"
)

// minEvidence는 한 원인 후보로 귀속할 최소 근거 수다. 한 건만으로는 우연과 구분할 수 없어 귀속하지 않는다.
const minEvidence = 2

// hookSurge는 hook 거부를 "급증"으로 볼 기간 안 건수다.
const hookSurge = 5

// Cause는 원인 후보 하나다. 문구는 고정 문장과 집계 수로만 만든다(slug·경로·원문 없음).
type Cause struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Signals는 이 후보로 귀속한 신호 수다(운영 지표 근거만 있는 후보는 0).
	Signals     int      `json:"signals"`
	Evidence    []string `json:"evidence"`
	Targets     []string `json:"targets"`
	Suggestions []string `json:"suggestions"`
	// Falsification은 이 후보를 기각할 관측 조건이다.
	Falsification string `json:"falsification"`
}

// mapCauses는 집계를 원인 후보에 매핑한다. 각 신호는 많아야 한 후보에 귀속하고, 근거가 모자란 신호는 unattributed로 남긴다.
func mapCauses(s Summary) []Cause {
	causes := []Cause{}
	attributed := 0

	specScope := s.ExplicitByCategory["spec"] + s.ExplicitByCategory["scope"]
	// 같은 (repo, slug)에서 must fix 리뷰 뒤에 재작업으로 돌아간 일이 반복될 때만 관측 후보를 지시문 부족의 근거로 본다
	// (재작업이나 must fix 하나만으로는 원인을 가를 수 없음). 짝지은 must fix 리뷰와 재작업만 이 후보에 귀속한다.
	paired := 0
	if s.ReworkAfterMustFix >= minEvidence {
		paired = s.MustFixBeforeRework + s.ReworkAfterMustFix
	}
	if n := specScope + paired; n >= minEvidence {
		attributed += n
		ev := []string{}
		if specScope > 0 {
			ev = append(ev, fmt.Sprintf("명시 피드백 중 spec·scope 카테고리 %d건", specScope))
		}
		if paired > 0 {
			ev = append(ev, fmt.Sprintf("같은 작업에서 리뷰 필수 수정(must fix) 뒤 검토·완료 상태에서 재작업으로 돌아간 전이 %d건(그 앞의 must fix 리뷰 %d건)", s.ReworkAfterMustFix, s.MustFixBeforeRework))
		}
		causes = append(causes, Cause{
			ID: CauseTaskSpec, Title: "작업지시문(목표·범위·완료 기준·검증 명령) 부족", Signals: n, Evidence: ev,
			Targets: []string{"skills/cos/SKILL.md", "internal/worker/task_check.go"},
			Suggestions: []string{
				"`skills/cos/SKILL.md` 5단계 3번에 지시문 네 칸(목표·범위·완료 기준·검증 명령)과 범위 밖 항목을 채운 짧은 예시를 추가한다",
				"`skills/cos/SKILL.md` 흐름에 워커를 띄우기 전 `steward task check` 경고가 없는지 확인하는 단계를 명시한다",
				"`internal/worker/task_check.go`에 완료 기준이 확인 가능한 문장(명령·파일·기대 결과)인지 보는 점검을 추가할지 검토한다",
				"리뷰에서 must fix가 나온 작업은 재지시 전에 지시문을 먼저 고치도록 `skills/cos/SKILL.md` 실패 대응 절에 적는다",
			},
			Falsification: "`steward task check` 경고 없이 네 칸을 모두 채운 작업에서도 spec·scope 피드백과 must fix 뒤 재작업이 같은 비율로 나오면 지시문 부족이 원인이 아니므로 이 후보를 기각한다.",
		})
	}

	verify := s.ExplicitByCategory["verify"]
	interventions := s.InferredBySource[SourceInterveneFix] + s.InferredBySource[SourceInterveneRun]
	repeated := 0
	if interventions >= minEvidence {
		repeated = interventions
	}
	if n := verify + repeated; n >= minEvidence {
		attributed += n
		ev := []string{}
		if verify > 0 {
			ev = append(ev, fmt.Sprintf("명시 피드백 중 verify 카테고리 %d건", verify))
		}
		if repeated > 0 {
			ev = append(ev, fmt.Sprintf("관리 세션의 수정(fix)·재실행(rerun) 개입 %d건", repeated))
		}
		causes = append(causes, Cause{
			ID: CauseVerify, Title: "검증 명령·워커 허용 도구 기준 부족", Signals: n, Evidence: ev,
			Targets: []string{"skills/cos/SKILL.md", "internal/config/config.go", "internal/worker/start.go"},
			Suggestions: []string{
				"`skills/cos/SKILL.md`의 검증 명령 칸 안내에 워커가 실제로 실행할 수 있는 명령(`worker start --dry-run`의 tools: 줄)만 적도록 기준을 더한다",
				"`internal/worker/start.go`의 기본 허용 도구 목록에 자주 대신 실행한 검증 명령이 빠져 있는지 확인한다",
				"`internal/config/config.go`의 workerAllowedTools 설명과 검증(넓은 항목 경고)이 필요한 검증 명령을 막지 않는지 확인한다",
				"관리 세션이 대신 고친 경우 `steward worker intervene --kind fix`와 함께 지시문의 검증 명령을 고치도록 스킬에 적는다",
			},
			Falsification: "지시문에 검증 명령을 적고 그 명령이 워커 허용 도구에 들어 있는 작업에서도 fix·rerun 개입이 줄지 않으면 검증 기준이 원인이 아니므로 이 후보를 기각한다.",
		})
	}

	if n := s.Operational.RunResultIssues; n >= minEvidence {
		causes = append(causes, Cause{
			ID: CauseResultLine, Title: "워커 결과 줄(STEWARD_RESULT) 안내·파싱", Evidence: []string{fmt.Sprintf("결과 줄이 없거나(missing) 깨진(invalid) 실행 %d건", n)},
			Targets: []string{"internal/worker/result.go"},
			Suggestions: []string{
				"`internal/worker/result.go`의 결과 줄 안내 문구가 출력 마지막 줄에 한 줄 JSON으로 남기라는 점을 분명히 하는지 확인한다",
				"`internal/worker/result.go`의 파싱이 앞뒤 공백·코드 블록 표시 같은 흔한 변형을 invalid로 보는지 테스트로 확인한다",
			},
			Falsification: "안내 문구를 바꾼 뒤에도 같은 CLI에서 missing·invalid가 같은 비율로 나오면 안내가 아니라 CLI 출력(잘림·버퍼링) 문제이므로 이 후보를 기각한다.",
		})
	}

	if n := s.Operational.HookDenied; n >= hookSurge {
		causes = append(causes, Cause{
			ID: CauseHookBoundary, Title: "관리 세션 쓰기 경계(hook) 마찰", Evidence: []string{fmt.Sprintf("hook 거부 %d건(전역 운영 지표, 사유별: %s)", n, reasonList(s.Operational.HookDeniedByReason))},
			Targets: []string{"skills/cos/SKILL.md", "internal/hook/hook.go"},
			Suggestions: []string{
				"`skills/cos/SKILL.md`의 '하지 않는 것'에 관리 세션이 직접 수정하지 않고 워커에 맡기는 기준을 앞쪽에 다시 적는다",
				"`internal/hook/hook.go`의 쓰기 허용 루트(notes/와 allowedWritePaths)가 정상 메모 쓰기를 막고 있지 않은지 확인한다",
			},
			Falsification: "스킬 안내를 보강한 뒤에도 같은 기간 길이에서 hook 거부가 줄지 않고 사유가 write_tool이 아니면 관리 세션의 직접 수정 시도가 원인이 아니므로 이 후보를 기각하고 허용 목록을 점검한다.",
		})
	}

	if rest := s.Total - attributed; rest > 0 {
		causes = append(causes, Cause{
			ID: CauseUnattributed, Title: "귀속 불가(근거 부족)", Signals: rest,
			Evidence: []string{fmt.Sprintf("한 후보로 묶을 근거(%d건 이상)가 없거나 style·other·미지정 카테고리인 신호 %d건", minEvidence, rest)},
			Targets:  []string{},
			Suggestions: []string{
				"재지시·불수용·오작업을 기록할 때 `steward worker feedback`에 `--category`를 지정해 다음 회고에서 원인 후보로 묶이게 한다",
			},
			Falsification: "카테고리가 지정된 신호가 쌓여 한 후보 기준에 모이면 귀속 불가에서 그 후보로 옮긴다.",
		})
	}
	return causes
}

func reasonList(m map[string]int) string {
	return countList(m, nil)
}
