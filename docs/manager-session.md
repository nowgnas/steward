# 관리 세션(cos)

관리 세션은 Claude Code 스킬 `cos`(원본 `skills/cos/SKILL.md`)로 동작합니다. 이 문서는 완료 보고 형식, 인계 메모와 충돌 검사(`handoff check`), 지시문 점검(`task check`), 하네스 지시 점검(`harness check`)을 다룹니다. 관리 세션이 직접 하는 일과 워커에 맡기는 일의 나눔은 [작업 위임 원칙](delegation.md)을, 관리 세션에 거는 hook은 [Claude Code hook 연결](claude-code-hook.md)을 봅니다.

## 스킬 설치

스킬은 `scripts/install.sh`가 `skills/cos/`의 파일을 Claude Code 스킬 폴더 `~/.claude/skills/cos/`에 설치합니다(스킬 이름 `cos`). 본문 `SKILL.md`에는 매번 지키는 흐름·위임·안전·리뷰 게이트·보고 규칙만 두고, 특정 상황의 상세 절차는 같은 폴더의 파일로 나눴습니다. 관리 세션(Claude·Codex 모두)은 본문의 해당 단계가 가리킬 때 그 파일을 같은 폴더에서 읽습니다. 어느 상황에 어느 파일을 읽는지는 `SKILL.md`의 "상황별 절차 파일"과 각 단계에 있습니다.

| 파일 | 내용 |
| --- | --- |
| `handoff.md` | 인계 메모 형식·번호 규칙, 이어받기 주의, 세션 전환 권유 기준 |
| `failure-recovery.md` | CLI 한도·모델 오류, Cursor 워커, 기준 뒤처짐 |
| `worktree-cleanup.md` | `wt clean` 옵션, 커밋 없는 작업 정리, 워커 기록 정리 |
| `worker-launch.md` | 터미널 모드, `worker run` 직접 인자, claude 허용 도구, 쓰기 허용 폴더·git 쓰기 경로, stdin |
| `multi-repo.md` | 등록된 다른 프로젝트 읽기·쓰기, worktree 밖 파일 가져오기 |
| `concurrent-workers.md` | 세부 현황 보기, 오래된 워커 |
| `token-usage.md` | 토큰 절감 규칙, CLI별 차이, 사용량 비교 |

## 완료 보고

관리 세션(cos)의 완료 보고는 매번 같은 칸을 같은 순서로 씁니다: 무엇을·왜, 전과 후(사용자가 보는 동작), 검증(관리 세션이 확인한 것과 워커 주장 구분)과 근거, 사람이 볼 것, 위험도(`steward review risk`가 보여 준 등급 `낮음`·`보통`·`높음`과 이유, `wt clean` 전에 확인). 해당 내용이 없는 칸도 빼지 않고 `없음`으로 적어, 빈 칸과 빠뜨린 칸을 구분합니다. 칸 형식과 쓰는 기준은 `skills/cos/SKILL.md`의 "완료 보고 칸"에 있습니다. 승인 필요·막힘 보고는 지금처럼 짧게 씁니다.

## 인계 메모

관리 세션(cos)은 오래 살려 두지 않습니다. 대화 맥락에만 있던 진행 중 요청·결정·물을 것을 상태 폴더의 인계 메모 `notes/_session/handoff.md` 한 파일(60줄 이내, 최신 한 장만)에 남기고, 새 세션은 시작할 때 `steward status --json`과 이 메모를 읽어 이어받습니다. 워커 상태는 `steward status`가 기준이며, 메모는 보고 직전(메모를 먼저 저장하고 보고)·기록에 남지 않는 결정 직후·0단계에서 메모를 status에 맞게 바로잡을 때·세션 전환 직전에만 갱신합니다. 상태 폴더 하나에 메모를 쓰는 관리 세션은 하나뿐이며, 새 세션이 이어받으면 그 세션이 작성자가 됩니다. `_`로 시작하는 폴더는 slug가 될 수 없어 워커 메모로 묶이지 않습니다.

## 인계 메모 충돌 검사

```sh
steward handoff check          # 충돌이 있으면 종료 코드 5
steward handoff check --json   # version, path, exists, updatedAt, writer, findings[](kind, severity, item, line, message)
```

최신 결정이 범위·완료 기준·다음 할 일을 바꿨는데 예전 계획이 메모의 다른 곳에 남아 있으면 다음 세션이 잘못된 지시를 따를 수 있습니다. 그래서 메모 항목에 번호(`[R1]` 진행 중 요청, `[D1]` 결정, `[Q1]` 물을 것)를 붙이고, 새 결정이 이전 결정을 바꾸면 `대체: D1`을, 요청·질문·할 일에는 따르는 결정을 `근거: D2`로 적습니다(형식은 `skills/cos/handoff.md`의 "형식"). `handoff check`는 메모를 고치지 않고 본문도 출력하지 않은 채(번호·slug·줄 번호로만 가리킴) 아래를 찾습니다.

