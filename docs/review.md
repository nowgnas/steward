# 리뷰 게이트

구현 모델과 다른 계열·동급 이상의 모델이 리뷰했는지 확인하는 리뷰 게이트(`review record|check|dismiss`), 리뷰 결과 정리(`review format`), 변경 위험도(`review risk`)를 다룹니다. 게이트가 `status`의 Attention과 `worker update --status done`에 어떻게 반영되는지는 [리뷰 게이트 Attention](status.md#리뷰-게이트-attention)을 봅니다.

## 명령

```sh
steward review record --slug fix-login --cli claude --model opus      # 구현 모델 기록(alias → claude-opus-5-5)
steward review check --slug fix-login --cli codex --model gpt-6.1-sol # 리뷰 모델 확인
# 리뷰 게이트: 통과 (fix-login)   ← 다른 계열(openai)·동급(3)이라 종료 코드 0
# 같은 계열·낮은 등급이면 불통과(5), 등급표에 없는 모델(예: agy-pro)이면 판단 불가(4)
steward review record --slug fix-login --cli codex --model gpt-6.1-sol  # 구현이 폴백하면 누적
# 이후 check는 anthropic·openai 모두와 다른 계열이어야 통과(기본 등급표로는 없음 → modelGrades로 추가)
cat review.md | steward review format                               # 꼭 고칠 것 / 개선할 것으로 정리
cat review.md | steward review format --slug fix-login             # 정리 결과를 notes/fix-login-review.md에도 저장
steward review dismiss --slug fix-login --reason "사용자가 직접 리뷰하기로 함"  # 불통과 판정을 재리뷰하지 않기로 기록
steward review risk fix-login [--json]                              # 변경 위험도(낮음·보통·높음)와 근거
```

## 판정 규칙

- **통과 조건:** 리뷰 모델이 기록된 **모든** 구현 모델과 다른 계열(`vendor`)이고, 구현 모델 중 가장 높은 등급(`tier`) 이상일 때만 통과합니다.
- **불통과:** 같은 계열이거나 등급이 낮으면 종료 코드 5입니다. 이런 확실한 위반이 있으면 등급표에 없는 모델이 섞여 있어도 5입니다.
- **판단 불가:** 위반은 없지만 리뷰 모델이나 구현 모델이 등급표에 없으면 종료 코드 4입니다.
- **dismiss:** 마지막 판정이 불통과·판단 불가이고 아직 열려 있을 때만 쓸 수 있습니다(이미 dismiss했거나 done·삭제로 닫힌 판정은 실행 오류 1, 처음 사유가 바뀌지 않음). 기록에 실패하면 실행 오류(1)이고 판정은 열린 채입니다. dismiss는 사람이 재리뷰하지 않기로 정한 것을 사유(100자 이하, 경로·비밀은 넣지 마세요)와 함께 `review_dismissed` 이벤트로 남깁니다. 판정을 통과로 바꾸지 않습니다. `status` Attention에서는 빠지고 `--json`의 `reviewGates`에 `dismissed`로 남습니다.
- **기록:** 기록할 때 alias를 정식 이름으로 바꿉니다. 같은 CLI·모델은 한 번만 남습니다. `--new`는 이전 기록을 보관(`archived`)하고 새로 시작합니다. 같은 slug를 다른 작업에 다시 쓸 때 씁니다. 기록이 없는 slug를 `check`하면 실행 오류(1)입니다.
- **기본 등급표(초안):**

  | 모델 | 계열 | 등급 |
  | --- | --- | --- |
  | `claude-opus-5-5` | anthropic | 3 |
  | `gpt-6.2-sol` | openai | 3 |
  | `gpt-6.1-sol` | openai | 3 |
  | `gpt-6-sol` | openai | 3 |
  | `claude-sonnet-5-5` | anthropic | 2 |
  | `claude-haiku-5-5` | anthropic | 1 |

  `gpt-6.1-sol`은 route의 codex 기본 모델입니다. `gpt-6-sol`(ChatGPT 계정 codex에서 미지원)은 이전 기본값이라 기존 기록을 판단할 수 있게 남겼습니다.
  agy는 실제 모델명이 정해지지 않아(`agy-run`은 실행 래퍼 이름) 넣지 않았습니다. 설정 `modelGrades`로 추가하세요.
- **모델 변형:** 등급표에 그대로 없으면 `[...]` 매개변수와 뒤의 추론 강도·속도 표시(`-low`·`-medium`·`-high`·`-xhigh`·`-max`·`-minimal`·`-none`·`-fast`·`-thinking`)를 떼어 가며 다시 찾습니다. Cursor의 `claude-opus-5-5-high-fast`는 `claude-opus-5-5`, `gpt-6.2-sol-xhigh`는 `gpt-6.2-sol`로 판단합니다. `auto`처럼 계열을 알 수 없는 이름은 판단 불가(4)입니다.
## review format과 review risk

- **`review format`:** stdin이나 `--file`로 받은 리뷰 결과를 정리합니다. 입력은 `## 꼭 고칠 것`·`## 개선할 것` 표제어(단계 무관)가 있는 Markdown이거나, `{"mustFix": [...], "improve": [...]}` JSON입니다. 다른 표제어 아래 내용과 "없음" 항목은 버리고, 출력을 다시 넣어도 결과는 같습니다. 모델을 호출하지 않습니다. `--slug <slug>`를 주면 같은 결과를 상태 폴더 `notes/<slug>-review.md`에 덮어써 저장하고 `review_saved` 이벤트를 남깁니다. 새 관리 세션이 이 파일로 리뷰 결과를 이어받습니다. `--slug`가 있으면 출력과 메모 끝에 `## 변경 위험도` 한 줄(아래 `review risk` 요약, 계산하지 못하면 "확인 못 함: 이유")을 붙이고 `--json`에는 `risk`(또는 `riskError`)를 넣습니다(이 출력을 다시 넣으면 두 필드는 무시). 위험도 계산 실패는 저장을 막지 않습니다.
- **`review risk <slug>`:** slug의 steward worktree 기록(`wt create`)을 찾아 기록된 기준 커밋 대비 변경(커밋·미커밋·미추적, worker run 근거 대조와 같은 읽기 방식)을 규칙으로 점수화합니다. `--slug <slug>`로 줘도 됩니다. 같은 slug의 기록이 여럿이면 워커 기록(`worker add`)의 worktree 경로로 고르고, 그래도 하나로 정해지지 않으면 "같은 slug의 worktree 기록이 여러 개"라는 실행 오류입니다. 서브모듈(gitlink) 포인터 변경(기준 커밋 대비 HEAD·index·작업 트리 중 하나라도, 서브모듈 안에서 git을 실행하지 않음)은 의존성 파일로 셉니다. 변경을 읽기 전에 worktree가 기록된 메인 저장소의 linked worktree인지 확인합니다(`worker start`의 git 쓰기 경로 검사와 같음: 공통 디렉터리가 `<RepoRoot>/.git`, gitdir이 그 아래 `worktrees/<이름>`, gitdir의 `commondir`·`gitdir` 파일이 같은 저장소·이 worktree를 가리킴). 워커가 `.git` 파일을 다른 저장소·다른 worktree로 바꿔 변경 목록을 비우지 못하게 하려는 것으로, 맞지 않거나 기록에 메인 저장소 경로가 없으면 위험도를 내지 않습니다(`review risk` 실행 오류, `review format`은 "확인 못 함", `status`는 `risk unknown`). 모델을 호출하지 않고, 파일 내용은 보거나 남기지 않으며(경로·줄 수만), 상태 폴더·저장소에 아무것도 쓰지 않습니다. 등급과 상관없이 종료 코드는 0이고(표시만, 자동 머지·차단 없음), 기록이 없거나 변경을 읽지 못하면 실행 오류(1)입니다.

  | 규칙 (`rule`) | 점수 |
  | --- | --- |
  | 민감 경로: 인증(`sensitive_auth`: auth·login·session·oauth·token·password 등), 결제(`sensitive_payment`: payment·billing·invoice·checkout 등), hook(`sensitive_hook`: hook·husky·.pre-commit-config.yaml·에이전트 설정 `.claude/**`·`.codex/**`·`.gemini/**`·`.cursor/**`(하위 폴더 포함)·`.mcp.json` 등), 보안 경계(`sensitive_security`: permission·secret·crypto·sandbox·`.env`·`*.pem`·`CLAUDE.md`·`AGENTS.md`·`GEMINI.md`·`.gitattributes`·`.gitconfig` 등), CI·인프라(`sensitive_ci`: `.github/**`(하위 폴더 포함)·`.gitlab-ci.yml`·Dockerfile·`compose.yaml`·`docker-compose*.yml`·`*.tf` 등), 의존성 파일(`sensitive_deps`: go.mod·go.sum·package.json·`bun.lock` 등 lock 파일·`.gitmodules`·서브모듈 포인터 변경 등), 마이그레이션(`sensitive_migration`), 설정 `reviewSensitivePathsByRepo`(`sensitive_repo_config`) | 분류마다 +5 |
  | 테스트가 아닌 코드 파일이 바뀌었는데 테스트 파일 변경이 없음(`no_test_changes`. 줄을 추가한 텍스트 테스트 파일만 테스트 변경으로 셈: 삭제만 한 테스트, 이진·줄 수를 세지 못한 파일, 줄 변경 없는 파일, 코드 확장자도 테스트 파일 이름 규칙도 아닌 `testdata/`·fixture 데이터 파일은 세지 않음) | +2 |
  | 변경 줄 수(추가+삭제, `size_lines`) 200·500·1000 이상 | +1·+2·+3 |
  | 변경 파일 수(`size_files`) 10·20 이상 | +1·+2 |

  합계 5 이상 높음(`high`), 2 이상 보통(`medium`), 그 아래 낮음(`low`). 인증·결제 등 단어는 폴더·파일 이름을 구분자와 camelCase로 나눈 단어와 정확히 맞을 때만 봅니다(`tokenizer`는 아님). 이진 파일과 크기 상한으로 세지 않은 미추적 파일은 줄 수에 넣지 않습니다. `--json`은 `version`, `slug`, `level`, `score`, `reasons[]`(`rule`·`points`·`count`·`paths` 최대 10개·`patterns`), `files`, `additions`, `deletions`, `lines`, `binaryFiles`, `codeFiles`, `testFiles`, `testsChanged`, `focus[]`(아래 리뷰 관점, 없으면 빠짐)입니다.

  **리뷰 관점:** 감지된 규칙에 맞춰 리뷰어가 특히 볼 관점을 `리뷰 관점:` 한 줄로 함께 보여 줍니다(`--json`은 `focus[]`: `key`·`label`·`rules`, 관점이 없으면 빠짐). 인증·결제·보안 경계·hook은 **보안**(`security`), 마이그레이션·의존성 파일·CI·인프라는 **설계와 호환성**(`design`), 테스트 변경 없음은 **테스트**(`tests`)이고, 같은 관점은 한 번만 나옵니다. 규모 규칙과 `reviewSensitivePathsByRepo`에는 관점이 붙지 않습니다. 점수·등급·리뷰 게이트와는 무관한 안내입니다. 교차 리뷰를 맡길 때는 지시문에 기본 점검(스펙 대비 의도 일치, 불필요한 변경, 설계 위반)과 이 관점을 한 줄로 넣습니다.
