# steward

에이전트 작업을 **관리만 하는 비서(Chief of Staff) 세션** 하나로 모아, 요청 접수·스펙 정리·모델 배정·워커 관리·보고 취합을 맡기는 개인용 도구입니다.
Go 표준 라이브러리만 쓰는 단일 바이너리 `steward`와 Claude Code 스킬(`skills/steward/SKILL.md`)로 구성됩니다.

## 구조

```mermaid
flowchart TD
    me([sangwon]) --> slack[Slack 봇 / 터미널]
    slack --> cos[steward 세션<br/>접수 · 의도 확인 · 스펙 · 배정 · 보고 취합]
    cos --> a[워커 A<br/>worktree]
    cos --> b[워커 B<br/>worktree]
    cos -.-> c[워커 C~D<br/>동시 2~4개 상한]
    a --> pr[PR + merge commit]
    b --> pr
```

| 구성 | 역할 |
| --- | --- |
| `steward` 세션 | 요청 접수, 복잡한 요청의 의도 확인, 스펙 정리, CLI 배정, 워커 관리, 보고 취합. 코드는 고치지 않음 |
| 워커 세션 | 작업마다 git worktree로 격리해 구현·테스트·PR 생성 |
| `forge` | 작업 단계·게이트·상태·증거·vault 게시. `steward`는 호출만 함 |
| `herdr` | 세션·worktree 현황 보기 |

## 기능 (Phase 1)

| 명령 | 하는 일 |
| --- | --- |
| `steward hook pre-tool-use` | Claude Code `PreToolUse` hook. 관리 세션의 쓰기 도구·쓰기성 Bash를 차단(허용 목록 방식, fail-closed) |
| `steward route` | 작업 유형(`fix`·`impl`·`review`·`read`)별 CLI·모델·폴백 추천. `--live`는 쿨다운 중인 CLI를 건너뜀. 배정표는 [`routing.md`](routing.md) |
| `steward route report` | CLI 실행 결과(한도·리셋 시각)를 쿨다운 기록(`limits.json`)에 반영 |
| `steward wt` | 워커용 worktree 생성·목록·안전한 정리 |
| `steward worker run` | 기록된 worktree에서 워커 CLI를 실행하고, 헤드리스 실행의 한도 오류를 감지해 쿨다운으로 기록 |
| `steward review record\|check\|format` | 구현 모델 기록, 리뷰 모델이 다른 계열·동급 이상인지 확인(등급표), 리뷰 결과를 두 묶음으로 정리 |
| `steward worker add\|update\|list\|stale\|remove` | 워커 상태(대기·진행·리뷰·막힘·완료) 기록·조회, 동시 워커 상한 적용, 오래된 워커 목록 |

## 설치

Go 1.23 이상이 필요합니다(`go.mod`는 `go 1.23`). macOS(arm64·amd64)와 Linux(amd64·arm64)를 지원합니다.

```sh
git clone https://github.com/nowgnas/steward.git
cd steward
./scripts/install.sh          # 또는 make install
```

- 기본 설치 위치는 `~/.local/bin/steward`입니다. `STEWARD_INSTALL_DIR`로 바꿀 수 있습니다.
- 설치 위치가 PATH에 없으면 스크립트가 추가할 줄을 안내합니다.
- macOS에 Go가 없다면 `brew install go`로 설치합니다.

## 경로와 설정

경로는 환경 변수와 기본 규칙으로 정해지며 macOS·Linux가 같습니다.

| 항목 | 결정 순서 |
| --- | --- |
| 설정 파일 | `STEWARD_CONFIG` → `$XDG_CONFIG_HOME/steward/config.json` → `~/.config/steward/config.json` |
| 상태 폴더 | `STEWARD_STATE_DIR` → 설정 `stateDir` → `$XDG_STATE_HOME/steward` → `~/.local/state/steward` |

설정 파일은 없어도 됩니다. 있으면 아래 키만 쓸 수 있고, 모르는 키나 형식 오류가 있으면 오류로 처리합니다(hook은 차단).

