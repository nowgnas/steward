# 워커 토큰 사용 줄이기

관리 세션(COS)이 워커 CLI에 일을 맡길 때 반복되는 컨텍스트와 불필요한 왕복을 줄이는 규칙입니다. 목표는 비용 절감이고, 품질·검증 기준은 그대로 둡니다.

이 파일은 COS 스킬과 함께 설치됩니다(`scripts/install.sh`가 `skills/cos/`의 파일을 스킬 폴더로 복사, 기본 `~/.claude/skills/cos/token-usage.md`). 원본은 steward 저장소의 `skills/cos/token-usage.md`입니다.

- 테스트·리뷰·수용 기준을 줄여서 토큰을 아끼지 않습니다. 리뷰에서 실제 결함이 나오므로 리뷰 횟수를 일률적으로 줄이지 않습니다.
- 모델이나 effort를 자동으로 낮추지 않습니다. 고르는 기준만 정합니다.
- CLI의 프롬프트 캐시 수명·가격은 steward가 제어하지 않습니다. 한 CLI의 수치나 명령을 다른 CLI에 적용하지 않습니다.
- 사용량을 관측하지 못한 항목은 절감했다고 말하지 않습니다.

## 공통 원칙 (모든 CLI)

### 1. 지시문은 네 칸으로

`notes/<slug>/task.md`에 쓰는 지시문은 아래 네 칸이 중심입니다.

```
# <작업 제목>
목표: <한두 줄>
범위: <할 일> / 범위 밖: <하지 않을 일>
완료 기준: <확인할 수 있는 조건>
검증: <실행할 명령>
참고: <읽을 파일·문서 경로, 이슈 번호>
```

- 저장소에서 확인할 수 있는 정보(폴더 구조, 빌드 방법, 코딩 규칙, 저장소 지침 내용)는 지시문에 옮기지 않습니다. 필요한 파일 경로만 `참고:`에 적습니다.
- 관련 파일·함수·이슈를 알고 있으면 경로로 적어 워커가 찾느라 쓰는 탐색을 줄입니다.
- 검증 명령은 스펙 단계에서 정해 적습니다. 워커 환경에서 될지 모르면 먼저 `steward worker doctor`로 확인합니다.
- 재작업을 맡길 때는 `steward review format` 결과의 **꼭 고칠 것**과 실패한 검증 출력의 필요한 부분만 넘깁니다. 리뷰 원문·전체 로그·이전 지시문을 다시 붙이지 않습니다.

### 2. 구현 전에 입력·범위를 확정하고, 재작업 원인을 남긴다

왕복을 줄이는 가장 큰 방법은 모호한 지시로 시작하지 않는 것입니다. 범위·완료 기준이 모호하면 워커를 띄우기 전에 사용자에게 묻습니다(COS 흐름 2단계).

재작업이 생기면 원인을 남겨 다음 비교에 씁니다. 리뷰 결과는 `review format --slug`로 `notes/<slug>-review.md`에, 관리 세션이 대신 한 일은 `steward worker intervene`으로 남깁니다. `steward report`가 이 기록으로 실행·재작업 횟수를 셉니다.

### 3. 모델과 effort는 기본값으로 시작

- `steward route` 추천 모델과 CLI의 기본 effort로 시작합니다.
- **effort를 높이는 것**은 이럴 때만입니다: 같은 작업이 기본 설정에서 한 번 실패했고 원인이 난이도로 보일 때, 스펙상 설계 판단이 큰 작업일 때, 사용자가 요청할 때.
- **모델**은 route 추천 모델과 폴백 안에서만 바꿉니다(쿨다운·모델 오류 때). 그보다 높은 등급의 모델(상위 티어)은 실패했더라도 사용자가 요청할 때만 씁니다. 실패했다고 상위 티어로 올리지 않습니다.
- 고른 이유를 스펙 메모(`notes/<slug>-spec.md`)에 한 줄 남깁니다.

**지금 effort를 바꾸는 방법(제약):** `worker start`는 조립 명령이 고정이라 effort를 넘기지 않습니다. `worker start`에서 effort를 지정하는 기능은 아직 없고, 필요하면 별도 이슈로 다룹니다.