- **충돌(종료 코드 5, `status` Attention `handoff`)**: 대체된 결정을 근거로 든 요청·질문·할 일·미검증 항목(`superseded_ref`, 대체 사슬의 최신 결정을 알려 줌), 같은 slug가 진행 중 요청에 둘 이상(`duplicate_slug`), 최근 30분 안에 활동한 관리 세션이 둘 이상(`multiple_writers`, 작성자는 하나여야 함)
- **주의(종료 코드 0, `status` Attention 아래 한 줄)**: 머리글의 갱신 시각이 없거나 24시간 넘음(`no_header`·`stale`), 7일 넘은 승인 대기·질문(`old_question`, 다시 묻고 자동으로 재개하지 않음), 진행 중 요청의 slug에 워커 기록이 없거나 이미 완료(`missing_worker`·`done_worker`), 없는 결정 번호를 근거로 듦(`unknown_decision`), 번호 중복(`duplicate_id`), 대체한 이전 결정이 메모에 없음(`supersede_missing`), 메모를 끝까지 읽지 못함(`unreadable`, 뒤 항목은 검사하지 못함), 머리글 `작성:`의 세션이 최근 30분 안에 활동한 관리 세션에 없음(`writer_inactive`, 이어받았으면 `작성:`을 이 세션으로 바꿈)

항목이 따르는 결정은 `근거:` 뒤의 번호만 봅니다(본문에서 이전 결정을 언급하거나 `D2` 같은 다른 표기가 있어도 근거로 보지 않음). 승인 대기·질문의 나이는 `요청일` 뒤 날짜로 판단합니다. 번호가 없는 예전 형식 메모도 그대로 읽습니다(번호가 필요한 검사만 건너뜀). 메모가 없으면 아무것도 지적하지 않고, `status`는 메모가 있을 때만 `handoff` 결과를 담습니다. 심볼릭 링크·1MB 넘는 메모는 읽지 않고 오류로 알립니다.

## 지시문 점검 (task check)

```sh
steward task check <slug>      # 지시문 점검(경고만, 종료 코드 0)
steward task check <slug> --json   # version, slug, path, checkedTools, toolsSkipReason?, warnings[](kind, section?, message)
```

워커에게 줄 지시문 `notes/<slug>/task.md`에 목표·범위·완료 기준·검증·멈출 조건이 있는지, 검증 명령이 워커의 허용 도구에 들어가는지 경고만 표시합니다(막지 않음). 섹션을 읽는 방식과 `toolsSkipReason` 값은 [worker start](workers.md#worker-start-관리-세션의-워커-띄우기)의 "지시문 내용"에 있습니다.

## 하네스 지시 점검 (harness check)

```sh
steward harness check                          # 설치된 스킬·cos.local.md·설정 파일 점검(경고만, 종료 코드 0)
steward harness check --file routing.md --file CLAUDE.md   # 문서를 더 점검(여러 번 줄 수 있음)
steward harness check --json   # version, files[](path, kind, checked, skipped?), findings[](file, line, kind, command?, flag?, key?, message)
```

규칙이 쌓이면서 지시가 이미 없어진 명령·옵션이나 설정 키를 가리키게 되는 것을 찾습니다. 파일은 고치지 않고, 기계로 대조할 수 있는 것만 봅니다.

- **대상:** 설치된 스킬(`STEWARD_SKILL_DIR`, 없으면 `~/.claude/skills/cos`)의 스킬 파일(`SKILL.md`와 상황별 절차 파일 `handoff.md`·`failure-recovery.md`·`worktree-cleanup.md`·`worker-launch.md`·`multi-repo.md`·`concurrent-workers.md`·`token-usage.md`. 백업 `<파일>.bak.<시각>`은 보지 않음), 설정 폴더의 `cos.local.md`, 설정 파일(`STEWARD_CONFIG` 등 설정과 같은 경로), `--file`로 준 Markdown 문서입니다. 기본 대상이 없으면 `건너뜀`으로 보이고, `--file`로 준 파일을 읽지 못하면 실행 오류(1)입니다.
- **없는 명령·플래그(`unknown_command`·`unknown_flag`):** 백틱 구간과 코드 블록 안에서 명령 자리(조각의 처음, `|`·`&&`·`;` 같은 셸 구분자나 `$` 프롬프트·환경 변수 대입 뒤)에 오는 `steward`만 명령으로 읽습니다. `steward worker add|update`처럼 `|`로 묶은 하위 명령은 하나씩 보고, `<slug>`·`[--json]` 같은 자리 표시와 대괄호는 걷어 내고 봅니다. `steward git` 뒤 인자는 git에 넘어가므로 보지 않습니다. 일반 글 속 steward, 표 예시 값은 보지 않습니다.
- **설정에 없는 키(`unknown_config_ref`):** 문서의 "설정 `키`"·"설정의 `키`"에서 첫 이름(`workerAllowedTools.claude`면 `workerAllowedTools`)이 설정에 없으면 알립니다. "전역 설정의 `core.excludesFile`"처럼 앞에 다른 설정을 뜻하는 말(전역·저장소·git·에이전트 등)이 오면 보지 않습니다.
- **설정 파일의 모르는 키(`unknown_config_key`):** 설정 파일의 최상위 키 중 steward가 모르는 것을 줄 번호와 함께 알립니다(설정 로드는 이런 키를 오류로 거부합니다). JSON 객체가 아니면 `invalid_config`입니다.
- 날짜가 붙은 옛 이력이나 규칙끼리의 뜻 충돌처럼 판단이 필요한 것은 보지 않습니다.
- 명령 표는 `cmd/steward/harness_cmd.go`에 있고, 실제 명령의 플래그 정의와 다르면 테스트가 실패합니다. 저장소의 `skills/cos/*.md`·`routing.md`·`README.md`가 경고 없이 통과하는지, 기본 점검 목록이 `skills/cos/`의 파일과 같은지도 테스트로 확인합니다.