```json
{
  "stateDir": "~/.local/state/steward",
  "worktreeDir": "~/work/steward-wt",
  "maxWorkers": 3,
  "allowedTools": ["mcp__notes__search"],
  "allowedWritePaths": ["~/notes/steward"],
  "allowedBashPrefixes": ["make test"]
}
```

| 키 | 기본값 | 설명 |
| --- | --- | --- |
| `stateDir` | 위 규칙 | 상태 폴더. 관리 세션은 이 안의 `notes/`에만 쓸 수 있고 나머지(`worktrees.json` 등)는 `steward` 명령만 씁니다 |
| `worktreeDir` | `../<repo>-wt` | worktree 상위 폴더 |
| `maxWorkers` | `3` | 동시 워커 상한(1 이상, 권장 2~4). `steward worker add`가 진행·리뷰·막힘 개수로 적용합니다 |
| `allowedTools` | 없음 | hook이 추가로 허용할 도구 이름 |
| `allowedWritePaths` | 없음 | hook이 추가로 쓰기를 허용할 폴더. 설정 폴더나 상태 폴더(메모 폴더 밖)를 덮으면 설정 오류 |
| `allowedBashPrefixes` | 없음 | hook이 추가로 허용할 Bash 명령 접두어(단어 단위) |
| `cooldownMinutes` | `30` | 리셋 시각을 모르는 한도 기록의 쿨다운(분, 1 이상) |
| `models` | 없음 | `route --live`의 CLI별 모델 덮어쓰기. 예: `{"codex": "gpt-x"}` |
| `limitPatterns` | 아래 기본값 | `worker run`이 한도 오류로 볼 CLI별 정규식(Go RE2) 목록. 있으면 그 CLI의 기본값을 통째로 바꿈 |
| `staleIdleMinutes` | `120` | `worker stale`이 활성 워커를 오래된 것으로 보는 유휴 시간(분, 1 이상) |
| `modelGrades` | 아래 기본 등급표 | `review check` 등급표. `{"name", "vendor", "tier", "aliases"}` 목록이며 같은 이름은 덮어쓰고 새 이름은 더함 |
| `cliCommands` | 없음 | `worker run`이 그 CLI로 인정할 실행 파일 이름(경로 아님). 예: `{"agy": "agy-run"}` |

경로 값은 절대 경로나 `~/`로 시작해야 합니다. 상태 파일에는 브랜치·경로·커밋 SHA 같은 메타데이터만 기록하고 코드 본문은 저장하지 않습니다.
상태 파일에는 저장소의 절대 경로가 들어가 회사 프로젝트 이름이 남을 수 있으므로, 상태 폴더는 백업·클라우드 동기화 대상에 넣지 마세요.

## 사용법

종료 코드는 성공 0, 실행 오류 1, 사용법 오류 2, 사용 가능한 CLI 없음 3(`route --live`), 판단 불가 4·검사 불통과 5(`review check`)입니다. 사람용 출력은 한국어이고, `--json`을 주면 기계용 JSON을 출력합니다.

### route

```sh
steward route --task impl
# 작업: impl (구현)
# 추천: claude (claude-opus-5-5)
# 폴백: 1. codex (gpt-6-sol)

steward route --task impl --json
# {"task":"impl","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6-sol"}]}

steward route --task review --impl codex   # 구현이 codex였으면 리뷰는 claude
steward route --table                      # 전체 배정표
steward route --table --markdown           # routing.md와 같은 표

steward route report --cli claude --status limited --reset 2026-12-21T14:10:00+09:00
# claude 쿨다운 기록: 2026-12-21 14:10 KST까지
steward route --task impl --live
# 작업: impl (구현)
# 추천: codex (gpt-6-sol, 모델 출처 default)
# 이유: claude 쿨다운(리셋 2026-12-21 14:10 KST)
# 폴백: 없음
steward route report --cli claude --status ok   # 쿨다운 해제
```