- **claude·agy**: `worker run`으로 직접 조립할 때만 `--effort`를 넘길 수 있습니다. 관리 세션의 hook은 줄바꿈이 든 명령을 막으므로 이 경로로는 **한 줄 지시문만** 넘길 수 있습니다. 여러 줄 지시문(`notes/<slug>/task.md`)이 필요한 작업은 effort를 올리지 말고 사용자에게 알립니다. 한 줄 지시문으로 충분한 claude 작업이면 `worker start`가 해 주던 것을 직접 챙깁니다.

  ```sh
  steward worker start <slug> --prompt-file <slug>/task.md --dry-run   # tools: 줄의 허용 목록 확인
  steward worker update <slug> --session <UUID>                         # 이전 실행 경로를 모은 뒤, 실행 전에 세션을 slug에 연결
  steward worker run --cli claude --dir <worktree> --writable-dirs -- \
    claude -p '<한 줄 지시문>' --model <모델> --effort <값> --session-id <UUID> \
    --permission-mode acceptEdits --allowedTools "<dry-run의 tools: 목록>"
  ```

  - 위 예시는 읽기 쉽게 줄을 나눴지만 관리 세션에서는 한 줄로 실행합니다(hook이 줄바꿈을 막음).
  - `worker run`은 워커가 끝날 때까지 기다리고 워커 출력을 그대로 내보냅니다. Bash **백그라운드 실행(`run_in_background`)**으로 띄우고, 끝난 뒤 필요한 부분만 봅니다. 포그라운드로 돌리면 관리 세션이 묶이고, 어느 쪽이든 워커 출력이 관리 세션으로 돌아와 그만큼 관리 세션 토큰을 씁니다(`worker start`는 `logs/<slug>.log`로 보냄). 이 비용도 effort를 올릴지 정할 때 따집니다.
  - 지시문은 작은따옴표로 감쌉니다(큰따옴표 안의 `$`·백틱은 셸이 풀어 실행할 수 있음). 지시문에 작은따옴표가 들어가야 하면 이 경로를 쓰지 않습니다.
  - `worker update --session`은 이전 세션 기록을 덮으므로, 이전 실행의 `transcriptPath`를 usage 파일에 먼저 모은 뒤 합니다. `worker run`이 검증에서 거부돼 실행되지 않았으면 `worker update --session`으로 기록을 바로잡습니다.
  - `--writable-dirs`는 설정 `workerWritableDirs`가 필요한 작업일 때만 붙입니다(claude에 `--add-dir`를 직접 넘길 수 없음).
  - `--session-id`만으로는 `status`가 그 세션을 slug에 연결하지 못하므로 `worker update --session`을 함께 합니다.
  - 결과 줄 안내가 붙지 않아 실행 결과는 `run_result`로 판정되지 않습니다. worktree 변경과 검증으로 직접 확인합니다.
  - agy는 `worker start`가 띄우지 못하므로 원래 `worker run`으로 띄우며, `--effort`만 더합니다.
- **codex**: 추론 effort는 codex 설정 파일(기본 `~/.codex/config.toml`, 항목 이름은 codex 문서 확인)에서만 정할 수 있고, `worker run`은 `-c/--config`를 거부합니다. 사람이 바꿔야 하며, 그 설정은 그 사용자의 **모든 codex 세션**(다른 워커·대화형 포함)에 적용됩니다. 바꿀 때는 바꾼 값과 시각을 스펙 메모에 남기고, 작업이 끝나면 되돌리도록 사람에게 요청합니다. 비교 구간 중에 바꿨다면 그 구간의 codex 작업은 effort가 섞였다고 적습니다.
- **cursor**: effort가 들어간 모델 id(예: `-high` 접미사)를 `worker update <slug> --model`로 고릅니다.

### 4. 저장소 지침은 짧게, 상세는 따로

`CLAUDE.md`·`AGENTS.md` 같은 저장소 지침은 워커가 실행할 때마다 읽습니다. 매번 필요한 규칙(빌드·테스트 명령, 꼭 지킬 금지 사항)만 두고, 상세한 결정·용어·예외는 `docs/` 같은 별도 문서에 둔 뒤 지침에서 경로로 안내합니다. 상세 문서를 지침에 통째로 포함(import)하지 않습니다.

steward는 사용자의 저장소 지침을 대신 고치지 않습니다. 줄일 곳이 보이면 사용자에게 제안하고, 승인되면 워커 작업으로 맡깁니다.

### 5. 세션은 작업 단위로 끝낸다

- 새 작업은 새 워커 세션으로 시작합니다. 끝난 작업의 세션을 다른 작업에 이어 쓰지 않습니다.
- 같은 작업의 재작업만 이전 세션을 이어 쓸 수 있습니다. 그때도 대화가 길어졌으면 새 세션에 꼭 고칠 것만 넘기는 편이 쌉니다.
- 관리 세션은 인계 메모로 교체합니다(COS 스킬 "인계 메모"). `steward status`의 Sessions에서 context 사용률을 보고 판단합니다.
- 세션을 비우거나 요약하는 방법은 CLI마다 다릅니다(아래 "CLI별 차이").

### 6. 추가 도구는 필요할 때만

