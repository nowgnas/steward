# 작업 유형 × CLI 배정표

`steward` 세션이 워커를 띄울 때 어떤 CLI·모델을 쓸지 정하는 기준입니다.
`steward route --task`는 아래 표대로 **정적으로** 추천하고, `--live`를 붙이면 쿨다운 중인 CLI를 건너뜁니다(아래 [쿨다운과 `--live`](#쿨다운과---live)).

## 배정표

표는 `steward route --table --markdown` 출력과 같아야 합니다(`internal/route` 테스트가 확인합니다).
배정을 바꿀 때는 `internal/route/route.go`를 고친 뒤 아래 표를 그 출력으로 바꿉니다.

<!-- route-table:begin -->
| 작업 (`--task`) | 설명 | 조건 | 기본 CLI | 기본 모델 | 폴백 순서 |
| --- | --- | --- | --- | --- | --- |
| `fix` 단순 수정 | 작은 버그 수정·설정 변경 | - | `codex` | `gpt-6.1-sol` | `claude` (`claude-opus-5-5`) |
| `impl` 구현 | 기능 구현·리팩토링 | - | `claude` | `claude-opus-5-5` | `codex` (`gpt-6.1-sol`) |
| `design` 설계 | 설계안·스펙·설계 문서 작성 | - | `claude` | `claude-opus-5-5` | `codex` (`gpt-6.1-sol`) |
| `review` 리뷰 | 구현과 다른 계열의 동급 이상 모델 | 구현 claude 또는 미지정 | `codex` | `gpt-6.1-sol` | `agy` (`agy-run`) |
| `review` 리뷰 | 구현과 다른 계열의 동급 이상 모델 | 구현 codex (`--impl codex`) | `claude` | `claude-opus-5-5` | `agy` (`agy-run`) |
| `review` 리뷰 | 구현과 다른 계열의 동급 이상 모델 | 구현 agy (`--impl agy`) | `claude` | `claude-opus-5-5` | `codex` (`gpt-6.1-sol`) |
| `read` 대용량 읽기·조사 | 큰 코드베이스·문서 읽기와 조사 | - | `agy` | `agy-run` | `claude` (`claude-opus-5-5`) → `codex` (`gpt-6.1-sol`) |
| `docs` 문서 작성 | 저장소 문서·README·가이드 작성·수정 | - | `claude` | `claude-opus-5-5` | `codex` (`gpt-6.1-sol`) |
| `general` 일반 작업 | 설계·구현·문서·조사가 아닌 정리·설정 점검·잡무 | - | `codex` | `gpt-6.1-sol` | `claude` (`claude-opus-5-5`) |
<!-- route-table:end -->

## 원칙

- **모든 작업은 워커에 맡깁니다.** 설계·구현뿐 아니라 문서 작성(`docs`)·조사(`read`)·정리나 설정 점검 같은 일반 작업(`general`)도 관리 세션이 직접 하지 않고 표대로 워커를 띄웁니다. 관리 세션은 지시·판단·리뷰·머지 판단만 합니다.
- `docs`는 긴 한국어 산문의 문체·구성이 중요해 글쓰기에 강한 `claude`를, `general`은 짧은 잡무라 `fix`처럼 `codex`를 기본으로 둡니다.
- **리뷰는 구현과 다른 계열**에 맡깁니다. 구현이 폴백(Codex)으로 끝났다면 `steward route --task review --impl codex`로 물어봅니다. `--impl`은 `review`에서만 쓰며, 다른 작업에 주면 사용법 오류(종료 코드 2)입니다. 고른 리뷰 모델이 실제로 다른 계열·동급 이상인지는 `steward review check`가 등급표로 확인합니다([리뷰 게이트](docs/review.md)).
- 모델 기본값은 위 표(코드에서 생성)를 따릅니다. 표의 모델 이름은 예시 기본값이며, 설정 `models`(route 추천 모델)와 `modelGrades`(리뷰 등급표)로 바꿀 수 있습니다. 상위 티어 모델은 사용자가 요청할 때만 씁니다.
- 기본 CLI가 한도에 걸렸거나 실패하면 폴백 순서대로 바꿉니다. `--live`가 쿨다운 기록을 보고 이 선택을 대신합니다.
- **Cursor(`cursor`)는 표에 없습니다.** 모델마다 계열이 달라 CLI 단위 추천이 맞지 않으므로, 표의 CLI가 모두 쿨다운이거나 특정 모델(Gemini·Grok 등)이 필요할 때 명시적으로 고릅니다. 고른 모델의 계열은 `steward review check`가 모델 이름으로 판단합니다.

## 사용 예

```sh
steward route --task impl
# 작업: impl (구현)
# 추천: claude (claude-opus-5-5)
# 폴백: 1. codex (gpt-6.1-sol)

steward route --task impl --json
# {"task":"impl","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6.1-sol"}]}

steward route --task review --impl codex --json   # 구현이 codex였으면 리뷰는 claude
steward route --table                             # 전체 배정표
steward route --table --markdown                  # 이 문서와 같은 표

# --reset 날짜는 자리표시자입니다. 그대로 실행하지 말고 CLI가 알려 준 앞으로의 리셋 시각으로 바꾸세요(아래 설명 참고)
steward route report --cli claude --status limited --reset 2027-06-30T14:10:00+09:00
# claude 쿨다운 기록: 2027-06-30 14:10 KST까지
steward route --task impl --live                  # 쿨다운 중인 CLI를 건너뜀
# 작업: impl (구현)
# 추천: codex (gpt-6.1-sol, 모델 출처 default)
# 이유: claude 쿨다운(리셋 2027-06-30 14:10 KST)
# 폴백: 없음
steward route report --cli claude --status ok     # 쿨다운 해제
```

예시의 `--reset` 시각(2027-06-30)은 자리표시자입니다. 실제로는 CLI가 알려 준 **앞으로의** 리셋 시각을 넣으세요. 이미 지난 시각을 주면 그 시각이 아니라 기본 쿨다운(30분)이 적용되어 출력이 위와 다릅니다.

## 쿨다운과 `--live`

한도 기록은 상태 폴더의 `limits.json`에 남습니다. 이 파일은 `steward` 명령만 씁니다(잠금 + 원자적 쓰기).
헤드리스 워커를 `steward worker run`으로 실행하면 한도 오류를 자동으로 기록하고, 성공하면 쿨다운을 풉니다([worker run](docs/workers.md#worker-run)). 대화형 실행이나 자동 감지가 틀린 경우는 `route report`로 직접 기록하거나 고칩니다.

- `route report --status limited`: 그 CLI를 `--reset` 시각까지 쿨다운합니다. `--reset`이 없거나 해석할 수 없거나 이미 지났으면 기본 쿨다운(설정 `cooldownMinutes`, 기본 30분)을 적용합니다. 이미 쿨다운 중이면 더 늦은 시각을 남깁니다.
- `route report --status ok`: 그 CLI의 쿨다운을 풉니다.
- 리셋 시각이 지난 기록은 자동으로 효력을 잃고, 다음 기록 때 파일에서 지워집니다.
- `--live`는 표의 후보(기본 → 폴백 순) 중 쿨다운이 아닌 첫 CLI를 고릅니다. 모든 후보가 쿨다운이면 가장 빨리 풀리는 시각을 알려 주고 **종료 코드 3**으로 끝납니다.
- 시각은 UTC로 저장하고 KST로 보여 줍니다.
- 설정 `models`(예: `{"codex": "gpt-x"}`)로 `--live`가 추천하는 CLI별 모델을 덮어쓸 수 있습니다. 출력의 `modelSource`가 `default`/`config`로 출처를 알려 줍니다.

`--live --json` 출력 예:

```json
{"version":1,"task":"impl","cli":"codex","model":"gpt-6.1-sol","modelSource":"default","reason":"claude 쿨다운(리셋 2027-06-30 14:10 KST)","reasonCode":"cooldown","fallback":[],"skipped":[{"cli":"claude","until":"2027-06-30T05:10:00Z"}]}
```

`reasonCode`는 `primary`(기본 추천), `cooldown`(앞 후보가 쿨다운이라 폴백), `all_cooldown`(모든 후보 쿨다운) 중 하나입니다.
`all_cooldown`이면 종료 코드 3으로 끝나고, `cli`·`model`·`modelSource`는 빠지며 `availableAt`에 가장 빠른 해제 시각이 들어갑니다.

```json
{"version":1,"task":"impl","reason":"모든 후보 쿨다운: claude 쿨다운(리셋 2027-06-30 14:10 KST), codex 쿨다운(리셋 2027-06-30 14:30 KST). 가장 빠른 해제 2027-06-30 14:10 KST","reasonCode":"all_cooldown","fallback":[],"skipped":[{"cli":"claude","until":"2027-06-30T05:10:00Z"},{"cli":"codex","until":"2027-06-30T05:30:00Z"}],"availableAt":"2027-06-30T05:10:00Z"}
```

`limits.json`이 손상되면(JSON 오류·`version` 없음) `--live`는 파일을 건드리지 않고 오류(종료 코드 1)만 냅니다. 다음 `route report`가 그 파일을 `limits.json.corrupt-<UTC시각>`으로 옮기고 한 번 오류를 낸 뒤, 다시 실행하면 빈 기록에서 시작합니다. 다른 상태 파일도 같습니다. 읽기 명령(`route --live`, `wt list`, `wt clean --dry-run`)은 옮기지 않고, 쓰기 명령(`route report`, `wt create`, `wt clean --apply`)만 옮깁니다.