쿨다운 규칙과 `--live --json` 형식은 [`routing.md`](routing.md#쿨다운과---live)에 있습니다.

### worker run

```sh
# worktree 안에서(또는 --dir로 지정) 헤드리스 워커 실행
steward worker run --cli claude --dir ~/work/steward-wt/fix-login -- claude -p "스펙대로 구현"
# steward: claude 한도 오류로 보고 2026-12-21 14:30 KST까지 쿨다운을 기록했습니다(감지한 줄: "...").
```

- **실행 제한:** 기록된 worktree(`steward wt create`로 만든 것) 안에서만 실행합니다. 메인 체크아웃, 기록 없는 worktree, git 밖에서는 실행 오류(1)입니다.
- **명령 제한:** `--` 뒤 명령은 경로 없이 실행 파일 이름만 적고, 그 이름이 `--cli` 값이거나 설정 `cliCommands`에 등록된 이름일 때만 실행합니다. 실행 파일은 PATH에서 찾습니다. 찾은 파일이나 심볼릭 링크 대상이 상태 폴더, `allowedWritePaths`, 저장소, worktree 폴더처럼 관리 세션이나 워커가 쓸 수 있는 곳에 있으면 거부합니다. 절대 경로, `sh -c ...`처럼 감싼 명령, 거부된 실행 파일은 사용법 오류(2)입니다. hook이 `steward` 명령을 모두 허용하므로, 이 제한이 없으면 관리 세션이 임의의 명령을 실행할 수 있습니다.
- **폴더 옵션 제한:** 워커가 확인한 worktree가 아닌 곳에서 일하지 않도록, 작업 폴더를 바꾸거나 다른 폴더를 여는 옵션은 사용법 오류(2)입니다. 대상은 codex의 `-C`·`--cd`·`--add-dir`, claude의 `--add-dir`입니다.
- **한계:** worker run은 샌드박스가 아닙니다. 워커가 실제로 무엇을 건드릴지는 프롬프트와 워커 CLI의 권한·샌드박스 설정이 정합니다. 위 제한은 실수로 메인 체크아웃에서 일하는 것을 막는 안전장치입니다.
- **한도 감지:** 출력은 그대로 보여 주고, 종료 코드가 0이 아닐 때만 stderr 끝부분(16KB)과 stdout 마지막 20줄을 정규식과 비교합니다. 기본 정규식은 `usage limit`, `rate limit`, `limit reached/exceeded`, `too many requests`, `429`, `quota exceeded/exhausted`입니다(대소문자 무시). 각 CLI의 실제 메시지를 확인하지 않고 넓게 잡은 값입니다.
- **감지 후 기록:** 한도 오류를 찾으면 기본 쿨다운(`cooldownMinutes`)을 기록합니다. 리셋 시각을 알면 `steward route report --reset`으로 고칩니다.
- **쿨다운 해제:** 헤드리스 실행이 성공하면 그 CLI의 쿨다운을 풉니다.
- **대화형 실행:** 출력이 실제 터미널(TTY)이면(`/dev/null`·파이프는 아님) 화면을 그대로 넘기고 감지하지 않습니다. 한도였다면 `route report`로 직접 기록합니다.
- **종료 코드:** 워커 명령의 종료 코드를 그대로 돌려줍니다(신호로 끝나면 128+번호). 기록에 실패해도 경고만 내고 종료 코드는 바꾸지 않습니다. 감지한 출력 줄은 화면에만 보여 주고 저장하지 않습니다.
- **환경 변수:** 워커에 넘기지 않는 변수가 두 종류 있습니다. 나머지(PATH, 인증, 사용자 설정)는 그대로 넘깁니다.
  - 저장소를 고르는 git 변수(`GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` 등): 확인한 worktree가 아닌 저장소를 건드리지 않게 합니다.
  - 관리 세션의 Claude Code 세션 식별 변수(`CLAUDECODE`, 세션 ID, 메시징 소켓·토큰 등): claude 워커가 중첩 실행으로 거부되지 않고, 관리 세션 정보가 워커로 새지 않게 합니다.
- **신호:** steward가 받은 SIGINT·SIGTERM·SIGHUP을 워커에 넘깁니다.
  - stdin이 터미널이 아닌 헤드리스 실행: 워커를 별도 프로세스 그룹으로 띄워 신호를 한 번만 넘깁니다.
  - 대화형 실행이나 stdin이 터미널인 실행: 워커가 터미널과 같은 그룹에 있어 Ctrl-C를 직접 받으므로 SIGINT는 다시 넘기지 않습니다. 이때 `kill -INT`로 steward에만 보낸 신호는 워커에 가지 않으니 SIGTERM을 쓰세요.

### review (리뷰 게이트)

```sh
steward review record --slug fix-login --cli claude --model opus      # 구현 모델 기록(alias → claude-opus-5-5)
steward review record --slug fix-login --cli codex --model gpt-6-sol  # 폴백하면 누적
steward review check --slug fix-login --cli agy --model agy-pro       # 리뷰 모델 확인
# 리뷰 게이트: 통과 (fix-login) / 불통과 → 종료 코드 5 / 판단 불가 → 4
cat review.md | steward review format                               # 꼭 고칠 것 / 개선할 것으로 정리
```

- **통과 조건:** 리뷰 모델이 기록된 **모든** 구현 모델과 다른 계열(`vendor`)이고, 구현 모델 중 가장 높은 등급(`tier`) 이상일 때만 통과합니다.
- **불통과:** 같은 계열이거나 등급이 낮으면 종료 코드 5입니다. 이런 확실한 위반이 있으면 등급표에 없는 모델이 섞여 있어도 5입니다.
- **판단 불가:** 위반은 없지만 리뷰 모델이나 구현 모델이 등급표에 없으면 종료 코드 4입니다.
- **기록:** 기록할 때 alias를 정식 이름으로 바꿉니다. 같은 CLI·모델은 한 번만 남습니다. `--new`는 이전 기록을 보관(`archived`)하고 새로 시작합니다. 같은 slug를 다른 작업에 다시 쓸 때 씁니다. 기록이 없는 slug를 `check`하면 실행 오류(1)입니다.
- **기본 등급표(초안):**

  | 모델 | 계열 | 등급 |
  | --- | --- | --- |
  | `claude-opus-5-5` | anthropic | 3 |
  | `gpt-6-sol` | openai | 3 |
  | `claude-sonnet-5-5` | anthropic | 2 |
  | `claude-haiku-5-5` | anthropic | 1 |

  agy는 실제 모델명이 정해지지 않아(`agy-run`은 실행 래퍼 이름) 넣지 않았습니다. 설정 `modelGrades`로 추가하세요.
- **`review format`:** stdin이나 `--file`로 받은 리뷰 결과를 정리합니다. 입력은 `## 꼭 고칠 것`·`## 개선할 것` 표제어(단계 무관)가 있는 Markdown이거나, `{"mustFix": [...], "improve": [...]}` JSON입니다. 다른 표제어 아래 내용과 "없음" 항목은 버리고, 출력을 다시 넣어도 결과는 같습니다. 모델을 호출하지 않습니다.

### worker (상태 추적)

```sh
steward worker add fix-login --cli claude            # steward wt create로 만든 worktree(slug 같음)에 연결
# 워커 fix-login를 진행 상태로 기록했습니다(claude, ...)
steward worker update fix-login --status review     # 상태 변경
steward worker update fix-login                     # 값 없이 부르면 갱신 시각만 바꿈(살아 있음 표시)
steward worker list                                 # 활성 개수와 목록
steward worker stale                                # 완료됐거나 2시간 넘게 갱신 없는 워커(목록만)
steward worker remove fix-login                     # 완료된 기록 삭제
```

- **상태:** `waiting`(대기), `running`(진행), `review`(리뷰), `blocked`(막힘), `done`(완료)가 있습니다. `workers.json`에 UTC로 저장하고 KST로 보여 줍니다.
- **상한:** 활성 상태(진행·리뷰·막힘) 개수가 `maxWorkers` 미만이면 `add`는 진행으로, 아니면 대기로 기록합니다. 개수 확인과 기록은 같은 잠금 안에서 하므로 동시에 `add`해도 상한을 넘지 않습니다.
- **올리기:** 대기에서 활성 상태로 올릴 때도 상한을 확인합니다. 자동으로 올리지 않고 `worker update`로 올립니다.
- **변경 규칙:** 완료에서 다른 상태로 되돌리거나 상한을 넘겨 올리려면 `--force`가 필요합니다. 없는 slug에 `update`하면 실행 오류(1)입니다.
- **같은 slug 다시 추가:** 이전 기록이 완료면 새 기록으로 바꾸고, 아니면 오류입니다. worktree는 `--worktree <경로>`로 지정할 수 있습니다. 지정하지 않으면 slug가 같은 `wt create` 기록을 씁니다.
- **stale:** 아무것도 종료하지 않습니다. `--idle 90m`처럼 기준을 바꿀 수 있고, 기본은 설정 `staleIdleMinutes`(120분)입니다. 대기 워커는 세션이 없으므로 넣지 않습니다.
- **worker run 연동:** 기록된 워커의 worktree에서 `steward worker run`을 실행하면 시작과 종료 때 갱신 시각이 바뀝니다.
- **remove:** 기록만 지우고 worktree와 세션은 그대로 둡니다. 완료가 아닌 기록은 `--force`가 필요합니다.

### wt

```sh
steward wt create fix-login              # ../<repo>-wt/fix-login 에 steward/fix-login 브랜치로 생성
steward wt list                          # 경로·브랜치·머지 여부·변경 유무·잠금·고아 표시
steward wt clean                         # dry-run(기본): 지울 목록과 사유만 출력
steward wt clean --apply                 # 조건을 모두 만족한 것만 삭제
```

공통 옵션: `--repo <경로>`(기본 현재 폴더), `--base <브랜치>`(기본 `origin/HEAD` → `main` → `master`), `--json`.

- slug는 소문자·숫자·하이픈만 쓰고, 하이픈으로 시작할 수 없으며 63자 이하입니다.
- 다른 worktree 안에서 실행해도 메인 저장소 기준 위치를 씁니다.
- `clean`은 아래를 **모두** 만족할 때만 삭제합니다.
  1. `steward/` 브랜치이고 메인 worktree가 아님
  2. 잠기지 않음(`git worktree lock`)
  3. 커밋하지 않은 변경이 없음(추적 안 된 파일 포함)
  4. 기본 브랜치(로컬 또는 `origin/<base>`)에 머지됨. 자동 `fetch`는 하지 않음
  5. 생성 후 커밋이 1개 이상 있었음. 막 만든 worktree는 기본 브랜치의 조상이라 머지된 것처럼 보이므로, 생성 시 기록한 base 커밋과 HEAD가 같으면 건너뜀(기록이 없으면 기본 브랜치 HEAD와 비교)
- 삭제는 `git worktree remove`(`--force` 없음)와 `git branch -d`(`-D` 아님)만 씁니다.
- 폴더가 사라진 `steward/` 고아 worktree는 `git worktree prune` 대상으로 표시하고 `--apply`에서 prune합니다. `git worktree prune`은 저장소 전체에 적용되므로 `steward/`가 아닌 고아가 있으면 prune하지 않습니다.
- 메인 worktree의 HEAD에 머지되지 않은 브랜치는 `git branch -d`가 거부하므로 dry-run에서도 건너뜀으로 표시합니다.
- 머지된 worktree의 ignored 파일(`.gitignore` 대상)은 `git worktree remove`가 함께 지우므로 dry-run 사유에 개수를 표시합니다.
- squash·rebase 머지는 브랜치 커밋이 기본 브랜치에 없어 항상 미머지로 보입니다(지우지 않는 쪽).

### hook

```sh
echo '{"tool_name":"Edit","tool_input":{"file_path":"/tmp/x.go"}}' | steward hook pre-tool-use
```

## Claude Code hook 연결

hook은 **관리 세션에만** 걸어야 합니다. 저장소의 `.claude/settings.json`에 넣으면 worktree의 워커 세션까지 막힙니다.
전용 설정 파일을 만들고 관리 세션만 `claude --settings <파일>`로 띄웁니다. 자세한 방법과 판정 규칙은 [`docs/claude-code-hook.md`](docs/claude-code-hook.md)를 보세요.

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "*", "hooks": [{ "type": "command", "command": "steward hook pre-tool-use || exit 2", "timeout": 10 }] }
    ]
  }
}
```

```sh
claude --settings ~/.config/steward/claude-settings.json
```

> **`|| exit 2`를 빼지 마세요.** Claude Code는 hook 종료 코드가 0·2가 아니면(명령을 못 찾음 127, 실행 권한 없음 126 등) 막지 않는 오류로 보고 도구를 **그대로 실행**합니다. `steward`가 PATH에 없거나 실행되지 않을 때도 차단되도록 실패를 종료 코드 2로 바꿉니다. 시간 초과도 같은 이유로 통과되므로 `timeout`을 너무 짧게 두지 마세요.

스킬은 `skills/steward/SKILL.md`를 Claude Code 스킬 폴더(예: `~/.claude/skills/steward/`)에 두어 사용합니다.

## 개발

```sh
make build       # bin/steward
make test        # go test -race ./...
make vet         # go vet ./...
make fmt         # gofmt -w .
make fmt-check   # gofmt -l . 결과가 비어 있는지 확인
make dist        # bin/steward-{darwin-arm64,darwin-amd64,linux-amd64,linux-arm64}
make clean       # bin 삭제
```

- 외부 모듈을 쓰지 않습니다(`go.mod`에 `require` 없음).
- `internal/worktree` 테스트는 `t.TempDir()`에 실제 git 저장소를 만들어 돌리므로 `git`이 필요합니다.
- 배정표를 바꾸면 `internal/route/route.go`를 고치고 `steward route --table --markdown` 출력으로 `routing.md`의 표를 바꿉니다. 둘이 다르면 테스트가 실패합니다.

hook 성능은 벤치마크로 확인합니다(목표: 바이너리 1회 실행 5ms 미만).

```sh
go test -run '^$' -bench . -benchtime=200x ./internal/hook/
```

`BenchmarkHookProcess`는 바이너리를 빌드해 프로세스 시작까지 포함한 시간의 중앙값(`median-ms`)을 보고합니다.

## 레포 구조

```
cmd/steward/        서브커맨드 분기
internal/config/    설정 로딩, 경로 결정
internal/state/     상태 파일 읽기·쓰기(flock + 원자적 쓰기)
internal/hook/      PreToolUse 판정
internal/route/     작업 유형별 CLI·모델 배정표
internal/worktree/  worktree 생성·목록·정리
skills/steward/     Chief of Staff 스킬
routing.md          배정표(사람이 읽는 기준)
scripts/install.sh  macOS·Linux 설치
docs/               설정 문서
```

## 원칙

- 외부 의존성을 추가하지 않습니다.
- 회사 코드·비밀값은 맥 로컬 밖으로 옮기지 않습니다.
- 변경은 PR과 merge commit으로만 반영합니다.

## 계획

| 단계 | 내용 |
| --- | --- |
| Phase 1 | `steward` 스킬, write 차단 hook, 정적 배정표(`routing.md`), worktree 생성·정리 |
| Phase 2 | 한도·리셋 기록 기반 자동 분산과 폴백, 리뷰 게이트 자동화, `herdr`·Slack 알림 |
| Phase 3 | 멀티 프로젝트 리드 계층, 작업 큐와 GitHub Issues 동기화 |