MCP 서버·플러그인 같은 도구 정의는 요청마다 컨텍스트에 들어갑니다. 워커 작업에 필요하지 않은 도구를 워커에 더 붙이지 않습니다(`worker run`은 `--mcp-config`·`--plugin-dir`를 이미 거부합니다). steward는 사용자 전역 도구 설정을 바꾸지 않습니다. 줄이고 싶으면 사람이 CLI 설정에서 고칩니다.

## CLI별 차이

아래 값은 CLI가 바뀌면 달라질 수 있습니다. 확실하지 않은 칸은 "CLI 문서 확인"으로 두었습니다.

| | claude | codex | cursor | agy |
| --- | --- | --- | --- | --- |
| effort 지정 | `worker run`의 `--effort`만(`worker start`는 넘기지 않음) | codex 설정에서만. `worker run`이 `-c/--config`를 거부하므로 사람이 설정에 둠 | 모델 id(예: `-high` 접미사) | `worker run`의 `--effort`만(`worker start`는 띄우지 못함) |
| 헤드리스 세션 | `claude -p`는 `--resume`·`--continue` 없이 실행마다 새 세션 | `codex exec`는 `resume` 없이 실행마다 새 세션 | CLI 문서 확인 | CLI 문서 확인 |
| 대화형 세션 정리 | `/clear`, `/compact` | CLI 문서 확인 | CLI 문서 확인 | CLI 문서 확인 |
| 프롬프트 캐시 | 캐시 수명·쓰기/읽기 단가는 Claude 문서 기준. 다른 CLI에 적용하지 않습니다 | 캐시된 입력 토큰은 기록으로만 봅니다. 수명·단가는 OpenAI 문서 기준 | 모름 | 모름 |
| steward가 읽는 사용량 | 세션 기록(JSONL)의 메시지별 `usage` | 세션 기록(rollout)의 `token_count` | 읽지 않음 | 읽지 않음 |

Claude Code의 캐시 수명·비용 배율·명령(`/clear`·`/compact`)을 근거로 codex·cursor·agy의 사용법을 정하지 않습니다.

## 사용량 비교 방법

### 무엇을 비교하나

- 단위는 작업(slug) 하나입니다. 규칙을 적용하기 전과 후의 비슷한 작업, 또는 `bench/`의 같은 과제를 두 구성으로 돌려 비교합니다.
- 실행 횟수와 품질 지표를 토큰과 함께 봅니다. 토큰이 줄었어도 품질 지표가 나빠졌으면 절감으로 보지 않습니다.

| 항목 | 얻는 곳 |
| --- | --- |
| 실행 횟수, 실패, 재작업, 리뷰 수, 관리 세션 개입, 실행 결과(`done`·`partial`·`missing` 등) | `steward report --json --from <시작> --to <끝>`의 `tasks[]`(아래 "기간") |
| 품질 | 검증 결과, 리뷰의 꼭 고칠 것 수(`notes/<slug>-review.md`), 수용 기준 충족 |
| CLI·모델·effort | 워커 기록(`steward worker list`), 스펙 메모 |
| 토큰 | 아래 CLI별 방법. 못 얻으면 "관측 불가"로 적습니다 |

### 기간

`steward report`는 기간을 주지 않으면 최근 7일만 봅니다. 비교할 때는 규칙 적용 전·후 구간을 각각 지정합니다. 과거의 "전" 구간은 `--from`·`--to`로만 자를 수 있습니다. `--since`는 지금부터 거슬러 보는 기간이라 최근의 "후" 구간에만 쓰고, 두 구간이 겹치지 않는지 확인합니다. 이벤트 로그는 회전하므로, 결과의 `oldestEventAt`이 구간 시작보다 늦거나 기간 경고가 나오면 그 구간은 기록이 잘린 것이니 "비교 불가"로 적고 표본에 넣지 않습니다.

### 세션 기록 모으기

claude·codex 워커는 실행마다 새 세션을 만들므로, 재작업이 있으면 한 작업에 세션 기록이 실행 수만큼 생깁니다. `steward status`의 Sessions는 워커마다 지금 세션 하나만 보여 주므로, 완료 시점에 마지막 기록만 재면 이전 실행분이 빠지고 재작업이 많은 작업이 오히려 싸게 보입니다.

