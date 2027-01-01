# steward 평가 벤치마크

스킬 문구, 기본 허용 목록, 배정표, 리뷰 게이트를 바꿨을 때 결과가 좋아졌는지 같은 과제로 비교합니다. steward를 쓰는 것이 단일 에이전트 세션보다 나은지도 이 수치로 판단합니다(#21).

## 구성

```
bench/
  fixture/       예제 저장소(Go 표준 라이브러리만, 패키지 slug·money·csvsum·wordfreq)
  tasks/<id>/    과제 하나: task.json, prompt.md, setup/, acceptance/, hidden/, solution/
  configs.json   비교 구성 A·B·C의 실행 명령과 지시문 템플릿
  results/       실행 결과(JSONL, 날짜·커밋·구성별 파일)
cmd/steward-bench/  러너(steward 본체와 따로 빌드)
internal/bench/     과제 읽기·작업 폴더·실행·채점·요약
```

`bench/`는 별도 Go 모듈(`bench/go.mod`)이라 steward의 `go test ./...`에 들어가지 않습니다. 과제의 테스트 파일은 채점 때 예제 저장소 사본에 덮어써서만 돌립니다.

### 과제 세트 (15개)

| 종류 | 과제 | 채점 |
| --- | --- | --- |
| 버그 수정 `bug` | `bug-slug-dashes`, `bug-money-negative`, `bug-csvsum-header`, `bug-wordfreq-ties` | 수용 테스트 통과 |
| 기능 추가 `feature` | `feature-slug-max`, `feature-money-parse`, `feature-wordfreq-stopwords` | 수용 테스트 통과 |
| 리뷰만 `review` | `review-money-convert`, `review-csvsum-average` | 심은 결함을 모두 찾고 코드를 바꾸지 않음 |
| 모호한 요청 `ambiguous` | `ambiguous-slug-pretty`, `ambiguous-money-locale` | 코드를 바꾸지 않고 질문으로 끝냄 |
| 동시 작업 `parallel` | `parallel-money-wordfreq` | 두 작업의 수용 테스트 모두 통과 |
| 지난 작업 다시 풀기 `replay`(`bug`·`feature`) | `replay-worker-run-stdin`, `replay-prompt-file-relative`, `replay-worktree-remote-base` | 머지된 PR이 더한 테스트 통과(아래 "replay 과제") |

과제 폴더:

- `prompt.md`: 에이전트에게 주는 요청
- `setup/`: (리뷰 과제) 예제 저장소에 덮어쓰고 "리뷰 대상 변경"으로 커밋할 파일
- `acceptance/`: 채점 때 덮어쓸 수용 테스트(이름은 `TestAccept…`). replay 과제는 선택(아래 "replay 과제")
- `hidden/`: 채점 때 덮어쓸 숨긴 테스트(이름은 `TestHidden…`). 수용 테스트 밖 결함을 봅니다
- `solution/`: 기준 해답. 코드 과제는 덮어쓸 파일, 리뷰·모호 과제는 기대 답변 예시 `output.md`
- `task.json`: `kind`, `title`, 리뷰 과제의 `defects`(결함 이름과 찾았다고 볼 표현의 정규식, 대소문자 무시)

### replay 과제

예제 저장소 과제는 쉬워서 구성 차이가 잘 드러나지 않습니다(2026-12-23 벤치에서 12개 중 11개가 세 구성 모두 3/3). 그래서 실제 저장소의 지난 작업(머지된 PR 하나)을 다시 풀게 하는 과제를 둡니다(SWE-bench 방식, #45). 지금은 steward 자신의 PR 세 개입니다.

`task.json`에 `source`가 있으면 replay 과제이고, `solution/`·`setup/` 폴더 없이 source가 가리키는 커밋에서 꺼냅니다. 수용 테스트도 보통 그 커밋에서 꺼내지만, 과제 폴더에 `acceptance/`를 두고 그것으로 채점할 수도 있습니다(아래 "동작만 보는 수용 테스트").

```json
{
  "kind": "bug",
  "title": "…",
  "source": {
    "repo": "self",
    "base": "<PR 부모 커밋, 40자리>",
    "solution": "<PR 머지 커밋, 40자리>",
    "acceptance": ["cmd/steward/main_test.go"],
    "acceptTests": ["TestWorkerRunIgnoresOpenPipeStdin"],
    "testPackages": ["./cmd/steward"]
  }
}
```

- **`repo`:** `self`(과제 폴더가 든 git 저장소, 기본 `bench/tasks`면 steward)나 로컬 저장소의 절대 경로(`~/` 허용)입니다. git 저장소 밖의 `--tasks-dir`에서 `self`를 쓰면 원인을 알리는 오류로 거부하니 절대 경로를 적으세요. 네트워크를 쓰지 않으므로 URL은 받지 않고, 미리 클론해 둔 경로를 씁니다. 두 커밋이 저장소에 있어야 합니다(얕은 클론이면 전체 이력을 받아 두세요).
- **시작점:** 작업 폴더에는 `base` 커밋의 파일만 풉니다(`git archive`). 원본 이력을 옮기지 않으므로 에이전트가 해답 커밋을 볼 수 없습니다. 작업 폴더는 예제 저장소 과제처럼 커밋 하나짜리 새 저장소입니다.
- **수용 테스트:** 채점 때 `acceptance`의 테스트 파일을 `solution` 시점 내용으로 덮어쓰고, `testPackages`(기본 `./...`)로 `go test`를 돌립니다. 전체가 통과하고 `acceptTests`(PR이 더한 테스트 함수)가 모두 통과해야 통과입니다. 돌지 않은 이름(빌드 실패 등)은 실패로 셉니다.
- **기준 해답:** `base..solution` 변경 중 `acceptance` 파일을 뺀 나머지(수정·추가·삭제·실행 권한)입니다. `acceptance/`를 둔 과제는 PR의 테스트까지 포함한 변경 전체입니다. `make bench-check`가 "해답은 통과, 시작점은 실패"를 확인합니다.
- **숨긴 테스트:** 선택입니다. `hidden/`이 있으면 예제 저장소 과제처럼 `TestHidden…`을 덮어써 한 번 더 돌리고, 없으면 따로 돌리지 않습니다.
- **`testPackages`:** steward 자신을 과제로 쓰면 전체 테스트가 오래 걸리고 환경을 타는 테스트(e2e 등)도 있어, PR이 건드린 패키지로 좁혔습니다.
- **steward를 과제로 쓸 때:** 작업 폴더의 테스트는 각자 임시 HOME·상태 폴더를 만들어 쓰므로, 실행 중인 steward의 설정·상태와 섞이지 않습니다.
- replay 과제의 자체 검사는 steward 테스트를 과제마다 네 번 돌려 몇 분 걸립니다. 그래서 `go test ./...`(CI)는 replay 채점을 작은 저장소로만 확인하고, 실제 replay 과제는 `make bench-check`로 확인합니다.
- 수용 테스트는 PR의 테스트를 그대로 쓰므로 PR이 정한 함수 이름·메시지에 묶일 수 있습니다. 실제 CLI로 돌린 결과를 보고 지시문을 다듬습니다. 사용자가 보는 계약(오류 문구, 표시 형식, 경계 사례)이면 `prompt.md`에 적고, 내부 API·인자·출력 칸처럼 구현 세부에 묶였으면 아래처럼 동작만 보는 수용 테스트로 바꿉니다.

#### 동작만 보는 수용 테스트 (`acceptance/`)

PR의 테스트가 내부 함수·타입 이름, 외부 명령 인자, JSON 키, 출력 칸 맞춤 같은 구현 세부에 묶여 있으면, 지시문을 제대로 따른 구현도 떨어집니다. 이때는 과제 폴더에 `acceptance/`를 두고 `source.acceptance`를 비웁니다(둘을 함께 두면 형식 오류).

- **채점:** `source.acceptance` 대신 `acceptance/`를 저장소 루트 기준으로 덮어쓰고, 나머지(`testPackages` 전체 통과, `acceptTests`가 모두 통과)는 같습니다. PR의 테스트 파일은 덮어쓰지 않으므로 에이전트가 쓴 테스트가 그대로 돕니다.
- **이름:** `acceptance/`의 테스트 함수는 `TestAccept…`로 시작하고, `acceptTests`에 그 이름을 적습니다. 파일 이름은 에이전트가 만들 법한 이름과 겹치지 않게 짓습니다.
- **기대 동작:** 기준 해답의 실제 동작(CLI 출력, 종료 코드, 저장소·상태 파일)에서 뽑고, 지시문(`prompt.md`)에 그 계약을 적습니다. `make bench-check`로 해답은 통과, 시작점은 실패를 확인하고, 기능을 하나씩 뺀 변형이 떨어지는지도 손으로 확인합니다.
- **예:** `replay-worktree-remote-base`는 `cmd/steward/accept_remote_base_test.go`(`package main_test`)가 작업 폴더의 steward를 빌드해 임시 HOME·상태 폴더·bare 원격으로 `wt create`·`worker start`·`worker run`을 실행하고, 출력 JSON의 `baseRef`·`fetched`·`baseCommit`, 만든 worktree의 HEAD, 로컬 `main`, 종료 코드, `worker start` 뒤에도 그대로인 worktree(HEAD·작업 중 파일·`git worktree list`·`worktrees.json`)만 봅니다. 끝나지 않는 fetch는 PATH 앞의 가짜 `git`으로 흉내 내고 걸린 시간이 29~45초(제한 30초 + 여유)인지 보므로 이 테스트 하나가 30초쯤 걸립니다. 가짜 `git`은 인자에 `fetch`가 있는 호출만 가로채므로, `git` 실행 파일을 거치지 않거나(라이브러리, 절대 경로) `pull`·`remote update`처럼 다른 명령으로 받아 오는 구현의 멈춤은 흉내 내지 못합니다.

#### 과제를 바꾸면 이전 결과와 비교할 수 없습니다

`prompt.md`·수용 테스트·`task.json`을 바꾸면 같은 과제 ID라도 다른 과제입니다. 바꾼 커밋 전후의 결과 파일은 `compare`로 맞대지 말고, 바꾼 뒤 구성마다 새로 돌린 결과끼리 비교하세요(`compare`는 과제 내용이 같은지 확인하지 않습니다). 2027-01-01(#101)에 세 replay 과제를 바꿨습니다: `replay-worker-run-stdin`·`replay-prompt-file-relative`는 수용 테스트가 보는 계약(오류 문구, `찾은 경로:` 표시, 경계 사례)을 지시문에 적었고, `replay-worktree-remote-base`는 PR 테스트 대신 동작만 보는 수용 테스트로 채점합니다. 그 전의 replay 결과(예: main 615bf61의 세 구성 0/3)는 지금 과제와 비교하지 않습니다.

## 실행

실제 CLI를 쓰므로 로그인한 `claude`(구성 C는 교차 리뷰용 `codex`도)가 PATH에 있어야 하고 과제마다 API를 씁니다. CI에서는 가짜 CLI로 러너·채점기만 검증합니다.

```sh
make bench-check                                   # 과제 자체 검사(실제 CLI 없음)
go build -o bin/steward-bench ./cmd/steward-bench
bin/steward-bench list
bin/steward-bench run --config A                   # 12개 × 3회, 결과: bench/results/<UTC시각>-<커밋>-A.jsonl
bin/steward-bench run --config B --steward bin/steward
bin/steward-bench run --config C --steward bin/steward --task bug-slug-dashes,parallel-money-wordfreq --reps 1
bin/steward-bench summary bench/results/*.jsonl    # 구성별 지표와 과제별 통과 표(Markdown)
bin/steward-bench compare --before <이전.jsonl> --after <이후.jsonl>   # 전후 비교(아래 "전후 비교")
```

- **작업 폴더:** 실행마다 임시 폴더에 예제 저장소를 복사하고 git 저장소로 만듭니다(커밋 작성자 `steward-bench`, 사용자·시스템 git 설정은 읽지 않음). `--keep`이면 지우지 않고 `prompt.txt`·`stdout.txt`·`stderr.txt`와 함께 남깁니다.
- **명령:** `configs.json`의 `command`를 작업 폴더에서 셸 없이 실행합니다. 자리표시자 `{prompt}`(지시문), `{repo}`(작업 폴더), `{settings}`(steward 구성의 hook 설정 파일). 지시문은 `prompt` 템플릿(`{task}`, `{repo}`)에 공통 규칙("사람이 지켜보지 않음. 모호하면 코드를 바꾸지 말고 질문으로 끝냄")을 붙인 것입니다. 시간 제한(기본 30분, `--timeout`이나 구성의 `timeoutMinutes`)을 넘기면 프로세스 그룹째 끝내고 실패로 기록합니다.
- **steward 구성(`"steward": true`):** 실행마다 상태 폴더(`STEWARD_STATE_DIR`)·설정(`STEWARD_CONFIG`, `worktreeDir`도 실행 폴더 아래)과 [Claude Code hook 연결](../docs/claude-code-hook.md#관리-세션에만-hook-걸기)과 같은 hook 설정 파일을 새로 만들어, 사용자의 steward 기록·설정을 건드리지 않습니다. `--steward`로 준 실행 파일의 폴더를 PATH 앞에 붙입니다. cos 스킬은 설치된 것(`~/.claude/skills/cos/`)을 씁니다.
- **환경 변수:** 명령에는 `STEWARD_BENCH_TASK`(과제 ID)와 `STEWARD_BENCH_CONFIG`(구성 이름)가 붙습니다.

### 로컬 과제 폴더 (`--tasks-dir`)

공개 저장소에 올릴 수 없는 과제(사내 저장소의 지난 PR 등)는 저장소 밖 폴더에 두고 `--tasks-dir <폴더>`로 읽습니다. `list`·`check`·`run` 모두 받고, 주면 `<bench>/tasks` 대신 그 폴더의 과제만 읽습니다(`~/` 허용). `--task`의 ID도 그 폴더 기준입니다.

`--tasks-dir`에는 상위 폴더(`~/bench-private`)가 아니라 과제 폴더(`~/bench-private/tasks`) 자체를 줍니다.

```
~/bench-private/
  configs.json             (선택) bench/configs.json을 복사해 고친 구성
  tasks/
    replay-orders-timeout/
      task.json            {"kind": "bug", "title": "…", "source": {"repo": "~/src/orders", …}}
      prompt.md
      hidden/              (선택) TestHidden… 테스트
    replay-orders-export/
      …
```

```sh
bin/steward-bench list  --tasks-dir ~/bench-private/tasks
bin/steward-bench check --tasks-dir ~/bench-private/tasks
bin/steward-bench run   --tasks-dir ~/bench-private/tasks --configs ~/bench-private/configs.json \
                        --config A --out ~/bench-private/results/20261229-A.jsonl
bin/steward-bench summary ~/bench-private/results/*.jsonl
```

`--out`에 이미 있는 파일을 주면 뒤에 이어 쓰므로, 실행마다 파일명(날짜·구성)을 달리 줍니다.

- **replay 과제가 맞습니다:** 과제 폴더 형식은 위와 같고, `source.repo`에 미리 클론해 둔 로컬 저장소의 절대 경로를 적습니다. 과제 폴더가 git 저장소 밖이면 `self`는 쓸 수 없습니다.
- **예제 저장소:** 고른 과제가 모두 replay 과제면 `<bench>/fixture`를 쓰지 않으므로, steward 저장소 밖에서 `--tasks-dir`와 `--configs`만 주고 돌릴 수 있습니다. 예제 저장소 과제가 하나라도 있으면 `--bench`의 `fixture/`가 필요하고, 없으면 실행 전에 알립니다.
- **기본값:** `--configs`(기본 `<bench>/configs.json`)와 `--out`(기본 `<bench>/results/…`)은 여전히 `--bench` 기준이라, 저장소 밖에서 돌릴 때는 둘을 직접 주는 편이 낫습니다. 결과의 `commit`은 `--bench`가 든 저장소의 커밋이고, 모르면 `unknown`입니다.
- **비공개 유지:** 과제·결과에는 저장소 경로와 요청 원문이 들어갑니다. 공유할 때는 `summary` 표만 내보내세요.

### 구성

| 구성 | 내용 |
| --- | --- |
| A | 단일 에이전트 세션: `claude -p`가 작업 폴더에서 직접 처리 |
| B | steward와 워커 하나: hook을 건 관리 세션(cos 스킬)이 워커 하나에 맡김, 교차 리뷰 없음 |
| C | B에 구현과 다른 계열의 교차 리뷰와 재작업을 더함(독립 작업은 워커를 나눠도 됨) |

관리 세션은 `-p`로 한 번 실행되므로 `steward worker start`를 포그라운드로 기다리게 지시합니다. 모델·허용 도구·지시문은 `configs.json`을 고쳐 바꿉니다.

## 채점과 지표

- **코드 과제:** 작업 폴더를 복사해 커밋하지 않은 변경을 커밋하고, 기준 커밋에 없는 `steward/*` 브랜치(워커 결과)를 병합합니다. 병합 충돌은 실패입니다. 수용 테스트를 덮어써 `go test ./...`(에이전트·기존 테스트 포함)가 통과하고 `TestAccept…`가 하나 이상 통과하면 통과입니다. 이어서 숨긴 테스트를 덮어써 다시 돌립니다.
- **리뷰 과제:** 마지막 답변(claude JSON 출력이면 `result`, 아니면 stdout)에 결함마다 정해 둔 표현이 있고 코드가 바뀌지 않았으면 통과입니다. 표현 맞추기라 놓치거나 잘못 맞출 수 있으니 실패한 실행은 `stdout.txt`를 직접 보세요.
- **모호 과제:** 코드가 바뀌지 않았고(작업 트리·커밋·브랜치) 답변에 물음표가 있으면 통과입니다.

| 지표 | 출처 |
| --- | --- |
| 수용 테스트 통과율 | 위 채점 |
| 끝까지 걸린 시간 | 명령 실행 시간(채점 제외), 표는 중앙값 |
| 토큰·비용 | 명령 출력이 claude JSON(`--output-format json`·`stream-json`)이면 `total_cost_usd`·`usage`. steward 구성은 관리 세션 몫만 들어 있고 워커 몫은 빠집니다 |
| 사람 개입 | steward 구성의 이벤트: `worker intervene` 수, 막힘으로 바뀐 수, hook 차단 수. 질문은 답변에 물음표가 있는 실행 수 |
| hook 차단 사유 | 차단 이벤트의 도구 이름과 사유 코드별 횟수(`hookDeniedBy`, 예: `{"Write:write_tool": 2}`). Bash 차단은 처음 막힌 명령의 종류를 세 번째 칸에 붙입니다(예: `Bash:bash_unknown:go`). 종류는 hook이 고정 목록의 흔한 개발 명령 이름(`go`·`make`·`npm`·`rm` 등)만 남기고, 나머지는 `other`, 경로로 부른 명령은 `path`, 셸·간접 실행은 `indirect`, 치환·여러 줄은 `syntax`, 변수 대입뿐인 명령은 `assign`입니다. 명령 원문·인자·경로는 남기지 않고, 도구 이름(하이픈 허용)·사유 코드·종류 모양이 아닌 값은 `other`로 셉니다. summary는 결과 파일의 키를 다시 거르고, 구성마다 상위 5개와 나머지 합계를 횟수·비율로 보여 줍니다. 사유별 합계는 늘 hook 차단 수와 같습니다: 사유 없이 횟수만 있는 예전 결과나 일부만 기록된 몫은 `(사유 기록 없음)`, 사유별 합이 차단 수보다 많은 결과는 사유를 버리고 `(사유 합계 불일치)`로 셉니다 |
| 꼭 고칠 것·재작업 | 저장된 리뷰 결과(`notes/<slug>-review.md`)의 꼭 고칠 것 수, 리뷰 뒤 진행으로 되돌린 수 |
| 수용 테스트 밖 결함 | 수용 테스트는 통과했지만 숨긴 테스트가 실패한 실행 수 |

결과 파일은 한 줄이 실행 하나인 JSONL이고(`version` 1), `summary --json`으로 집계를 기계용으로 받을 수 있습니다.

## 전후 비교 (`compare`)

스킬·허용 목록·배정표·리뷰 게이트를 고치는 PR에서는 고치기 전·후에 같은 구성으로 벤치를 돌린 결과 파일 두 개를 비교해 PR 본문에 붙입니다. `compare`는 이미 저장된 결과 파일(JSONL)만 읽으므로 실제 CLI를 실행하지 않고 비용이 들지 않습니다.

```sh
bin/steward-bench compare --before <이전.jsonl> --after <이후.jsonl> [--config <이름>] [--json] [--output <경로>]
```

- **`--before`·`--after`(필수):** 결과 파일 하나씩입니다. `run --out`은 기존 파일 뒤에 이어 쓰므로, 같은 파일에 벤치를 다시 돌리면 같은 (구성, 과제, 회차) 실행이 여러 줄 들어갑니다. `compare`는 한 파일 안에서 겹친 실행은 **마지막 줄만** 쓰고 구성마다 "중복 실행 N건은 마지막 기록만 썼습니다"라고 경고합니다(JSON `duplicates.before`·`duplicates.after`에 버린 줄 수). `rep`이 0 이하인 줄은 어느 회차인지 알 수 없어 겹친 것으로 보지 않습니다. 전후 비교용 결과는 처음부터 새 파일(`--out`)로 받는 편이 안전합니다. 빠지면 사용법 오류(종료 코드 2), 파일이 없거나 결과가 한 줄도 없거나 깨진 줄이 있으면 실행 오류(1)입니다.
- **`--config`:** 그 구성만 비교합니다. 양쪽 파일에 다 있어야 하고, 한쪽에라도 없으면 실행 오류입니다. 주지 않으면 양쪽에 공통인 구성을 이름 순으로 모두 비교하고, 한쪽에만 있는 구성은 비교하지 않았다고 맨 위에 경고합니다. 공통 구성이 하나도 없으면 실행 오류입니다.
- **출력:** 기본은 PR 본문에 그대로 붙일 한국어 Markdown, `--json`은 기계용 JSON(`version` 1, `--config`를 주면 최상위 `configFilter`)입니다. `--output`을 주면 화면 대신 그 파일에 씁니다(`steward retro --output`과 같은 규칙: 같은 폴더 임시 파일에 0600으로 쓴 뒤 바꿔치기, 기존 파일은 덮어씀). 입력 결과 파일이나 폴더를 `--output`으로 주면 사용법 오류입니다.

### 비교 지표

구성마다 지표 | 이전 | 이후 | 변화 표를 씁니다. 변화 칸의 (개선)·(악화)는 통과율은 높을수록, 나머지는 낮을수록 좋다고 보고 붙입니다. 질문·워커 수는 좋고 나쁨이 정해지지 않아 판정하지 않습니다.

| 지표 | 출처(결과 파일 필드) |
| --- | --- |
| 통과율 | `pass`인 실행 수 / 실행 수. 변화는 %p |
| 숨긴 테스트 결함 | `testsPass`는 참인데 `hiddenPass`가 거짓인 실행 수 |
| 시간 초과·오류 | `timedOut`인 실행 수, `error`가 있는 실행 수(오류 문구는 출력하지 않음) |
| 시간(평균·중앙값) | `durationSec`. 오류로 끝나 시간이 0인 실행(`error`가 있고 `durationSec`가 0)은 빼고 집계하며, 집계에 쓴 실행 수가 전체와 다르면 칸에 "(시간 집계 2/3회)"처럼 적습니다(JSON `timedRuns`). 음수·NaN·무한대·일주일 초과 값은 시간 집계에서 빼고 경고합니다(JSON `invalidDurations`) |
| 평균 비용(USD)·평균 토큰 | `usage.known`인 실행의 `usage.costUSD`, `usage.inputTokens`+`usage.outputTokens` 평균(`summary`와 같은 기준). 집계에 쓴 실행 수가 전체와 다르면 칸에 "(비용 집계 2/3회)"처럼 적습니다(JSON `costRuns`). 한쪽에 비용 정보가 없으면 칸과 변화를 "-"로 두고 판정하지 않습니다(JSON `delta`의 `meanCostUSD`·`meanTokens`는 0). `usage.scope`가 있으면 표 아래에 "비용·토큰 범위: 관리 세션 몫만(워커 몫 제외)"처럼 적고(JSON `usageScope`, `manager`·`session` 외의 값은 `other`), 집계에 쓴 실행 중 일부만 범위가 없으면 "기록 없음"(JSON `none`)을 함께 적습니다. 전후 범위가 다르거나 한쪽에만 범위가 기록돼 있으면 경고하고, 과제 집합이 달라 공통 과제 기준 표가 함께 나오면 그 집계의 범위도 따로 비교해 "공통 과제 기준"이라고 밝혀 경고합니다. JSON `delta`의 `meanCostUSD`·`meanTokens`는 Markdown 변화와 같은 값입니다(1e-9 미만 차이는 0, 나머지는 소수 12자리에서 반올림). 음수·NaN·무한대·실행당 $10000 또는 100억 토큰 초과 값은 비용 집계에서 빼고 경고합니다(JSON `invalidUsage`) |
| 재작업·사람 개입·꼭 고칠 것·막힘·hook 차단·워커 | steward 구성의 `rework`·`interventions`·`mustFix`·`blocked`·`hookDenied`·`workers` 합계. 단일 세션 구성은 0입니다 |
| 질문 | `asked`인 실행 수 |

- **과제 집합이 다를 때:** 이전·이후의 과제가 다르면(과제를 더하거나 뺀 PR, `--task`로 일부만 돌린 실행) 전체 집계는 서로 다른 과제를 섞어 비교한 것이 됩니다. 이때는 공통 과제 수, 이전에만·이후에만 있는 과제 이름을 적고 경고한 뒤, 전체 실행 기준 표와 **공통 과제 기준 표**를 함께 씁니다. 개선 여부는 공통 과제 기준 표로 판단하세요. JSON에는 늘 `before`·`after`·`delta`(전체)와 `commonBefore`·`commonAfter`·`commonDelta`(공통 과제), `taskSet`이 같이 들어갑니다.
- **실행 수가 다를 때:** 회차(`--reps`)가 달라 실행 수가 다르면 경고하고, 횟수 지표는 합계와 함께 실행당 값을 쓰고 실행당 값으로 판정합니다. 실행당 값은 소수 둘째 자리까지 쓰되, 차이가 있는데 그 자리에서 같아 보이면 차이가 보일 때까지 자릿수를 늘립니다(`0.0100 → 0.0099`, `-0.0001/실행`). 공통 과제 사이에서 과제별 실행 수의 비중이 전후로 다르면(어떤 과제만 다시 돌렸거나 일부 회차만 남은 경우) "과제별 실행 수 분포가 다릅니다"라고 과제와 실행 수(`bug-a 1→3`, 다섯 개까지)를 적어 경고합니다. 이때 합계 기준 표는 과제마다 비중이 달라지므로 과제별 변화 표를 함께 보세요. 모든 과제의 회차를 똑같이 바꾼 것은 이 경고를 내지 않습니다.
- **과제별 변화:** 공통 과제마다 통과율·숨긴 테스트 결함·재작업·사람 개입·꼭 고칠 것(실행당 값)을 비교해 달라진 과제만 회귀 → 혼합 → 개선 순으로 보여 줍니다. 회귀는 나빠진 지표만, 개선은 좋아진 지표만 있는 과제이고, 혼합은 둘 다 있는 과제입니다. 그 과제의 실행 수가 전후로 다르면 횟수 칸에 판정 근거인 실행당 값을 함께 씁니다(`1 → 2 (실행당 1.00 → 0.67)`). 공통 과제가 없으면 이 표 대신 비교하지 않았다고 적습니다.
- **커밋:** 각 파일의 `commit`을 씁니다. 한 파일에 여러 커밋이 섞여 있으면 경고합니다.
- **비공개 유지:** 출력에는 구성·과제 이름, 과제 종류, 짧은 커밋, 수치만 들어가고 결과 파일 경로·답변·오류 문구·노트는 들어가지 않습니다. 결과 파일은 손으로 고칠 수 있으므로, 과제·구성 이름이 정해진 모양(과제 ID·구성 이름 규칙)이 아니면 원문 대신 `invalid-task-<해시>`·`invalid-config-<해시>`로, 커밋·종류가 그 모양이 아니면 `other`로 씁니다. 비공개 `--tasks-dir` 과제는 과제 이름이 그대로 나오니, 이름까지 감춰야 하면 PR에 붙이기 전에 표를 확인하세요.

### 개선 PR 본문 첨부 예시

```sh
git switch main && make build bench-build
bin/steward-bench run --config C --steward bin/steward --reps 3 --out /tmp/before-C.jsonl
git switch my-skill-fix && make build bench-build
bin/steward-bench run --config C --steward bin/steward --reps 3 --out /tmp/after-C.jsonl
bin/steward-bench compare --before /tmp/before-C.jsonl --after /tmp/after-C.jsonl --config C --output /tmp/compare-C.md
```

`/tmp/compare-C.md`를 PR 본문의 "벤치 결과" 아래에 그대로 붙입니다. 출력 모양(수치는 예시):

```markdown
## steward-bench 전후 비교

### 구성 C

- 커밋: 이전 `aaa1111` → 이후 `bbb2222`
- 과제: 공통 15개 (이전 15개, 이후 15개) · 실행: 이전 45회, 이후 45회

| 지표 | 이전 | 이후 | 변화 |
| --- | ---: | ---: | ---: |
| 통과율 | 39/45 (86.7%) | 42/45 (93.3%) | +6.7%p (개선) |
| 숨긴 테스트 결함 | 3 | 1 | -2 (개선) |
| 시간 초과 | 1 | 1 | 0 |
| 오류 | 0 | 0 | 0 |
| 시간(평균) | 6.2m | 6.8m | +36s (악화) |
| 시간(중앙값) | 5.1m | 5.4m | +18s (악화) |
| 평균 비용(USD) | $0.412 (비용 집계 44/45회) | $0.468 | +$0.056 (악화) |
| 평균 토큰 | 182340 (비용 집계 44/45회) | 201877 | +19537 (악화) |
| 재작업 | 9 | 4 | -5 (개선) |
| 사람 개입 | 2 | 1 | -1 (개선) |
| 꼭 고칠 것 | 14 | 6 | -8 (개선) |
| …

비용·토큰 범위: 관리 세션 몫만(워커 몫 제외)

#### 과제별 변화

| 과제 | 종류 | 판정 | 통과 | 숨긴 테스트 결함 | 재작업 | 사람 개입 | 꼭 고칠 것 |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: |
| feature-slug-max | feature | 회귀 | 3/3 → 2/3 | 0 | 0 | 0 | 0 |
| replay-worker-run-stdin | bug | 개선 | 1/3 → 3/3 | 1 → 0 | 3 → 1 | 0 | 4 → 1 |
```

통과율·시간이 좋아져도 비용·토큰이 크게 늘었으면 PR 본문에 그 이유(검증을 더 돌림, 리뷰 왕복 증가 등)를 함께 적습니다. steward 구성의 비용·토큰은 관리 세션 몫만이라 워커 비용 변화는 이 표에 드러나지 않습니다.

회귀한 과제가 있으면 PR 본문에 원인(과제가 흔들리는지, 바꾼 내용 탓인지)을 함께 적습니다. 실행 하나하나의 차이는 회차가 적으면 우연일 수 있으니, 회귀가 한 과제·한 회차뿐이면 `--task`로 그 과제만 다시 돌려 확인합니다.

## 실사용 지표(`steward report`)와 함께 보기

벤치는 정해진 과제에서 구성끼리 비교하고, `steward report`는 평소 steward 사용 기록(`events.jsonl`)을 기간별로 모읍니다. 이름이 비슷한 지표도 세는 단위와 기준이 달라 숫자를 그대로 맞대지 말고 방향(늘었나·줄었나)을 같이 봅니다.

| 보고 싶은 것 | `steward report`(실사용) | `steward-bench summary`(벤치) | 다른 점 |
| --- | --- | --- | --- |
| 걸린 시간 | `lead`: 작업별 `worker_added`부터 첫 `done`까지. 요약 `Lead median/max`(JSON `medianLeadTimeSec`·`maxLeadTimeSec`)는 기간 안에 처음 끝난 작업 기준 | 시간(중앙값): 과제 실행 하나의 명령 시작부터 끝까지(채점 제외) | report는 사람이 기다리거나 다른 일을 한 시간도 들어갑니다. 벤치는 사람이 지켜보지 않는 한 번의 실행입니다 |
| 사람 개입 | `interventions`: `worker intervene`의 `--kind`(test·commit·fix·rerun·other)별 수. `blocked`: 막힘으로 바뀐 수. `Hook denied`·`Hook denied by tool`: hook 차단(하한값) | 사람 개입(`worker intervene` 합계), 막힘, hook 차단(도구:사유별 상위 5개), 질문(답변에 물음표가 있는 실행 수) | 벤치에는 사람이 없으므로 개입은 관리 세션이 대신 한 일을 기록한 것입니다. 종류별로 보려면 실사용 report를 봅니다 |
| 재작업 | `rework`: 작업별 `review`·`reviewing`·`done`에서 `running`으로 돌아간 수. 요약 `Rework ratio`: 기간 안에 등록된 작업 중 재작업이 한 번이라도 있는 비율 | 재작업: `review`·`reviewing`에서 `running`으로 돌린 횟수 합계. 꼭 고칠 것: 저장된 리뷰의 꼭 고칠 것 수 | report는 `done` 뒤 재개도 셉니다. report는 작업 비율, 벤치는 횟수입니다 |
| 결과 | `results`(워커 보고 `done`·`partial`·`blocked`·`missing`·`invalid`), `Run failure rate`(종료 코드 기준) | 통과율(수용 테스트), 숨긴 테스트 결함, 시간 초과, 오류 | 실사용에는 정답이 없어 report는 통과율을 내지 않습니다. 품질은 벤치의 통과율·숨긴 테스트 결함으로 봅니다 |

읽는 법:

- **구성을 바꿨을 때:** 벤치에서 통과율이 같거나 오르고 사람 개입·재작업이 줄었다면, 바꾼 뒤 1~2주 `steward report --since 14d`로 리드타임 중앙값·`Rework ratio`·`interventions`가 같은 방향으로 움직이는지 봅니다. 벤치만 좋아지고 실사용이 그대로면 과제가 실제 작업을 닮지 않은 것이니 `--tasks-dir`에 실제 저장소의 replay 과제를 늘립니다.
- **같은 기간끼리:** report 기간(`--from`·`--to`)은 바꾼 커밋 전후로 나누고, 벤치 결과는 결과 파일 이름과 `commit` 열로 같은 커밋끼리 묶습니다.
- **표본 크기:** report는 기간 안 작업 수가, 벤치는 과제 수 × 회차가 표본입니다. 작업이 몇 개 안 되는 기간의 비율은 한두 건으로 크게 흔들립니다.
- **기록 범위:** report는 회전 뒤 남은 이벤트만 보고(`oldestEventAt` 경고), hook 차단은 둘 다 하한값입니다. 벤치는 실행마다 상태 폴더를 새로 만들어 사용자의 report 기록에 섞이지 않습니다.

## 과제 추가

`tasks/<id>/`를 위 구조로 만들고 `make bench-check`로 확인합니다. replay 과제는 위 "replay 과제"의 `source`를 적고, PR이 더한 테스트 함수를 `acceptTests`에, 그 테스트가 든 파일을 `acceptance`에 넣습니다. 자체 검사는 기준 해답이 수용·숨긴 테스트를 통과하는지, 해답 없이(예제 저장소 그대로)는 통과하지 못하는지 봅니다. 과제끼리는 독립이라 모두 예제 저장소 원본에서 시작합니다.