- **언제:** 실행이 끝날 때마다, 다음 실행 전과 **`worker update --status done`·`worker remove` 전에** 모읍니다. Sessions는 완료가 아닌 워커만 보여 주므로, 완료로 먼저 바꾸면 마지막 실행의 기록 경로를 얻을 수 없습니다.
- **어디에:** `notes/<slug>-usage.md` 첫 줄에 `작업 시작: <worker add 시각>`을 적고, 그 아래에 `steward status --json`의 `sessions[].transcriptPath`를 한 줄씩 덧붙입니다.
- **같은 slug의 새 작업:** 완료된 slug를 새 작업에 다시 쓰면(`report`는 별도 작업으로 셈), 시작하기 전에 기존 파일을 `notes/<slug>-usage-<YYYYMMDD-HHMMSS>.md`로 옮기고(같은 이름이 있으면 끝에 `-2`, `-3`을 붙임) 새 파일을 만듭니다. 이전 작업의 기록을 물려받지 않게 합니다.
- **잴 때:** 같은 경로는 한 번만 잽니다(재작업에서 이전 세션을 이어 쓰면 같은 기록 파일이 누적되므로, 두 번 더하면 이중 계산). 경로의 `~`는 `$HOME`으로 풀어 넘깁니다(따옴표로 감싼 `~`는 열리지 않음).

  ```sh
  cd ~/.local/state/steward   # 상태 폴더(설정에 따라 다름)
  grep -v -e '^작업 시작:' -e '^[[:space:]]*$' notes/<slug>-usage.md | sed "s|^~|$HOME|" | sort -u
  ```
- **판정:** 기록이 빠진 실행이 있으면 "일부 관측", 어느 기록이 어느 작업의 것인지 구분할 수 없으면 "비교 불가"로 적고 표본에서 뺍니다.
- `steward status`의 context 값은 마지막 요청의 입력 크기라 작업 전체 사용량이 아닙니다.

### 토큰을 얻는 방법

아래 명령은 세션 기록 하나를 잽니다. 작업 하나의 사용량은 `notes/<slug>-usage.md`에 모은 기록마다 잰 값을 더한 것입니다.

**claude 워커**: 세션 기록에서 assistant 메시지의 `usage`를 더합니다. 같은 메시지가 여러 줄에 나뉘어 기록될 수 있으므로 메시지 id로 한 번만 셉니다.

```sh
jq -Rn -c '
  [inputs | fromjson? | select(type=="object" and .type=="assistant" and (.message|type)=="object" and (.message.usage|type)=="object")]
  | to_entries
  | map(.key as $i | .value | {k: (.message.id // .uuid // ($i|tostring)), u: .message.usage})
  | group_by(.k) | map(last.u)
  | {messages: length,
     input: (map(.input_tokens // 0) | add // 0),
     cache_write: (map(.cache_creation_input_tokens // 0) | add // 0),
     cache_read: (map(.cache_read_input_tokens // 0) | add // 0),
     output: (map(.output_tokens // 0) | add // 0)}' <세션 기록.jsonl>
```

입력·캐시 쓰기·캐시 읽기·출력을 따로 적습니다. 단가가 서로 달라 합계 하나로는 비용을 비교할 수 없습니다.

**codex 워커**: rollout의 마지막 `token_count`에 누적 사용량(`total_token_usage`)이 있으면 그 값을 씁니다. 필드 이름은 codex 버전에 따라 다를 수 있으니 기록에서 먼저 확인합니다.

```sh
jq -Rn -c '
  [inputs | fromjson? | select(type=="object")
   | (if .type=="event_msg" then .payload else . end)
   | select(type=="object" and .type=="token_count")
   | .info.total_token_usage? | select(. != null)] | last' <rollout.jsonl>
```

`null`이면 그 버전의 기록에는 누적값이 없는 것이니 "관측 불가"로 적습니다.

**cursor·agy 워커**: steward는 이 CLI들의 사용량을 읽지 않습니다. CLI가 자체로 보여 주는 값이 있으면 출처와 함께 적고, 없으면 "관측 불가"로 적습니다.

**관리 세션**: `steward status`의 Sessions에서 context 사용률을 봅니다. `bench/`는 명령 출력이 claude JSON일 때 관리 세션 몫의 `usage`·`total_cost_usd`만 기록하며 워커 몫은 들어 있지 않습니다.

### 기록 양식

작업마다 한 줄로 남깁니다.

| slug | CLI·모델·effort | 실행 | 재작업 | 입력 | 캐시 쓰기 | 캐시 읽기 | 출력 | 검증 | 꼭 고칠 것 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |

### 해석할 때

- 표본이 몇 건뿐이면 결론을 내리지 않고 "관찰"로만 적습니다. 작업 난이도가 달라 차이가 클 수 있습니다.
- 관측하지 못한 CLI·항목은 절감률에 넣지 않습니다.
- 비용으로 바꿀 때는 각 CLI·모델의 공식 가격표를 그날 기준으로 확인합니다. steward에는 고정된 단가가 없습니다.
- 종료 코드 0으로 미완료를 보고한 실행은 실행 결과 판정(`STEWARD_RESULT`, `run_result`)으로 따로 봅니다.
