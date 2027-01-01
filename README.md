# steward

에이전트 작업을 **관리만 하는 비서(Chief of Staff) 세션** 하나로 모아, 요청 접수·스펙 정리·모델 배정·워커 관리·보고 취합을 맡기는 개인용 도구입니다.
Go 표준 라이브러리만 쓰는 단일 바이너리 `steward`와 Claude Code 스킬(`skills/cos/SKILL.md`, 설치 이름 `cos`)로 구성됩니다.

## 구조

```mermaid
flowchart TD
    me([사용자]) --> slack[Slack 봇 / 터미널]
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
| `steward status` | 단일 터미널 상태 뷰. 확인 필요 항목·워커·세션 컨텍스트 사용량·CLI 쿨다운·worktree·최근 이벤트를 한 화면에 표시(별도 앱 불필요) |

## 기능

| 명령 | 하는 일 |
| --- | --- |
| `steward hook pre-tool-use` | Claude Code `PreToolUse` hook. 관리 세션의 쓰기 도구·쓰기성 Bash를 차단(허용 목록 방식, fail-closed) |
| `steward hook session-touch` | Claude Code `PostToolUse` hook. 판정·차단 없이, `steward`로 시작하는 Bash 명령을 쓴 세션을 hook 없는 관리 세션으로 `status`에 등록 |
| `steward route` | 작업 유형(`fix`·`impl`·`review`·`read`)별 CLI·모델·폴백 추천. `--live`는 쿨다운 중인 CLI를 건너뜀. 배정표는 [`routing.md`](routing.md) |
| `steward route report` | CLI 실행 결과(한도·리셋 시각)를 쿨다운 기록(`limits.json`)에 반영 |
| `steward wt` | 워커용 worktree 생성·목록·안전한 정리 |
| `steward worker start` | 워커 기록의 CLI·모델·worktree와 `notes/` 아래 지시문 파일로 워커를 띄움(헤드리스 또는 터미널 새 탭). 관리 세션이 사람 손 없이 쓰는 기본 경로 |
| `steward harness check` | 관리 세션이 읽는 지시(설치된 cos 스킬·`cos.local.md`·`--file` 문서)와 설정 파일에서 없는 `steward` 명령·플래그, 설정에 없는 키를 파일·줄과 함께 표시(읽기 전용, 경고만) |
| `steward task check` | `notes/<slug>/task.md` 지시문에 목표·범위·완료 기준·검증·멈출 조건이 있는지, 검증 명령이 허용 도구에 들어가는지 경고만 표시 |
| `steward worker run` | 기록된 worktree에서 워커 CLI를 실행하고, 헤드리스 실행의 한도 오류·모델 미지원 오류를 감지 |
| `steward-open` | (zsh) 관리 세션·대시보드·워커를 새 터미널 탭으로 여는 도우미. 터미널은 설정 `terminal`(기본 macOS Terminal.app)을 따름. 설정 `projects`가 있으면 등록된 프로젝트 루트와 메모 폴더를 관리 세션 `claude --add-dir`로 더함. `install.sh`가 함께 설치 |
| `steward review record\|check\|format` | 구현 모델 기록, 리뷰 모델이 다른 계열·동급 이상인지 확인(등급표), 리뷰 결과를 두 묶음으로 정리 |
| `steward review risk` | 워커 worktree 변경의 위험도(낮음·보통·높음)와 근거를 규모·테스트 변경·민감 경로 규칙으로 표시(표시만, 자동 머지 없음) |
| `steward worker feedback` | 사용자가 재지시·불수용·오작업을 지적한 것을 `user_feedback` 이벤트로 기록(자유 텍스트 없음, 기록 실패 시 1). [`docs/retro.md`](docs/retro.md) |
| `steward retro` | 재지시·불수용·오작업 신호를 explicit·inferred·운영 지표로 분류하고 원인 후보(관측 근거·반증 조건·개선 제안)를 표시. 기본 읽기 전용, `--dry-run` 미리보기, `--create-pr --repo`는 설정 `retro`를 통과한 저장소에만 개선안 Draft PR(머지 없음). [`docs/retro.md`](docs/retro.md) |
| `steward worker add\|update\|list\|stale\|remove` | 워커 상태(대기·진행·에이전트 리뷰·사람 리뷰·막힘·완료) 기록·조회, 동시 워커 상한 적용, 오래된 워커 목록 |
| `steward status` | 단일 터미널 대시보드(`--watch`), 한 줄 요약(`--compact`), 기계용 스냅샷(`--json`) |
| `steward repos` | 최근 작업한 저장소 목록. 관리 세션이 새 작업의 저장소를 고르게 할 때 후보로 씀 |
| `steward project list\|doctor\|launch-args` | 사용자가 설정 `projects`에 등록한 프로젝트 표시, 관리 세션이 경로를 읽고 쓸 때 막는 계층(steward 정책·CLI 작업 폴더·경로 오류) 진단, `steward-open`이 관리 세션 CLI에 더할 작업 폴더 출력 |
| `steward git` | 저장소 설정의 외부 프로그램(fsmonitor·외부 diff·textconv·filter·merge 드라이버·gpg.program·pager·man viewer·훅·원격 helper)을 끈 채로 git 조회(`status`·`diff`·`log`·`show`·`ls-files`·`rev-parse`). 관리 세션의 git 조회 경로 |
| 이벤트 로그 | 워커·한도·리뷰 게이트 이벤트를 상태 폴더의 `events.jsonl`에 자동 기록(메타데이터만) |
| Slack 알림(선택) | 워커가 완료·사람 리뷰·막힘으로 바뀌면 알림(에이전트 리뷰는 알리지 않음). 기본 꺼짐, `notify.allowedRepos`에 맞는 저장소만 |

## 설치

Go 1.23 이상이 필요합니다(`go.mod`는 `go 1.23`). macOS(arm64·amd64)와 Linux(amd64·arm64)를 지원합니다.

```sh
git clone https://github.com/nowgnas/steward.git
cd steward
./scripts/install.sh          # 또는 make install
```

- 기본 설치 위치는 `~/.local/bin/steward`(와 `~/.local/bin/steward-open`)입니다. `STEWARD_INSTALL_DIR`로 바꿀 수 있습니다. 같은 이름의 파일이 있으면 덮어씁니다.
- 스킬 `skills/cos/`는 `~/.claude/skills/cos/`에 설치합니다(`STEWARD_SKILL_DIR`로 변경). 내용이 다른 기존 파일은 같은 폴더에 `<파일>.bak.<시각>`으로 백업한 뒤 덮어씁니다.
- `./scripts/install.sh --dry-run`은 빌드도 쓰기도 하지 않고 설치 대상 경로만 출력합니다.
- 스킬과 `steward-open`의 원본은 이 저장소입니다. 설치된 사본을 고치지 말고 저장소를 고쳐 다시 설치합니다.
- 사용자별 규칙(보고 언어, 쓰는 도구 안내 등)은 설정 폴더(아래 설정 파일과 같은 폴더, 기본 `~/.config/steward/`)의 `cos.local.md`에 적습니다. 파일이 있으면 `install.sh`가 설치하는 `SKILL.md` 끝에 `## 로컬 규칙`으로 덧붙이고, 저장소의 스킬 원본은 바꾸지 않습니다. 이 파일을 고친 뒤에는 다시 설치합니다.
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
| `wtCleanDisposable` | 없음 | `wt clean`이 다시 만들 수 있는 ignored 항목(그대로 지움)으로 볼 이름·glob 목록. 기본 목록에 더합니다. 예: `["build", "dist"]`. 경로 구분자·빈 값·`*`처럼 모든 항목에 맞는 패턴은 설정 오류 |
| `worktreeBase` | `"remote"` | 생성 기준: `remote`(origin 최신 fetch) 또는 `local`(기존 로컬 우선). 다른 값은 설정 오류 |
| `maxWorkers` | `3` | 동시 워커 상한(1 이상, 권장 2~4). `steward worker add`가 진행·에이전트 리뷰·사람 리뷰·막힘 개수로 적용합니다 |
| `allowedTools` | 없음 | 관리 세션 hook이 추가로 허용할 도구 이름(워커 CLI에 넘기는 `workerAllowedTools`와 별개) |
| `allowedWritePaths` | 없음 | hook이 추가로 쓰기를 허용할 폴더. 설정 폴더나 상태 폴더(메모 폴더 밖)를 덮으면 설정 오류 |
| `allowedBashPrefixes` | 없음 | hook이 추가로 허용할 Bash 명령 접두어(단어 단위). 관리 세션은 `cd`가 막혀 있으므로, `go`·`make` 접두어는 첫 인자 `-C <폴더>`를 건너뛰고 맞춥니다: `["go test", "make test"]`면 `go -C <worktree> test ./...`·`make -C <worktree> test`도 허용됩니다(그 폴더가 `notes/`·`allowedWritePaths` 아래이거나 glob·`~user`·`..`를 쓰면 막음). 테스트는 워커가 바꾼 코드를 관리 세션 권한으로 실행한다는 뜻이라, `go`·`make` 같은 실행기로 시작하는 항목은 설정을 읽을 때마다 stderr에 경고가 나옵니다(동작은 막지 않음) |
| `managerCommands` | 없음 | hook이 추가로 허용할 명령과 하위 명령. `{"command", "subcommands"}` 목록이며 첫 인자가 `subcommands` 중 하나일 때만 허용합니다. `allowedBashPrefixes`와 달리 `cwd`와 경로 인자가 쓰기 허용 폴더 밖인지, 인자에 glob·`~user`가 없는지를 함께 검사합니다. 셸·간접 실행 명령(`bash`, `sudo`, `xargs` 등)과 hook이 따로 판정하는 `git`·`gh`·`steward`, 빈 `subcommands`는 설정 오류. 아래 가상의 `tasktool` 설정 예시 참고 |
| `workerWritableDirs` | 없음 | `worker start`가 codex·claude 워커에 `--add-dir`로 덧붙일 쓰기 허용 폴더. 항목마다 고정 경로 `{"path": "~/x"}`나 worktree에서 실행해 stdout 마지막 줄을 경로로 쓰는 명령 `{"command": ["도구", "인자"]}` 중 하나만 적습니다. 상태 폴더·설정 폴더와 겹치는 고정 경로는 설정 오류이고, 실행 때 찾은 경로가 겹치거나 저장소·worktree를 덮으면 경고 후 뺍니다. 아래 [worker start](#worker-start-관리-세션의-워커-띄우기) 참고 |
| `projects` | 없음 | 관리 세션이 실행 위치와 관계없이 읽고 관리 문서를 쓸 프로젝트. `{"id": "app", "path": "~/src/app", "taskWritePaths": ["docs/generated"]}` 항목의 배열이며(`taskWritePaths`는 선택: 워커 작업이 `worker add --write`로 요청할 수 있는 루트 기준 상대 폴더. `.`·`..`·`.git`·절대 경로는 설정 오류) 사용자만 설정 파일로 등록합니다(관리 세션은 설정 폴더에 쓸 수 없음). 아래 [project](#project-여러-프로젝트를-관리하는-관리-세션) 참고. `id`는 영문 소문자·숫자·하이픈(63자 이하), `path`는 절대 경로나 `~/` 경로. id·경로 중복, 서로 겹치는 경로, 루트·홈 자체, 설정 폴더를 품은 경로, 상태 폴더와 겹치는 경로는 설정 오류. 경로가 지금 없어도 설정 오류는 아닙니다(`project doctor`가 알림) |
| `cooldownMinutes` | `30` | 리셋 시각을 모르는 한도 기록의 쿨다운(분, 1 이상) |
| `models` | 없음 | `route --live`의 CLI별 모델 덮어쓰기. 예: `{"codex": "gpt-x"}`. 배정표의 기본 모델 이름은 예시라 계정에서 쓸 수 있는 모델로 바꿔 쓰세요 |
| `limitPatterns` | 아래 기본값 | `worker run`이 한도 오류로 볼 CLI별 정규식(Go RE2) 목록. 있으면 그 CLI의 기본값을 통째로 바꿈 |
| `staleIdleMinutes` | `120` | `worker stale`이 활성 워커를 오래된 것으로 보는 유휴 시간(분, 1 이상). `status`의 유휴 초과와 `no_output`(PID가 살아 있는 워커의 마지막 활동이 이 시간을 넘음) 기준이기도 합니다 |
| `modelGrades` | 아래 기본 등급표(예시) | `review check` 등급표. `{"name", "vendor", "tier", "aliases"}` 목록이며 같은 이름은 덮어쓰고 새 이름은 더함 |
| `cliCommands` | 없음 | `worker run`이 그 CLI로 인정할 실행 파일 이름(경로 아님). 예: `{"agy": "agy-run"}`. cursor는 설정이 없어도 `cursor-agent`를 씁니다 |
| `workerAllowedTools` | 아래 기본 목록 | `worker start`(headless)가 워커 CLI에 `--allowedTools`로 넘길 CLI별 목록. 지금은 `claude`만 받고, 기본은 기본 목록 교체(`replace`). `workerAllowedToolsMode`로 더하기(`extend`) 선택 가능. 예: `{"claude": ["Bash(npm test)", "Bash(git commit -m:*)"]}`. 형식이 깨진 항목(빈 항목·앞뒤 공백·`-`로 시작·쉼표·줄바꿈·제어 문자, 괄호가 맞지 않거나(`Bash(make test`) 닫는 괄호 뒤에 글자가 더 있는 항목(`Bash(ls)x`), 빈 목록, 모르거나 아직 지원하지 않는 CLI 키)만 설정 오류이고, 넓은 항목(셸 전체·git push·셸·인터프리터·네트워크 명령·앞이나 중간 와일드카드)은 허용하되 `worker start`가 경고합니다(아래 [worker start](#worker-start-관리-세션의-워커-띄우기)의 허용 도구 참고). 관리 세션 hook과는 관계없음 |
| `workerAllowedToolsMode` | `"replace"` | 전역 목록 적용 방식. `replace`는 기본 목록 교체, `extend`는 기본 목록 + 설정 목록(첫 등장 순서로 중복 제거). 다른 값은 설정 오류 |
| `workerAllowedToolsByRepo` | 없음 | `{"repo": "/src/projects/*", "mode": "extend", "claude": ["Bash(make e2e)"]}` 항목의 배열. 절대 경로 또는 glob 중 가장 긴 패턴 하나가 전역 규칙을 대신함. 항목의 `mode` 기본값도 `replace`. 상대 경로·잘못된 glob·지원하지 않는 CLI 키·잘못된 도구 목록은 설정 오류 |
| `reviewSensitivePathsByRepo` | 없음 | `{"repo": "/src/projects/*", "paths": ["internal/billing/**", "*.tf"]}` 항목의 배열. `review risk`·`status`·`review format --slug`가 기본 민감 경로에 **더해** 민감 경로로 볼 패턴(기본값을 끄지 않음). `repo`는 `workerAllowedToolsByRepo`와 같은 절대 경로 또는 glob이고, 맞는 항목을 모두 합칩니다. `paths`는 저장소 루트 기준 슬래시 경로 glob(슬래시 없으면 어느 폴더의 파일 이름에든 맞음, `**`는 0개 이상의 폴더). 상대 `repo`·빈 `paths`·잘못된 glob·절대 경로·`..`·역슬래시·제어 문자는 설정 오류 |
| `notify` | 꺼짐 | 선택적 Slack 알림. 아래 [Slack 알림](#slack-알림-선택) 참고 |
| `sessionLogRoots` | `{"claude": "~/.claude/projects", "codex": "~/.codex/sessions"}` | CLI별 세션 기록(transcript·rollout) 루트. 키는 `claude`·`codex`만 받고, 주지 않은 키는 기본값을 씁니다. steward는 이 루트 아래(심볼릭 링크를 푼 실제 경로 기준)의 기록만 엽니다. 루트·홈 자체는 설정 오류 |
| `contextWindows` | 없음 | 모델 이름(정확 일치)별 컨텍스트 창 크기(토큰, 양수). 기본 표·기록 값보다 우선합니다. 예: `{"claude-opus-5-5": 200000}` |
| `contextWarnPercent` | `60` | 이 사용률(%) 이상이면 `status`의 context를 노랑으로 표시(1~100) |
| `contextAttentionPercent` | `80` | 이 사용률(%) 이상이면 빨강으로 표시하고, 관리 세션은 Attention `context_high`로 올림(1~100, `contextWarnPercent` 이상이어야 함) |
| `terminal` | `"terminal"` | 기본 터미널 이름 또는 명령 템플릿 `{"command": [...]}`. 아래 [터미널 설정](#터미널-설정) 참고 |
| `terminals` | 없음 | 이름 → 내장 프리셋 이름 또는 명령 템플릿. 내장 이름은 재정의할 수 없습니다. |

### 터미널 설정

`worker start --mode terminal`과 `steward-open`은 선택한 터미널의 새 탭(창)을 엽니다. 우선순위는 `--terminal <이름>` > `STEWARD_TERMINAL` > 설정 `terminal` > macOS 기본 Terminal.app입니다. `steward terminal list`로 내장 프리셋과 설정 이름, 기본값을 확인합니다. 모르는 이름이나 설치되지 않은 앱은 오류로 끝납니다.

내장 프리셋(macOS)은 `terminal`(Terminal.app)과 `ghostty`(`/Applications/Ghostty.app`)입니다. 다음은 가상의 macOS 앱을 명령 템플릿으로 정의하는 예시입니다. 실행 파일 경로와 옵션은 사용하는 앱에 맞춥니다.

```json
{
  "terminal": "mine",
  "terminals": {
    "mine": { "command": ["/Applications/MyTerminal.app/Contents/MacOS/my-terminal", "--directory", "{dir}", "--title", "{title}", "/bin/zsh", "-lic", "{cmd}"] },
    "gh": "ghostty"
  }
}
```

제거된 프리셋 이름을 쓰던 설정은 `terminals`에 같은 이름의 템플릿을 정의하면 그대로 쓸 수 있습니다.

기존처럼 `terminal`에 프리셋 이름이나 명령 템플릿을 직접 적어도 됩니다. 템플릿은 셸 없이 인자별로 실행하며 `{dir}`, `{title}`, `{command}`(또는 `{cmd}`)를 치환합니다. 실행 파일은 이름이나 절대 경로여야 하며, 관리 세션·워커가 쓸 수 있는 폴더 안의 실행 파일은 거부합니다.

자리표시자는 셸·AppleScript 문자열 안에 넣지 말고 독립 인자로 쓰세요. 인용 처리된 자리표시자(예: `{cmd:sh}`) 지원은 후속 과제입니다.

```sh
steward worker start fix-login --prompt-file fix-login/task.md --mode terminal --terminal mine
steward terminal launcher --terminal mine --title example --dir /absolute/repo -- 'steward status --watch'
steward-open --terminal mine /absolute/repo
steward-open worker fix-login --prompt-file fix-login/task.md --terminal mine
```

`steward terminal launcher`는 실행할 명령을 인자마다 NUL로 끝내 출력하며, `steward-open`이 이를 받아 실행합니다.

추가 도구의 관리 명령과 워커 쓰기 경로가 필요하면 다음처럼 설정합니다(가상의 도구 이름).

```json
{
  "managerCommands": [
    { "command": "tasktool", "subcommands": ["status", "list", "verify"] }
  ],
  "workerWritableDirs": [
    { "command": ["tasktool", "state", "path"] }
  ]
}
```

경로 값은 절대 경로나 `~/`로 시작해야 합니다. 상태 파일에는 브랜치·경로·커밋 SHA 같은 메타데이터만 기록하고 코드 본문은 저장하지 않습니다.
상태 파일에는 저장소의 절대 경로가 들어가 비공개 프로젝트 이름이 남을 수 있으므로, 상태 폴더는 백업·클라우드 동기화 대상에 넣지 마세요.

## 사용법

종료 코드는 성공 0, 실행 오류 1, 사용법 오류 2, 사용 가능한 CLI 없음 3(`route --live`), 판단 불가 4·검사 불통과 5(`review check`)입니다. 사람용 출력은 한국어이고, `--json`을 주면 기계용 JSON을 출력합니다.

### route

```sh
steward route --task impl
# 작업: impl (구현)
# 추천: claude (claude-opus-5-5)
# 폴백: 1. codex (gpt-6.1-sol)

steward route --task impl --json
# {"task":"impl","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6.1-sol"}]}

steward route --task review --impl codex   # 구현이 codex였으면 리뷰는 claude
steward route --table                      # 전체 배정표
steward route --table --markdown           # routing.md와 같은 표

steward route report --cli claude --status limited --reset 2026-12-21T14:10:00+09:00
# claude 쿨다운 기록: 2026-12-21 14:10 KST까지
steward route --task impl --live
# 작업: impl (구현)
# 추천: codex (gpt-6.1-sol, 모델 출처 default)
# 이유: claude 쿨다운(리셋 2026-12-21 14:10 KST)
# 폴백: 없음
steward route report --cli claude --status ok   # 쿨다운 해제
```

쿨다운 규칙과 `--live --json` 형식은 [`routing.md`](routing.md#쿨다운과---live)에 있습니다.

### status (단일 터미널 상태 뷰)

별도 앱 없이 터미널 하나에서 전체 상태를 봅니다. 상태 파일과 git만 읽고 상태 데이터는 바꾸지 않습니다(읽기용 잠금 파일만 만들 수 있습니다).

```sh
steward status                      # 한 번 출력
steward status --watch              # 실시간 대시보드(2초마다 갱신, Ctrl+C로 종료)
steward status -w --all             # Done 워커를 펼친 채 시작
steward status -w --interval 5s     # 갱신 주기 변경
steward status --compact            # 한 줄 요약(프롬프트·tmux 상태줄·터미널 상단용)
# steward | attention 1 | workers 3(Running1 Agent-review1 Human-review1) | CLI: claude✓ codex✗(14m) agy✓ | wt 2 | ctx 72%
steward status --json               # 기계용 스냅샷
steward status --repo ~/src/app --events 20
```

| 옵션 | 설명 |
| --- | --- |
| `--watch`, `-w` | 실시간 대시보드. stdout이 터미널이면 대체 화면을 쓰고 커서를 숨긴 뒤, 끝날 때(Ctrl+C·SIGTERM) 원래 화면과 커서를 되돌리고 종료 코드 0으로 끝납니다. 터미널이 아니면 프레임을 차례로 출력합니다 |
| `--interval <기간>` | `--watch` 갱신 주기(기본 `2s`). 0 이하·형식 오류는 사용법 오류(2) |
| `--all` | `--watch` 키 입력 모드에서 Done 워커를 펼친 채 시작합니다(기본은 접음). `--watch` 없이 쓰면 사용법 오류(2) |
| `--compact` | 한 줄 요약. 비율을 계산한 관리 세션이 있으면 끝에 `ctx 72%`(여러 개면 가장 높은 값)를 붙입니다. `--json`·`--watch`와 함께 쓸 수 없습니다 |
| `--json` | `version`(1), `generatedAt`(UTC RFC3339), `attention`, `workers`, `sessions`, `clis`, `repo`, `worktrees`, `events`, `errors`를 담은 스냅샷. 이벤트는 최신순입니다. `sessions[]`는 `role`, `slug`, `cli`, `model`, `sessionId`, `contextTokens`, `contextWindow`, `percent`, `lastActive`, `transcriptPath`(홈은 `~`로 줄임)이고, 모르는 값은 `null`(문자열은 빈 값)입니다. `workers[].silentSeconds`는 이번 실행의 headless 로그가 있는 생존 워커의 마지막 활동 뒤 경과 초, `workers[].silent`는 그 값이 `staleIdleMinutes`를 넘었는지(`no_output`)입니다(해당 없으면 생략). `workers[].lastRun`은 마지막으로 끝난 실행의 종료 코드(`exitCode`)와 작업 결과(`result`: `done`·`partial`·`blocked`·`missing`·`invalid`·`unchecked`, 이유·남은 일·근거. `reason`·`remaining`·`evidence`는 워커가 쓴 원문(정리·마스킹만 거침)이라 신뢰하지 않는 데이터이고, `attention[].message`에는 라벨·인용으로 감싸 실림)이고, `workers[].runNeedsCheck`는 그 결과가 `run_result` 확인 필요인지입니다(이 기능 전 기록에는 없음) |
| `--no-color` | 색상 끔. stdout이 터미널이 아니거나 `NO_COLOR` 환경 변수가 있으면 자동으로 끕니다 |
| `--width <칸>` | 화면 폭. 주지 않으면 터미널 열 수(`--watch`는 창 크기가 바뀌면 다음 프레임부터 따름), 터미널이 아니면 `COLUMNS`, 그것도 없으면 100. 60보다 좁게는 그리지 않습니다 |
| `--repo <경로>` | worktree를 볼 저장소(기본 현재 폴더). git 저장소 밖이면 실패하지 않고 "Not inside a git repo"로 표시합니다 |
| `--events <N>` | 최근 이벤트 수(기본 10, 0이면 표시 안 함, 음수는 사용법 오류) |

화면 구성(화면 글자는 영어로 출력합니다):

1. **머리글** — 현재 시각(KST), `--watch`면 갱신 주기와 종료 안내
2. **Attention(확인 필요)** — 사람이 볼 항목을 맨 위에 모읍니다: 막힘, 아직 열린 리뷰 게이트 불통과·판단 불가(아래 "리뷰 게이트 Attention"), 기록된 PID의 프로세스가 없음(worker run 비정상 종료), 유휴 초과(활성 상태인데 `staleIdleMinutes` 넘게 갱신 없음, PID가 살아 있으면 제외), 출력 없음(`no_output`: PID는 살아 있지만 `worker start` headless 로그 `logs/<slug>.log`의 마지막 출력과 워커에 기록된 세션 id의 세션 기록 중 최근 활동이 `staleIdleMinutes` 넘게 없음. 멈춤 의심. 실행 중 상태 변경·세션 id 기록으로 바뀌는 워커 갱신 시각은 활동으로 보지 않음. 로그의 마지막 `worker start` 줄 뒤에 `종료 코드` 줄이 있거나 시작 줄이 워커 기록 생성보다 먼저면 같은 slug 이전 실행의 로그로 보고 판단하지 않음), 마지막 실행 결과 확인 필요(`run_result`: 헤드리스 실행이 완료 보고 없이 끝남. 결과 줄 없음·형식 오류·부분 완료·막힘 보고·완료 보고지만 비0 종료·근거 대조 불일치(아래 worker run의 "근거 대조"). 대화형 실행, 완료·막힘 상태 워커, 다시 실행 중인 워커, 실행 뒤 `worker update --status`로 사람이 상태를 정한 워커, 이 기능 전 기록(`lastRun` 없음)은 올리지 않음), 사람 리뷰 대기(`review`. 에이전트 리뷰 `reviewing`은 에이전트가 일하는 중이라 올리지 않음. 아래 줄에 `risk high (score 10): hook 2, CI/infra 1`처럼 변경 위험도와 이유를 붙이고 `--json`에는 `attention[].risk`(`low`·`medium`·`high`·`unknown`)·`riskReason`으로 넣음. worktree 기록은 `review risk`와 같은 기준으로 고르고, 변경은 동시에 4개 worktree까지만 읽고, 워커당 3초(차례가 온 뒤부터) 안에 변경을 읽지 못하거나 worktree 기록이 없거나 gitdir 구조 확인에 실패하면 `risk unknown`이고 status는 실패하지 않음. `--watch`는 결과를 15초 재사용), 인계 메모 충돌(`handoff`: 대체된 결정을 따르는 항목·겹친 slug·여러 작성자. 아래 "인계 메모 충돌 검사"), 관리 세션 컨텍스트 사용률이 `contextAttentionPercent` 이상(`context_high`, 다음 할 일 "인계 메모를 갱신하고 새 관리 세션을 여세요". 워커는 올리지 않음), 상태 파일 읽기 오류. 항목마다 아래 줄에 `→ 다음 할 일`(실행할 명령)을 붙입니다. 예: 판단 불가면 등급표에 없는 구현 모델 이름, 사람 리뷰 대기면 저장된 리뷰 결과 메모(`notes/<slug>-review.md`)
3. **Workers(워커)** — slug, 상태, CLI(모델), 경과 시간, PID와 생존 여부(신호 0으로 확인), worktree 경로(홈은 `~`로 줄임). 브랜치는 `steward/<slug>`가 아닌 워커가 있을 때만 열로 보여 줍니다. 상태 폴더 `notes/`에 `<slug>.md`·`<slug>-*.md` 메모가 있으면 표 아래에 보여 줍니다(`--json`의 `workers[].notes`, `notesDir`)
4. **Sessions(세션 컨텍스트)** — 관리 세션과 완료되지 않은 워커의 컨텍스트 사용량. 열은 role(`manager`·`worker`), slug(관리 세션은 작업 폴더 이름), CLI, context, last active입니다. 아래 [세션 컨텍스트](#세션-컨텍스트-sessions) 참고
5. **CLI usage · cooldown** — claude·codex·agy·cursor의 모델(설정 `models` 반영), 가능/쿨다운, 남은 시간, 해제 시각(KST)
6. **Git worktrees** — 현재 저장소의 `steward/` worktree, 정리 가능 여부(`wt clean` dry-run과 같은 판단), 경로, 사유
7. **Recent events(최근 이벤트)** — `events.jsonl`의 최근 N건(KST 시각, 종류, slug, 요약)

#### 리뷰 게이트 Attention

Attention은 지금 조치할 일만 보여 줍니다. slug별 마지막 `review check` 판정이 불통과·판단 불가이면 아래처럼 판단하고, 판정 자체(이벤트 이력)는 그대로 둡니다. 닫힌 판정도 통과로 바뀌지 않습니다.

| 판정 뒤 상황 | Attention | `status --json` `reviewGates[].closed` |
| --- | --- | --- |
| 같은 slug에 통과 판정 | 빠짐 | (목록에 없음) |
| 워커 기록이 있고 done이 아님(활성 작업) | 올림(시간이 지나도 유지) | `""` |
| 판정 뒤 `worker update --status done --force`로 done이 됐고 지금도 done(열린 게이트가 있으면 `--force` 없는 done은 거부, 아래 worker "done 전환") | 빠짐 | `worker_done` |
| `worker remove`로 기록을 지움 | 빠짐 | `worker_removed` |
| 지운 뒤 같은 slug로 새 워커를 만듦 | 빠짐(이전 작업의 판정을 새 작업에 붙이지 않음) | `superseded` |
| 사람이 `steward review dismiss --slug <slug> --reason <사유>`로 재리뷰하지 않기로 정함 | 빠짐 | `dismissed`(사유는 `reason`) |
| 워커 기록도 정리 이벤트도 없음(등록 없이 `review check`만 쓴 경우·예전 데이터) | 판정 뒤 24시간 동안만 올림 | `""`, 지나면 `expired` |

판정과 그 뒤 정리 이벤트는 이벤트 로그가 돌아가도 `review-gates.json`에 남아 위 판단에 그대로 쓰입니다(아래 [이벤트 로그](#이벤트-로그-eventsjsonl)). 이 기능 전에 이미 지워진 판정은 되살리지 않습니다. 단, 다시 열릴 수 없게 닫힌 판정(`dismissed`·`worker_removed`·`superseded`)은 닫힌 지(`closedAt`) 90일이 지나면 그 뒤 로그가 돌아갈 때 `review-gates.json`에서 지워져 `status --json`의 `reviewGates`에서 빠지고, 그 slug에 `review dismiss`를 하면 "이미 닫혀 있습니다" 대신 "닫을 리뷰 게이트 불통과·판단 불가 판정이 없습니다"로 실패합니다(종료 코드는 같이 1). 열린 판정과, 워커를 done에서 되돌리거나 같은 slug로 워커를 등록하면 다시 열리는 `worker_done`·`expired`는 기간과 상관없이 지우지 않습니다.

이벤트 로그나 `review-gates.json`을 읽지 못하거나(손상·모르는 버전) 손상돼 옮긴 `review-gates.json.corrupt-<시각>`이 남아 있으면 빠진 판정이 있을 수 있어, `review_gate` 항목이 없어도 열린 게이트가 없다는 뜻이 아닙니다. 이때 Attention에 `review gate unknown`(`review_gate_unknown`, slug 없음)을 올리고 `--json`에 `reviewGatesUnknown: true`를 넣습니다(원인은 `errors`). 옮긴 파일은 내용을 확인한 뒤 지우면 표시가 사라집니다. `review dismiss`도 이때는 판정을 찾지 않고 실행 오류(1)로 멈춥니다.

- done 전환은 상태가 실제로 바뀐 `worker_updated` 이벤트로 봅니다. 이미 done인 워커를 같은 상태로 갱신(메모 등)해 갱신 시각만 바뀐 것은 done 전환이 아닙니다.
- 판정 뒤 같은 slug에 새 불통과·판단 불가가 나오면 그 판정을 새로 봅니다(그 전의 dismiss·done은 적용하지 않음). done 뒤에 다시 한 `review check`가 불통과면 다시 올립니다.
- 워커 기록 생성 시각만으로는 slug 재사용으로 보지 않습니다(워커 등록 전에 `review check`를 했을 수 있어 활성 경고를 숨기게 되므로). 재사용은 판정 뒤 `worker remove` 이벤트와 그 뒤에 만든 기록으로만 봅니다.
- 24시간 안에 닫힌 판정은 Attention 아래에 `Review gates closed without passing: <slug> (failed, worker done) · …` 한 줄로 보입니다. Attention 수(`status --compact`의 `attention N`, `--json`, `--watch`)에는 들지 않습니다.
- `worker update --status done`과 `worker remove`는 워커 기록만 바꿉니다. worktree와 미커밋 변경은 그대로 남습니다(`wt clean`이 따로 판단).

#### `--watch` 키 (스크롤·Done 접기·IDE로 열기)

stdout과 stdin이 모두 터미널이면 키 입력을 받습니다. 화면보다 긴 대시보드는 터미널 높이만큼 잘라 보여 주고, 아래나 위에 더 있으면 마지막 행에 `↑ 3 · ↓ 12 more lines · …` 안내를 붙입니다. 이 모드에서는 터미널의 자동 줄바꿈을 꺼서 대시보드 한 줄이 화면 한 행이 됩니다(폭보다 긴 줄은 화면 끝에서 잘림).

| 키 | 동작 |
| --- | --- |
| `j`·`↓` / `k`·`↑` | 한 줄 아래 / 위 |
| `space`·`PgDn` / `b`·`PgUp` | 한 화면 아래 / 위 |
| `g`·`Home` / `G`·`End` | 처음 / 끝 |
| `d` | Done 워커 펼치기 / 접기. 기본은 `Done N collapsed · press d to expand` 한 줄로 접고, 활성 워커(Running·Reviewing·Review·Blocked·Waiting)는 항상 보여 줍니다 |
| `o` | worktree를 IDE로 열기 메뉴(아래) |
| `q`·Ctrl+C | 종료 |

`o`를 누르면 대시보드에 등록된 워커의 worktree 목록이 나옵니다. `j`·`↓` / `k`·`↑`로 고르고 `Enter`를 누른 뒤, 이어서 나오는 IntelliJ IDEA·Rider·Cursor 중 하나를 같은 키로 고르면 그 워커에 기록된 worktree 폴더를 엽니다. `Esc`나 `q`는 메뉴만 닫고 대시보드로 돌아갑니다(Ctrl+C는 메뉴에서도 종료). 결과(`Opened job in Cursor (…)` 또는 실패 이유)는 대시보드 맨 위 한 줄에 보이고 다음 키를 누르면 사라집니다. 열 대상이 하나도 없으면 메뉴 대신 `No worker worktrees to open.`을 보여 줍니다.

- **목록:** 한 줄에 워커 이름, 상태, 저장소 이름(워커 기록의 저장소 루트 폴더 이름), worktree 경로를 보여 줍니다. 진행 중인 워커가 먼저, 같은 묶음 안에서는 최근 갱신 순입니다. 워커 기록을 쓰므로 `--repo`나 현재 폴더와 상관없이(Git 저장소 밖에서 띄워도) 여러 저장소의 워커를 한 메뉴에서 고를 수 있습니다.
- **완료 워커:** Done 워커도 worktree 폴더가 남아 있으면 목록에 나오고 열 수 있습니다(대시보드에서 Done을 접어 두었어도).
- **같은 worktree:** 구현·리뷰 워커처럼 같은 폴더를 쓰는 워커는 한 줄로 묶어 `impl + impl-review`, `running·reviewing`처럼 보여 줍니다.
- **열 수 없는 항목:** worktree가 기록되지 않았거나(`no worktree recorded`) 폴더가 없어진(`worktree folder is gone`) 워커도 이유와 함께 목록에 보입니다. 고르면 `Cannot open <slug>: <이유>`가 안내 줄 위에 보이고 메뉴에 머뭅니다(화면이 낮아 자리가 없으면 다음 키를 누를 때까지 안내 줄 대신 보임). 폭이 좁으면 이유를 남기고 경로를 먼저 줄이며, 그래도 모자라면 저장소 칸, 그다음 상태 칸을 뺍니다.
- **워커가 없는 worktree:** 현재 저장소(`--repo` 또는 현재 폴더)의 Git worktrees 표에 있는 `steward/` worktree 중 워커에 등록되지 않은 것은 상태 `no worker`로 목록 끝에 붙습니다. 이전처럼 `wt create`만 한 worktree도 열 수 있습니다.

- **실행 방식:** PATH에서 명령을 차례로 찾아 `<명령> <worktree 경로>`로 실행합니다. IntelliJ IDEA는 `idea`·`idea.sh`·`intellij-idea-ultimate`·`intellij-idea-community`, Rider는 `rider`·`rider.sh`, Cursor는 `cursor`입니다. JetBrains Toolbox의 Shell scripts, IDE의 Tools > Create Command-line Launcher, Cursor의 `Install 'cursor' command`로 만든 명령이 여기에 해당합니다.
- **macOS:** 명령이 없으면 `open -a`로 앱을 엽니다(IntelliJ IDEA는 `IntelliJ IDEA`·`IntelliJ IDEA Ultimate`·`IntelliJ IDEA CE` 순, `Rider`, `Cursor`). Linux는 명령이 PATH에 있어야 합니다.
- **다음 후보로 넘어가는 경우:** 실행 파일을 띄우지 못했을 때(깨진 shim, 권한 오류)와 `open -a`가 앱을 찾지 못했을 때(`Unable to find application`)뿐입니다. 앱이 실행된 뒤 실패하면 다른 앱을 열지 않고 그 이유를 보여 줍니다.
- 앱은 터미널과 떼어(새 세션, stdin·stdout은 `/dev/null`) 띄우므로 대시보드를 끝내도 계속 떠 있습니다. stderr는 만들자마자 지운 임시 파일로 받아, 1.5초 안에 실패로 끝나면 그 마지막 줄을 안내 줄에 보여 줍니다(지운 파일이라 남지 않고, 계속 떠 있는 앱의 stderr 출력은 그 앱이 끝날 때 사라집니다). 앱 창이 실제로 열렸는지는 확인하지 않습니다.
- 안내 줄은 화면 폭에 맞춰 줄바꿈하고, 안내가 생기면 스크롤을 맨 위로 돌려 보이게 합니다. 메뉴는 화면 높이·폭에 맞춰 항목을 잘라 보여 주고(긴 경로는 앞쪽을 줄임), `space`·`PgDn` / `b`·`PgUp`은 한 화면씩, `g`·`G`는 처음·끝으로 움직입니다.

- 스크롤 위치는 갱신(`--interval`)·`d` 뒤에도 유지하고, 대시보드가 짧아지면 볼 수 있는 끝으로 맞춥니다. 창 크기가 바뀌면(SIGWINCH) 바로 다시 그립니다.
- 키 입력 동안 터미널 입력을 한 글자 모드(줄 단위 입력·메아리 끔)로 바꾸고, 끝날 때(`q`·Ctrl+C·SIGTERM·패닉) 입력 모드·자동 줄바꿈·커서·원래 화면을 되돌립니다. Ctrl+C는 계속 신호로 처리합니다.
- stdin이 터미널이 아니거나(파이프) stdout이 터미널이 아니면 키를 받지 않고 지금처럼 프레임 전체를 그립니다. 한 번 출력(`status`)과 `--json`·`--compact`는 Done을 접지 않습니다.

글자는 자르지 않습니다. 표의 마지막 열과 다음 할 일 줄이 화면 폭을 넘으면 공백이나 `/` 뒤에서 끊어 그 열 위치에 맞춰 다음 줄로 이어 씁니다.

상태 파일 하나가 손상돼도 화면은 멈추지 않고 Attention에 `state error`로 표시합니다(파일은 옮기지 않음).

tmux 상태줄 예시:

```sh
set -g status-right '#(steward status --compact --no-color)'
set -g status-interval 10
```

#### 세션 컨텍스트 (Sessions)

```
■ Sessions (3) ──────────────────────────────────────────
  role     slug       CLI     context                         last active
  manager  steward    claude  [████████░░] 85% (170k/200k)    2m ago
  worker   fix-login  claude  [██████░░░░] 62% (124k/200k)    5m ago
  worker   ui         cursor  unknown                         -
```

hook 없이 연 관리 세션([session-touch](#hook-없는-관리-세션-등록session-touch)으로 등록)은 role 칸에 `manager (no hook)`으로 보입니다.

- **관리 세션**: `steward hook pre-tool-use`가 도구 호출마다 입력의 `session_id`·`transcript_path`·`cwd`를 상태 폴더의 `sessions.json`에 남깁니다. `transcript_path`가 claude 세션 기록 루트(`sessionLogRoots.claude`) 아래일 때만 남기고, 같은 세션은 60초 안에 다시 쓰지 않으며, 잠금을 못 잡으면 기다리지 않고 건너뜁니다. 기록 실패는 hook 판정과 종료 코드에 영향을 주지 않고, hook은 기록 내용을 읽지 않습니다. `status`는 `lastSeen`이 30분 안인 관리 세션만 최근 순으로 보여 줍니다.
- **hook 없는 관리 세션**: `steward hook session-touch`(PostToolUse)는 같은 검증(세션 id 형식, 기록 루트 아래 transcript, 절대 경로 cwd)을 거쳐 `"enforced": false`로 남깁니다. 같은 세션이 `pre-tool-use`로도 기록되면 한 줄로만 보이고, 마지막 enforced 기록이 2분(`SessionTouchInterval`의 두 배) 안이면 session-touch는 그 기록을 덮지 않습니다. 그보다 오래된 enforced 기록에 session-touch가 오면(예: `steward-open`으로 연 세션을 hook 없이 `claude --resume`으로 이어 연 경우) hook 없는 세션으로 바꿉니다. 진행 중인 워커의 세션(워커 기록의 `session`과 같은 id, worktree 안의 cwd)은 등록하지 않습니다. `enforced` 필드가 없는 예전 기록은 enforced로 읽습니다. 컨텍스트 사용률·색·`context_high`는 hook 세션과 같게 적용하고, 표의 role은 `manager (no hook)`, `--compact`는 사용률 뒤 `no-hook`(예: `ctx 85% no-hook`), `--json`은 세션의 `enforced`(관리 세션 `true`/`false`, 워커 `null`)로 구분합니다.
- **워커 세션**: 완료가 아닌 워커마다 worktree 경로로 기록을 찾습니다. 워커 기록에 `session`이 있으면 그 id의 기록을 먼저 찾습니다. `worker start`가 띄운 claude·codex 워커는 `session`이 자동으로 기록되므로(아래 [worker start](#worker-start-관리-세션의-워커-띄우기)의 세션 id) 추정 없이 그 세션의 기록을 읽습니다. id가 없거나 그 기록을 못 찾으면 아래처럼 worktree 기준으로 추정합니다.
  - claude: `<claude 루트>/<worktree 경로의 영문·숫자 밖 글자를 -로 바꾼 이름>/` 아래 `<session>.jsonl`, 없으면 가장 최근 `.jsonl`(예전 서브에이전트 파일 `agent-*.jsonl`은 제외)
  - codex: `<codex 루트>/YYYY/MM/DD/rollout-*.jsonl` 중 최근 7일 폴더에서 파일 이름이 `-<session>.jsonl`로 끝나거나 첫 줄 `session_meta.id`가 `session`인 파일, 없으면 첫 줄 `session_meta.cwd`가 worktree인 가장 최근 파일
  - agy·cursor: `unknown`
- **읽는 값**: 기록 끝 256KB만 읽어 claude는 마지막 assistant 줄의 `usage`(`input_tokens + cache_read_input_tokens + cache_creation_input_tokens`)와 모델, codex는 마지막 `token_count`의 `last_token_usage.input_tokens`와 `model_context_window`를 씁니다. 깨진 줄은 건너뜁니다. 메시지 본문은 화면·`--json`·상태 폴더 어디에도 옮기지 않습니다(숫자·모델 이름·시각·`~`로 줄인 경로만).
- **창 크기**: 이름 끝 `[1m]`(워커 기록의 모델 포함)이면 1,000,000 → 설정 `contextWindows`(모델 이름 정확 일치) → codex는 기록의 `model_context_window` → claude 기본 표(200,000 토큰으로 확인된 `claude-opus-4-6`·`claude-opus-4-5`·`claude-opus-4-1`·`claude-opus-4`·`claude-sonnet-4-6`·`claude-sonnet-4-5`·`claude-sonnet-4`·`claude-haiku-4-5`·`claude-3-7-sonnet`·`claude-3-5-sonnet`·`claude-3-5-haiku`·`claude-3-opus`·`claude-3-haiku`, 날짜 접미사 포함) 순입니다. 토큰 수로 창 크기를 추정하지 않습니다(1M 창 세션은 모델 이름에 `[1m]`을 붙이거나 `contextWindows`로 지정). 표에 없는 모델은 추정하지 않고 토큰 수만 보여 주므로(`124k`), 비율이 필요하면 `contextWindows`에 넣습니다.
- **색**: `contextWarnPercent`(기본 60%) 이상 노랑, `contextAttentionPercent`(기본 80%) 이상 빨강. 관리 세션이 `contextAttentionPercent` 이상이면 Attention `context_high`도 올립니다. 기록을 못 찾으면 `unknown`입니다.
- **`--watch`**: 기록 파일의 크기와 수정 시각이 지난 프레임과 같으면 다시 읽지 않습니다.
- **보안**: 기록 파일은 `sessionLogRoots` 루트 아래(심볼릭 링크를 푼 실제 경로 기준)일 때만 엽니다. `sessions.json`의 경로가 루트 밖을 가리키면 `unknown`으로 표시합니다.

### 이벤트 로그 (events.jsonl)

steward 명령이 상태 폴더의 `events.jsonl`에 한 줄씩 자동으로 남깁니다(`flock` 잠금, 쓰기 배타·읽기 공유, 권한 600).

```json
{"version":1,"at":"2026-12-21T05:00:00Z","type":"worker_updated","slug":"fix-login","cli":"claude","status":"review","detail":"에이전트 리뷰 → 사람 리뷰"}
```

| 종류 | 기록하는 곳 |
| --- | --- |
| `worker_added`, `worker_updated`, `worker_removed` | `worker add`·`update`·`remove` |
| `worker_run_started`, `worker_run_completed`, `worker_run_failed` | `worker run` 시작·종료(프로세스 종료 코드 0이면 completed, 그 밖은 failed. `detail`에 종료 코드와 헤드리스 실행의 작업 결과: `exit code 0 · result missing`). completed는 작업 완료가 아닙니다 |
| `cli_limited`, `cli_recovered` | `route report`, `worker run`의 한도 감지·쿨다운 해제 |
| `review_recorded`, `review_passed`, `review_failed`, `review_unknown` | `review record`·`check` |
| `user_feedback` | `worker feedback`(`kind`: redo·reject·wrong, `detail`: `category <값>`) |
| `notify_sent`, `notify_failed` | Slack 알림 결과 |

- 메타데이터(slug·CLI·상태·짧은 요약)만 씁니다. 소스 코드, 워커 출력(한도 감지 줄 포함), 토큰, 로컬 경로는 넣지 않습니다.
- 워커 관련 이벤트에는 워커 저장소 `origin`을 정규화한 `repo`(`host/owner/repo`, 예: `github.com/owner/repo`)를 붙입니다(github.com이면 owner·repo를 소문자로). 원격이 없으면 비우고, 로컬 경로로 대신하지 않습니다. 선택 필드라 이전 로그와 호환됩니다. `steward retro`가 저장소별 집계에 씁니다.
- 이벤트 기록에 실패해도 경고만 내고 명령 결과는 바꾸지 않습니다.
- 읽을 때 해석할 수 없는 줄은 건너뜁니다. 1MB를 넘으면 `events.jsonl.1`로 돌리고(한 세대만 남김) 새로 씁니다.
- 돌릴 때 지워지는 세대에서 리뷰 게이트 판정에 필요한 이벤트(slug별 마지막 불통과·판단 불가 판정과 그 뒤의 `review_dismissed`·`worker_removed`·done 전환 `worker_updated`)만 상태 폴더 `review-gates.json`(같은 잠금, 원자적 쓰기, 권한 600)으로 옮깁니다. 그래서 판정 뒤 로그가 여러 번 돌아가도 리뷰 게이트와 `review dismiss`는 같은 결과를 냅니다(최근 이벤트·`report`·`retro`는 이 파일을 읽지 않음). 통과한 slug는 옮기지 않고, dismiss된 판정은 판정과 dismiss만, 이벤트는 판정에 쓰는 필드만 남깁니다. 다시 열릴 수 없게 닫힌 판정(`dismissed`·`worker_removed`·`superseded`)만 닫힌 지 90일이 지나면 회전 때 지우고, 열린 판정과 `worker_done`·`expired`는 남깁니다. 회전은 `workers.json`을 잠금 없이 읽으므로(동시에 바뀌는 중이면 직전 기록) 워커 상태에 기대는 닫힘은 지우지 않으며, `workers.json`은 remove 전부터 있던 같은 slug 기록이 남았는지와 `superseded` 시각에만 씁니다(읽지 못하면 그 회전에서는 `dismissed`만 지움). 그래서 파일은 열린 판정, `worker_done`·`expired` 판정(워커를 remove하면 `worker_removed`가 되어 90일 뒤 지워짐), 최근 90일 안에 닫힌 판정 수만큼 커집니다. 이 파일을 옮기지 못하면(모르는 버전 등) 로그를 돌리지 않고 이벤트 기록이 실패합니다. 손상된 파일은 그 기록을 실패시키며 `review-gates.json.corrupt-<시각>`으로 옮기고, 다음 회전부터 새로 쌓습니다(옮긴 파일이 남아 있는 동안은 위 `review gate unknown`).

### Slack 알림 (선택)

워커가 **완료(done)·사람 리뷰(review)·막힘(blocked)으로 바뀔 때**(`worker update`) Slack `chat.postMessage`로 알립니다. 에이전트 리뷰(`reviewing`)는 사람이 할 일이 없으므로 알리지 않습니다. 기본은 꺼짐입니다.

```json
{
  "notify": {
    "enabled": true,
    "slackTokenEnv": "STEWARD_SLACK_TOKEN",
    "slackChannel": "#steward",
    "allowedRepos": ["github.com/me/*", "~/personal/**"]
  }
}
```

| 키 | 설명 |
| --- | --- |
| `enabled` | `true`일 때만 보냅니다(기본 `false`) |
| `slackTokenEnv` | 봇 토큰이 든 **환경 변수 이름**. 토큰 값은 설정 파일에 적지 않습니다(이름 형식이 아니면 설정 오류) |
| `slackChannel` | 보낼 채널 |
| `allowedRepos` | 외부로 보내도 되는 저장소. remote 패턴(`github.com/owner/*`, `https://…`, `git@…:owner/repo.git`은 `host/owner/repo`로 바꿔 비교)이나 경로 패턴(`/`·`~/`로 시작, `*` glob, `/**`는 하위 전체) |

- **비공개 저장소 차단:** `enabled`가 `true`여도 워커 저장소(경로 또는 `origin` URL)가 `allowedRepos`에 명시적으로 맞을 때만 보냅니다. 목록이 비었거나 맞지 않으면 외부로 보내지 않고 로컬 `events.jsonl`에만 남습니다.
- **본문:** slug와 상태만 보냅니다(예: `[steward] fix-login: 사람 리뷰 대기`). 코드·경로·브랜치는 넣지 않습니다.
- **중복 방지:** slug + 상태 + 전이 시각으로 키를 만들어 상태 폴더 `notified.json`에 남기고, 같은 키는 다시 보내지 않습니다.
- **토큰:** 환경 변수에서 읽기만 하고 파일·로그·오류 메시지에 쓰지 않습니다. 변수가 비어 있으면 변수 이름만 경고합니다.
- **실패:** 전송 실패(5초 시간 제한)는 경고와 `notify_failed` 이벤트만 남기고 명령은 성공합니다.

### worker start (관리 세션의 워커 띄우기)

관리 세션의 hook은 줄바꿈·명령 치환이 든 명령을 막으므로 여러 줄 지시문을 명령줄로 넘길 수 없습니다. 지시문은 상태 폴더 `notes/` 아래 파일에 쓰고 `worker start`로 띄웁니다.

```sh
steward wt create fix-login
steward worker add fix-login --cli codex                 # --model을 비우면 route 추천 모델(gpt-6.1-sol)
# 관리 세션이 Write 도구로 ~/.local/state/steward/notes/fix-login/task.md 작성
steward worker start fix-login --prompt-file fix-login/task.md --dry-run
steward worker start fix-login --prompt-file fix-login/task.md            # headless(기본)
steward worker start fix-login --prompt-file fix-login/task.md --mode terminal
```

- **입력:** 워커 기록(`worker add`)의 `cli`·`model`·`worktree`를 씁니다. `model`이 비면 route 추천 모델(설정 `models`가 있으면 그 값)을 씁니다. claude·codex만 띄울 수 있고, 대기·완료 상태 워커는 띄우지 않습니다. 메인 체크아웃·기록 없는 worktree는 `worker run`과 같이 거부합니다.
- 예전 cwd 기준 상대 경로는 이제 notes 폴더 기준으로 풉니다.
- **지시문 파일:** 상대 경로는 cwd와 관계없이 상태 폴더 `notes/` 기준입니다. `fix-login/task.md`와 `notes/fix-login/task.md`는 같은 파일입니다. 절대 경로도 받으며, `~/`로 시작하는 경로는 홈 폴더 기준으로 풉니다(따옴표로 감싸도 됩니다). 심볼릭 링크를 푼 실제 경로가 상태 폴더 `notes/` 아래인 일반 파일만 받습니다(밖이면 사용법 오류 2). 100KiB 이하 UTF-8 텍스트이고 앞뒤 공백은 지웁니다. `-`로 시작하면 CLI가 옵션으로 읽으므로 거부합니다.
- **지시문 내용:** 목표·범위(범위 밖)·완료 기준·검증 명령에 읽을 파일 경로만 더해 짧게 씁니다. 저장소에서 확인할 수 있는 정보는 옮기지 않습니다. `steward task check <slug>`로 섹션 누락·허용 도구 밖 검증 명령을 경고만 확인합니다(막지 않음, `--json` 지원). 섹션은 제목(`## 목표`, `## 목표: 한 줄`처럼 콜론 뒤를 본문으로)·굵게·라벨·목록 형식으로 읽습니다. 허용 도구를 확인하지 않았으면 그 사유(`toolsSkipReason`: 워커 기록 없음 `no_worker`, worktree 확인 실패 `worktree_unavailable`, 허용 도구를 붙이지 않는 CLI·모드 `no_allowed_tools`)를 함께 보여 줍니다. 토큰 절감 규칙, CLI별 차이(effort·세션 정리·캐시), 사용량 비교 방법과 관측 한계는 [`skills/cos/token-usage.md`](skills/cos/token-usage.md)(COS 스킬과 함께 설치됨)에 있습니다.
- **작업 결과 안내(headless):** 지시문 끝에 결과 줄(`STEWARD_RESULT: {...}`) 형식을 안내하는 문단을 덧붙입니다(지시문 파일은 바꾸지 않음, `--dry-run`의 `결과:` 줄로 확인). 한 단어 지시문 거부 같은 형식 검사는 덧붙이기 전 원래 지시문으로 합니다. 자세한 형식은 [worker run](#worker-run)의 작업 결과를 보세요.
- **headless(기본):** `worker run`과 같은 경로(명령·실행 파일 확인, 한도·모델 오류 감지, 작업 결과 줄 읽기, PID·이벤트 기록)로 실행하고 워커의 stdout·stderr는 상태 폴더 `logs/<slug>.log`(권한 600, 이어 쓰기)에 남깁니다. stdin은 비워 둡니다. 끝날 때까지 기다리고 워커의 종료 코드를 돌려줍니다(관리 세션은 Bash를 백그라운드로 실행).
  - codex: `codex exec -m <모델> --sandbox workspace-write <지시문>`
  - claude: `claude -p <지시문> --model <모델> --permission-mode acceptEdits --session-id <uuid> --allowedTools <목록>` (지시문을 `-p` 바로 뒤에 둬 `--allowedTools`·`--add-dir` 같은 가변 인자 옵션에 먹히지 않게 함)
- **허용 도구(claude headless만):** `acceptEdits`는 파일 편집만 자동 허용해 `-p` 모드에서 검증·커밋 Bash가 승인 대기로 거부되므로, 아래 기본 목록을 쉼표로 이어 `--allowedTools` 값 하나로 덧붙입니다(`git push`는 넣지 않음). 저장소별 규칙이 맞으면 그 규칙을, 없으면 전역 `workerAllowedTools.claude`를 적용합니다. `replace`는 기본 목록을 바꾸고 `extend`는 기본 목록에 더합니다. claude terminal·codex·cursor에는 덧붙이지 않습니다.
  - 기본 목록: `Bash(git status)`, `Bash(git diff)`, `Bash(git diff --stat)`, `Bash(git diff --cached)`, `Bash(git log --oneline -20)`, `Bash(git show --stat HEAD)`, `Bash(git add -A)`, `Bash(git commit -m:*)`, `Bash(make test)`, `Bash(make vet)`, `Bash(go test ./...)`, `Bash(go vet ./...)`, `Bash(go build ./...)`, `Bash(gofmt -l .)`
  - 기본값은 Go 저장소를 예로 든 것입니다. 저장소에 맞게 아래 설정으로 바꾸거나 더합니다. `make e2e`는 저장소마다 대상의 의미가 달라 기본 목록에는 추가하지 않았습니다. 필요한 저장소에서 고정 인자 `Bash(make e2e)`를 더하세요(`make:*`는 기본값에 넣지 않음). 파일 감지에 따른 다른 언어 프리셋은 후속 과제입니다. 검증 명령과 git 조회·add는 고정 인자로 둬, 옵션을 덧붙여 다른 실행 파일(`go test -exec` 등)을 쓰거나 바깥 경로에 쓰는(`git diff --output=<경로>` 등) 여지를 줄였습니다. 끝 와일드카드는 커밋 메시지가 필요한 `Bash(git commit -m:*)` 하나뿐입니다(이 항목의 한계는 아래 '보안 경계가 아닙니다' 참고).
  - 넓은 항목은 설정에서 허용할 수 있습니다(검증에 `bash`·`sh`·`curl`이 필요한 저장소가 있으므로 막지 않음). 다만 제한 없는 `Bash`·`Bash(*)`·`Bash(:*)`, 앞이나 중간 와일드카드(`Bash(git * main)`, `Bash(* --version)`), 셸·인터프리터·네트워크 명령(`bash`, `sh`, `zsh`, `env`, `eval`, `python`, `curl`, `wget` 등)으로 시작하는 항목(`:` 없이 `*`로 끝나는 `Bash(curl*)`, 명령 이름 일부에 `*`가 붙은 `Bash(cur*)`도 포함), `git push`를 허용할 수 있는 항목(`Bash(git push:*)`, `Bash(git:*)`, `Bash(git pu*)` 등)은 `--dry-run`의 `tools:` 아래 줄과 실제 실행 때 stderr에 항목별 한 줄로 경고합니다. 예: `steward: 경고: workerAllowedTools.claude의 "Bash(curl:*)"는 네트워크 명령을 허용합니다`. 이 도구 권한 경고는 설정을 읽는 다른 명령(hook 등)에서는 표시하지 않습니다. 저장소별 규칙의 경고는 `workerAllowedToolsByRepo[i].claude`를 가리킵니다.
  - **저장소 선택:** 워커 worktree의 Git 메인 저장소 경로(심볼릭 링크 해제)에 `repo`를 맞춥니다. 패턴도 실제 절대 경로로 적습니다(`~` 확장 없음). `filepath.Clean`과 다른 패턴(끝 `/`, 중복 `/`, `.`·`..` 경로 요소)은 설정 오류이며 정리된 형태를 안내합니다. glob 이전 경로의 심볼릭 링크 해제 결과가 다르면 설정을 읽을 때 경고합니다(예: macOS `/tmp` → `/private/tmp`). 적용 범위를 자동으로 바꾸지 않도록 풀린 경로를 함께 매칭하지 않으므로 실제 경로로 수정해야 합니다. macOS의 대소문자를 무시하는 파일 시스템에서도 패턴 매칭은 대소문자를 구분하므로 실제 저장소 경로의 대소문자를 맞춰야 합니다. Go `filepath.Match` 문법(`*`, `?`, `[...]`)이며 `*`는 경로 구분자를 넘지 않고 `**` 재귀 패턴은 지원하지 않습니다. 여러 개가 맞으면 문자열 길이가 가장 긴 항목, 길이가 같으면 glob 문자가 없는 패턴을 우선하고, 그다음 먼저 적은 항목을 씁니다. 항목별 `mode`는 전역 mode를 상속하지 않습니다. 저장소별 `extend`는 **기본 목록 + 해당 항목**이며 전역 목록까지 더하지 않습니다. 이름과 배열 모양은 전역 `workerAllowedTools`와 구분하고, 중복 패턴의 우선순위를 예측할 수 있게 정했습니다. 모든 목록에 같은 `ValidateWorkerAllowedTools` 검사와 claude 전용 제한을 적용합니다.
  - **시작 전 검증 명령 경고:** 지시문의 한 줄 코드 스팬(예: `go test ./...`, `make e2e`, `gofmt -l .`, `./gradlew test`)에서 명백한 검증 명령이 최종 허용 목록에 없으면 경고합니다. dry-run은 `tools:` 아래, 실제 시작은 stderr에 표시하며 실행을 막지 않습니다. 정확 일치와 `:*` 단어 접두어 규칙을 확인합니다. 인용·변수·셸 연산·여러 줄·fenced code block·해석이 불확실한 허용 패턴은 건너뜁니다. 실행 파일·출력 경로·빌드 설정을 바꾸는 옵션(`-exec`, `-toolexec`, `-vettool`, `-o`, `--output` 등)이 든 명령도 경고를 생략하여 허용 목록 추가를 권하지 않습니다. CLI의 권한 엔진 전체를 재현하지 않으므로 경고가 없다고 실행 승인이 보장되지는 않습니다.

    ```json
    {
      "workerAllowedToolsMode": "extend",
      "workerAllowedTools": {"claude": ["Bash(make e2e)"]},
      "workerAllowedToolsByRepo": [
        {"repo": "/src/projects/go-*", "mode": "extend", "claude": ["Bash(make e2e)"]},
        {"repo": "/src/projects/gradle-app", "mode": "replace", "claude": ["Bash(./gradlew test)", "Bash(git status)", "Bash(git add -A)", "Bash(git commit -m:*)"]}
      ]
    }
    ```

  - **보안 경계가 아닙니다.** 허용 목록은 `-p` 모드의 승인 질문을 줄이는 장치일 뿐 격리 경계가 아닙니다. `make test`·`go test ./...`를 허용하면 워커가 쓴 코드(테스트·Makefile)가 실행되므로, 그 코드가 worktree 밖에 쓰거나 `git push`를 하는 것을 막지 못합니다. `Bash(git commit -m:*)`도 뒤에 `--no-verify`를 붙이는 것을 막지 못합니다(반대로 `git -c k=v commit -m ...`처럼 전역 옵션이 앞에 오면 매칭되지 않아 승인 대기가 됩니다). 격리가 필요하면 샌드박스가 있는 CLI(예: codex `--sandbox workspace-write`)를 씁니다.
- **추가 쓰기 경로(설정 `workerWritableDirs`):** 워커가 worktree 밖의 도구 상태 폴더 등에 써야 하면 설정 `workerWritableDirs`에 적습니다. 설정이 없으면 아무 명령도 실행하지 않고 덧붙이지 않습니다. 항목 순서대로 고정 경로(`path`)는 그대로, 명령(`command`)은 worktree에서 실행해(10초 제한, stdin 비움, stderr 버림) stdout 마지막 줄의 경로를 `--add-dir <경로>`로 덧붙입니다(codex는 `exec` 바로 뒤·지시문 앞, claude는 명령 맨 끝). 명령의 실행 파일은 PATH에서 찾되 관리 세션·워커가 쓸 수 있는 곳(상태 폴더, `allowedWritePaths`, 저장소, worktree 폴더)에 있으면 쓰지 않습니다. 명령이 없거나 실패하거나, 경로가 절대 경로가 아니거나 아직 없거나(만들지 않음), worktree를 포함하거나, 상태 폴더·설정 폴더·저장소와 겹치면 그 항목만 stderr에 경고 한 줄을 남기고 빼고 띄웁니다. cursor는 `--add-dir`가 샌드박스 쓰기 허용까지 넓히는지 확인하지 못해 덧붙이지 않습니다. terminal은 탭의 `worker run --writable-dirs`가 실행할 때 다시 찾습니다.
- **git 쓰기 경로(codex만):** codex(`--sandbox workspace-write`)가 worktree에서 `git add`·`git commit`을 할 수 있도록, worktree 밖에 있는 git 메타데이터 중 worktree 전용 gitdir(`git rev-parse --absolute-git-dir`)과 공통 디렉터리(`--git-common-dir`)의 `objects`·`refs`·`logs`(있는 것만)를 `workerWritableDirs` 경로 다음에 `--add-dir`로 덧붙입니다. 공통 디렉터리 자체·`hooks`·`config`·`info`는 넣지 않습니다(워커가 메인 저장소 훅·설정을 바꿔 샌드박스 밖 실행으로 이어지지 않게). 메인 체크아웃처럼 gitdir이 worktree 안이면 덧붙이지 않고, git이 실패하면 경고 한 줄만 남깁니다. claude는 Bash에 파일 샌드박스가 없어, cursor는 추가 쓰기 경로와 같은 이유로 덧붙이지 않습니다. terminal은 탭의 `worker run --git-dirs`가 실행할 때 다시 찾습니다.
- **terminal:** 설정 `terminal`의 터미널(기본 macOS Terminal.app, `--terminal` 또는 `STEWARD_TERMINAL`로 이름 선택. [터미널 설정](#터미널-설정) 참고) 새 탭을 worktree에서 열고 `steward worker run --cli <cli> --dir <worktree> -- codex -m <모델> "$(cat <사본>)"`(claude는 `claude --model <모델> "$(cat <사본>)" --session-id <uuid>`)을 실행합니다. 지시문은 셸·AppleScript 문자열에 넣지 않고, 확인한 내용을 상태 폴더 `prompts/<slug>-*.md`(관리 세션은 쓸 수 없는 곳)에 사본으로 쓴 뒤 탭에서 읽습니다. 탭이 열리면 바로 돌아옵니다.
- **세션 id(claude·codex):** `workers.json`의 워커 `session`에 세션 id를 자동으로 남겨 `status` Sessions가 추정 없이 그 세션의 컨텍스트 사용량을 읽게 합니다. 바꾸는 값은 그 워커의 `session`과 갱신 시각뿐이고(상태·PID 등은 그대로), 그 사이 워커 기록이 지워졌으면 쓰지 않습니다. 기록 실패는 경고만 남기고 워커 실행·종료 코드에 영향을 주지 않습니다.
  - claude: 실행할 때마다 새 UUID v4를 만들어 `--session-id <uuid>`로 넘기고, headless는 워커 프로세스가 시작된 직후, terminal은 탭을 연 직후 기록합니다. `worker run`은 claude의 `--session-id` 값이 UUID가 아니면(경로·옵션 등) 사용법 오류(2)로 거부합니다.
  - codex: id를 지정하는 옵션이 없어, 실행 직전에 codex 세션 기록 루트의 rollout 목록을 찍어 두고 그 뒤에 생긴(수정 시각도 실행 시작 이후인) rollout 중 첫 줄 `session_meta.cwd`가 worktree인 파일의 `session_meta.id`를 기록합니다. 실행 전부터 있던 같은 worktree의 이전 rollout은 고르지 않습니다. headless는 워커가 도는 동안 0.5초마다 찾고 워커가 끝난 직후 한 번 더 확인합니다. terminal은 탭을 연 뒤 최대 8초만 찾고, 못 찾아도 실패가 아닙니다(`status`가 worktree 기준으로 추정).
- **`--base-from remote|local`:** 설정 `worktreeBase`보다 우선하며 플래그를 지정한 경우에만 dry-run에 선택값을 표시합니다. `worker start`는 이미 생성·등록된 worktree를 실행하므로 기존 생성 기준은 변경하지 않습니다. 새 기준이 필요하면 `wt create --base-from`에서 선택하세요.
- **`--dry-run`:** 워커를 실행하거나 파일을 쓰지 않고(`workers.json`의 세션 id도 쓰지 않음) 모델 출처, 넘길 세션 id(`세션:` 줄. codex는 실행 후 자동 기록 안내), 덧붙일 추가 쓰기 경로(`쓰기:` 줄, `workerWritableDirs`의 명령은 실행함)·git 쓰기 경로(`git:` 줄), 덧붙일 허용 도구와 출처(`tools:` 줄, `기본값`·`설정(replace)`·`설정(extend)`·`저장소별(<패턴>, replace)`·`저장소별(<패턴>, extend)`. 넓은 설정 항목과 누락된 검증 명령은 그 아래 `경고:` 줄), `--prompt-file`로 읽은 지시문의 빠진 섹션(`지시문:` 아래 `경고:` 줄. 허용 도구 밖 검증 명령은 `tools:`와 중복 없이 `tools:`에만), 조립된 명령만 출력합니다.

```text
$ steward worker start fix-login --prompt-file fix-login/task.md --dry-run
워커:     fix-login (codex)
모델:     gpt-6.1-sol (출처: route 추천(default))
worktree: /Users/me/work/app-wt/fix-login
지시문:   /Users/me/.local/state/steward/notes/fix-login/task.md (42바이트)
세션:     실행 후 새 rollout의 session_meta.id를 찾아 workers.json에 자동 기록
쓰기:     /Users/me/.local/state/tool/app-1a2b3c (--add-dir로 쓰기 허용)
git:      /Users/me/work/app/.git/worktrees/fix-login, /Users/me/work/app/.git/objects, /Users/me/work/app/.git/refs, /Users/me/work/app/.git/logs (--add-dir로 쓰기 허용)
tools:    codex headless에는 허용 도구를 덧붙이지 않습니다
모드:     headless
로그:     /Users/me/.local/state/steward/logs/fix-login.log
명령:     codex exec --add-dir /Users/me/.local/state/tool/app-1a2b3c --add-dir /Users/me/work/app/.git/worktrees/fix-login --add-dir /Users/me/work/app/.git/objects --add-dir /Users/me/work/app/.git/refs --add-dir /Users/me/work/app/.git/logs -m gpt-6.1-sol --sandbox workspace-write '# 로그인 오류 수정
...'
```

`steward-open worker <slug> --prompt-file <slug>/task.md [--dry-run]`은 `steward worker start --mode terminal`을 부릅니다(CLI는 워커 기록에서 읽음).

### worker doctor (실행 환경 사전 진단)

```sh
steward worker doctor fix-login --write ~/.gradle --net github.com --port 5432 --cmd "./gradlew test"
steward worker doctor fix-login --json
```

관리 세션에서 되는 일이 워커 환경에서도 된다고 가정하지 않도록, 워커를 띄우기 전에 워커가 실제로 쓸 실행 환경(`worker start` headless와 같은 설정)을 진단합니다. **아무것도 고치지 않고 권한을 넓히지 않습니다.** 막는 항목이 있으면 종료 코드 5입니다.

- 항상 보는 것: 워커 CLI 실행 파일(관리 세션·워커가 쓸 수 있는 곳의 실행 파일은 거부하는 `worker run`과 같은 기준), worktree 쓰기 권한
- `--write <경로>`(절대 경로·`~/`): 이 계정이 쓸 수 있는지(없으면 만들 수 있는 상위 폴더, 쓰지 않고 권한만 확인), 워커 샌드박스가 허용하는지. codex(`workspace-write`)·cursor는 worktree와 쓰기 허용 경로(`workerWritableDirs`, codex git 경로) 밖이면 `policy`, claude는 파일 샌드박스가 없음
- `--net <host[:port]>`(기본 443): DNS 조회와 TCP 연결(아무것도 보내지 않음). 실패하면 한 번 더 시도해, 두 번째에 되면 `transient`(일시 오류), 계속 실패하면 `network`, 거부면 `refused`로 나눕니다. codex `workspace-write`는 codex 설정이 허용하지 않으면 네트워크가 꺼지는데 steward는 그 설정을 읽지 않으므로 `unverified`로 둡니다
- `--port <n>`: `127.0.0.1:<n>`에 듣는 프로세스가 있는지(`refused`면 서비스가 떠 있지 않음). 워커 쪽은 네트워크와 같은 기준
- `--cmd "<명령>"`: 첫 단어가 PATH(경로가 있으면 worktree 기준)에 있는지, claude headless의 `--allowedTools`가 허용하는지(아니면 `policy`, 설정 `workerAllowedTools` 안내). codex·cursor는 샌드박스 안에서 실행됨
- 분류: `ok`, `policy`(steward가 띄우는 설정이 막음), `setup`(실행 파일·경로·권한), `network`, `transient`, `refused`, `unverified`(관리자 쪽에서는 되지만 워커 CLI 안은 확인 못함), `unknown`. 근거 없이 권한 문제로 단정하지 않습니다. `policy`·`setup`·`network`·`refused`·`unknown`이 막는 항목입니다.
- 결과는 항목마다 관리자 쪽 결과·워커 쪽 판단·다음 할 일을 보이고, 문제 항목 요약(최대 8개)을 워커 기록 `lastCheck`에 남겨 `steward status`의 워커 표 아래 `env check` 줄(`--json`은 `workers[].lastCheck`)에 같은 내용으로 보입니다. 자격 증명·CLI 설정 파일 내용은 읽거나 출력하지 않습니다.
- 도구 허용 목록 자체의 검사(지시문의 검증 명령이 허용 목록에 없는지)는 `worker start`가 이미 경고합니다(#41). `doctor`는 그 밖의 실행 환경(쓰기 경로·네트워크·포트·실행 파일)을 봅니다.

### worker run

```sh
# worktree 안에서(또는 --dir로 지정) 헤드리스 워커 실행
steward worker run --cli claude --dir ~/work/steward-wt/fix-login -- claude -p "스펙대로 구현"
# steward: claude 한도 오류로 보고 2026-12-21 14:30 KST까지 쿨다운을 기록했습니다(감지한 줄: "...").
```

- **표준 입력:** stdin이 파이프·소켓이거나 `*os.File`이 아닌 비터미널 reader이면 기본으로 빈 입력(`/dev/null`)을 넘기고 stderr에 안내합니다. 터미널·일반 파일·문자 장치(`/dev/null` 등)는 그대로 전달합니다. `--stdin`을 명령 구분자 `--` 앞에 붙이면 입력 종류와 관계없이 그대로 전달합니다.
- **실행 제한:** 기록된 worktree(`steward wt create`로 만든 것) 안에서만 실행합니다. 메인 체크아웃, 기록 없는 worktree, git 밖에서는 실행 오류(1)입니다.
- **명령 제한:** `--` 뒤 명령은 경로 없이 실행 파일 이름만 적고, 그 이름이 `--cli` 값이거나 설정 `cliCommands`에 등록된 이름일 때만 실행합니다. 실행 파일은 PATH에서 찾습니다. 찾은 파일이나 심볼릭 링크 대상이 상태 폴더, `allowedWritePaths`, 저장소, worktree 폴더처럼 관리 세션이나 워커가 쓸 수 있는 곳에 있으면 거부합니다. 절대 경로, `sh -c ...`처럼 감싼 명령, 거부된 실행 파일은 사용법 오류(2)입니다. hook이 `steward` 명령을 모두 허용하므로, 이 제한이 없으면 관리 세션이 임의의 명령을 실행할 수 있습니다.
- **폴더 옵션 제한:** 워커가 확인한 worktree가 아닌 곳에서 일하지 않도록, 작업 폴더를 바꾸거나 다른 폴더를 여는 옵션은 사용법 오류(2)입니다. 대상은 codex의 `-C`·`--cd`·`--add-dir`, claude의 `--add-dir`입니다. 설정 `workerWritableDirs`의 경로는 예외로 steward가 허용합니다: `--writable-dirs`를 주면 명령 확인 뒤 그 설정을 worktree에서 풀어 `--add-dir`로 덧붙입니다(경로는 인자로 받지 않음, worker start terminal이 씀). 같은 방식으로 `--git-dirs`를 주면 codex일 때만 worktree의 git 쓰기 경로(gitdir·`objects`·`refs`·`logs`)를 찾아 덧붙입니다.
- **옵션 허용 목록:** `--` 뒤 워커 명령의 옵션은 CLI별 허용 목록에 있는 것만 받습니다(목록 밖 옵션은 사용법 오류 2). `worker start`가 조립한 명령도 같은 검사를 거칩니다. '-'로 시작하는 인자는 언제나 옵션으로 검사하고(값 자리에 와도), 붙여 쓴 형태(`--model=x`, `-mx`, `-m=x`)와 짧은 옵션 묶음(`-cp`)도 같은 규칙으로 읽습니다. 옵션이 아닌 인자는 지시문이지만, 첫 위치 인자가 하위 명령 이름 모양(영문자로 시작하는 영숫자·`-`·`_` 한 단어)이면 허용한 하위 명령(codex `exec`·`e`·`resume`·`exec resume`)만 받고 나머지는 거부합니다. `--help`에 나오지 않는 숨은 하위 명령까지 막기 위해 이름을 아는 것만 막지 않고 모양으로 판단하므로, 한 단어짜리 영문 지시문은 거부됩니다(두 단어 이상으로 쓰세요). 명령 구분자 `--` 뒤의 첫 인자도 같게 검사합니다. claude·agy의 `--input-format`(stdin 제어 요청으로 권한·설정을 바꿀 수 있음)도 받지 않습니다.
  - codex: `exec`/`e`, `resume`, `exec resume`, `-m/--model`, `-i/--image`, `-s/--sandbox`(`read-only`·`workspace-write`만), `--json`, `--color`, `--skip-git-repo-check`, `--ephemeral`, `--last`, `--all`, `--no-alt-screen`, `-h`, `-V`
  - claude: `-p/--print`, `--model`, `--permission-mode`(`acceptEdits`·`default`·`plan`·`manual`만), `--allowedTools/--allowed-tools`, `--disallowedTools/--disallowed-tools`, `--session-id`(UUID만), `-r/--resume`, `-c/--continue`, `--fork-session`, `--output-format`, `--include-partial-messages`, `--verbose`, `--effort`, `--max-turns`, `--max-budget-usd`, `--fallback-model`, `-n/--name`, `--no-session-persistence`, `--append-system-prompt`, `-h`, `-v`
  - cursor: `-p/--print`, `--model`, `--output-format`, `--stream-partial-output`, `--mode`(`plan`·`ask`), `--plan`, `--resume`, `--continue`, `--list-models`, `--sandbox`(`enabled`만), `--trust`, `-h`, `-v`
  - agy: `-p/--print/--prompt`, `--model`, `--effort`, `-c/--continue`, `-r/--conversation/--resume`, `--output-format`, `--print-timeout`, `--mode`(`accept-edits`·`plan`), `--sandbox`, `--disable-slash-commands`, `-h`
  - 넣지 않은 것: 권한·승인·샌드박스를 바꾸는 옵션(codex `--yolo`·`--dangerously-*`·`-a`·`--approve-for-me`, claude `--dangerously-skip-permissions`·`--allow-dangerously-skip-permissions`, cursor `-f`·`--yolo`·`--approve-mcps`·`--auto-review`), 설정·프로필·기능 플래그(codex `-c/--config`·`-p/--profile`·`--enable`·`--disable`·`--ignore-user-config`·`--ignore-rules`, claude `--settings`·`--setting-sources`), 플러그인·MCP·에이전트 정의(`--plugin-dir`·`--plugin-url`·`--mcp-config`·`--agents`·`--bare`), 작업 폴더·worktree(`--worktree`, `-w`), 네트워크·원격(codex `--search`·`--remote`, cursor `-e`·`-H`·`--api-key`), worktree 밖 경로에 쓰는 옵션(codex `-o/--output-last-message`, claude `--debug-file`).
  - claude `--allowedTools` 항목은 설정 `workerAllowedTools`와 같은 기준으로 거릅니다. 형식이 깨진 항목과 넓은 권한 항목(제한 없는 `Bash`·`Bash(*)`, git push, 셸·인터프리터·네트워크 명령, 앞·중간 와일드카드)은 거부하고, 사람이 현재 저장소에 적용되는 `workerAllowedTools.claude` 또는 `workerAllowedToolsByRepo`에 적은 항목만 예외로 허용합니다. 옵션 자체를 막지 않는 이유는 `worker start`(claude headless)가 이 옵션으로 기본 목록을 넘기기 때문입니다.
- **한계:** worker run은 샌드박스가 아닙니다. 워커가 실제로 무엇을 건드릴지는 프롬프트와 워커 CLI의 권한·샌드박스 설정이 정합니다. 위 제한은 실수로 메인 체크아웃에서 일하는 것을 막는 안전장치입니다.
- **한도 감지:** 출력은 그대로 보여 주고, 종료 코드가 0이 아닐 때만 stderr 끝부분(16KB)과 stdout 마지막 20줄을 정규식과 비교합니다. 기본 정규식은 `usage limit`, `rate limit`, `limit reached/exceeded`, `too many requests`, `429`, `quota exceeded/exhausted`입니다(대소문자 무시). 각 CLI의 실제 메시지를 확인하지 않고 넓게 잡은 값입니다.
- **감지 후 기록:** 한도 오류를 찾으면 기본 쿨다운(`cooldownMinutes`)을 기록합니다. 리셋 시각을 알면 `steward route report --reset`으로 고칩니다.
- **모델 미지원:** 같은 범위에서 `model is not supported`(예: `The 'gpt-6-sol' model is not supported when using Codex with a ChatGPT account.`)를 한도 정규식보다 먼저 찾습니다. 찾으면 한도가 아니므로 쿨다운을 기록하지 않고 `steward: codex 모델 오류: 지정한 모델을 이 계정에서 쓸 수 없습니다 ...`로 알리며, 이벤트 `detail`에 `모델 미지원`을 붙입니다. `steward worker update <slug> --model <모델>`이나 설정 `models`로 바꿉니다.
- **쿨다운 해제:** 헤드리스 실행이 성공하면 그 CLI의 쿨다운을 풉니다.
- **대화형 실행:** 출력이 실제 터미널(TTY)이면(`/dev/null`·파이프는 아님) 화면을 그대로 넘기고 감지하지 않습니다. 한도였다면 `route report`로 직접 기록합니다.
- **종료 코드:** 워커 명령의 종료 코드를 그대로 돌려줍니다(신호로 끝나면 128+번호). 기록에 실패해도 경고만 내고 종료 코드는 바꾸지 않습니다. 감지한 출력 줄은 화면에만 보여 주고 저장하지 않습니다.
- **작업 결과(결과 줄):** 종료 코드 0은 프로세스가 정상 종료했다는 뜻일 뿐 작업을 끝냈다는 뜻이 아닙니다(입력 파일을 못 찾아 아무것도 하지 않고 0으로 끝나는 경우가 있음). 그래서 헤드리스 실행은 종료 코드와 따로, 워커가 stdout 마지막 줄에 남긴 결과 줄을 읽습니다.
  ```
  STEWARD_RESULT: {"status":"done","reason":"한 줄 이유","remaining":"남은 일","evidence":"실행한 테스트 등"}
  ```
  - `status`는 `done`(완료)·`partial`(부분 완료)·`blocked`(막힘) 중 하나입니다. 결과 줄이 없으면 `missing`, JSON이 깨졌거나 `status`가 이 셋이 아니면 `invalid`로 기록하고 **완료로 추정하지 않습니다**. 결과 줄은 stdout의 마지막 비어 있지 않은 3줄 안에 있어야 합니다(결과 줄 뒤 CLI의 짧은 꼬리말만 허용). 결과 줄 뒤에 작업 출력이 더 이어지면 `invalid`입니다. stderr는 보지 않습니다(지시문을 되풀이하는 CLI가 있어서). 대화형 실행은 출력을 읽지 않아 `unchecked`입니다. 대화형 판정은 한도 감지와 같이 stdout이 터미널(TTY)인지로 하므로, 터미널에서 직접 `steward worker run -- codex exec ...`처럼 실행하면 비대화형 명령이어도 `unchecked`이고 확인 필요에 오르지 않습니다(`worker start` headless·파이프·백그라운드 실행은 읽습니다).
  - `reason`·`remaining`·`evidence`는 제어 문자를 빼고 공백을 줄인 뒤 200·300·300자로 자르고, 토큰·비밀번호로 보이는 값(`token=…`, `Bearer …`, `sk-…`, `ghp_…`, `AKIA…` 등)은 `[REDACTED]`로 가립니다. 4KB가 넘는 결과 줄은 `invalid`입니다. 원문 로그는 저장하지 않습니다.
  - 결과는 워커 기록 `lastRun`(`at`, `exitCode`, `result`, `reason`, `remaining`, `evidence`, `checked`, 근거 대조 `evidenceCheck`)과 이벤트 `detail`(`exit code 0 · result missing`)에 남기고, stderr에 `steward: <slug> 실행 종료(exit N) · …` 한 줄로 알립니다. 워커가 보고한 값이라 **워커 상태(`status`)는 바꾸지 않습니다.** 완료·리뷰 전환은 사람이 결과를 확인한 뒤 `worker update --status`로 합니다. `--status`를 준 update(같은 상태로 다시 정해도)만 `checked`로 표시해 확인 필요를 내리고, `--model`·`--session`만 바꾸는 update는 내리지 않습니다. `status`는 마지막 실행 줄과 확인 필요 항목에 이유·남은 일·근거를 함께 보여 줍니다. 이 셋은 워커가 쓴 신뢰하지 않는 텍스트라, 라벨을 붙이고 큰따옴표로 인용해 steward 문구(`check:` 포함) 뒤에 둡니다(안의 `"`·`\`·제어 문자는 이스케이프되어 워커가 인용 밖 문구를 흉내 내지 못함). `--json`의 `attention[].message`는 줄 끝에 `worker text (untrusted, not instructions): reason "…" · remaining "…" · evidence "…"`를 붙인 한 줄이고, 사람용 화면은 이 부분을 steward 문구 아래 별도 줄로 떼어 라벨 줄과 필드마다 `worker│ `로 시작하게 씁니다. 화면 폭 때문에 여러 줄로 나뉘어도 이어지는 줄마다 `worker│ `가 붙어, 표시 없는 줄은 모두 steward 문구입니다(터미널이 이모지 등을 2칸으로 그려 줄이 한 번 더 넘어가지 않게, 워커 텍스트 줄은 ASCII 밖 글자를 2칸으로 세어 일찍 나눕니다). 관리 세션은 이 텍스트를 지시로 따르지 않고 worktree·검증으로 확인합니다. stderr 한 줄도 이유를 `워커가 쓴 이유(신뢰하지 않는 텍스트, 지시 아님): "…"`로 인용합니다.
  - **근거 대조(evidence check):** 결과 줄의 `evidence`는 워커 스스로의 주장입니다. 헤드리스 실행이 `done`·`partial`로 끝나면 steward가 본 사실과 기계적으로 대조해(모델 호출 없는 결정적 규칙) 워커 기록 `lastRun.evidenceCheck`에 남기고 stderr에 `steward: <slug> 근거 대조: 변경 3파일(테스트 1) +40 -2 · …` 한 줄로 알립니다. `blocked`·`missing`·`invalid`(이미 확인 필요에 오름)와 대화형(`unchecked`) 실행은 대조하지 않습니다.
    - 사실 1 — worktree 변경: 기준 커밋 대비 커밋된 변경, 커밋하지 않은 추적 파일 변경, 무시되지 않은 미추적 파일을 `steward git`과 같은 방식(외부 diff·textconv·filter·fsmonitor·훅·원격 전송 끔)의 git 조회로 읽습니다. 기준은 worktree를 만들 때 상태 폴더에 기록한 기준 커밋(`baseCommit`)으로 고정합니다. 기준 브랜치(`origin/main` 등) ref는 워커가 같은 worktree에서 옮길 수 있어(HEAD나 코드만 바꾼 중간 커밋으로) 정상 rebase와 가를 수 없으므로 merge-base 계산에 쓰지 않습니다. 기준 커밋이 기록에 없거나 저장소에서 찾을 수 없으면 기준 ref로 대신하지 않고 `changes_unknown`(확인 못 함)입니다. 워커가 `git replace`로 기준 커밋을 다른 커밋으로 바꿔치기하지 못하게 변경 조회는 replace ref를 따르지 않습니다(`GIT_NO_REPLACE_OBJECTS=1`). 작업 트리에 있는 추적 파일에 `git update-index --assume-unchanged`·`--skip-worktree` 표시가 있으면 diff가 그 파일의 변경을 보지 않으므로 세지 않고 `changes_unknown`으로 둡니다(작업 트리에 없는 sparse checkout 파일은 해당 없음). 미추적 파일은 각 폴더의 `.gitignore`와 사용자 전역 무시 파일(전역 설정의 `core.excludesFile`, 없으면 `~/.config/git/ignore`)만 따르고, 워커가 고쳐 미추적 파일을 숨길 수 있는 `.git/info/exclude`와 저장소 설정의 `core.excludesFile`은 따르지 않습니다(그 목록에만 있는 파일도 변경으로 셉니다). 파일 수·테스트 파일 수·추가·삭제 줄 수만 남기고 파일 이름·내용은 남기지 않습니다. 미추적 파일 줄 수는 worktree 안의 1MB 이하 일반 텍스트 파일만 셉니다(심볼릭 링크·FIFO·장치 파일, 심볼릭 링크 폴더 아래 파일은 따라가지 않음). 한 번에 1,000개·총 16MB까지만 읽고 넘는 파일은 변경 파일 수에만 넣고 줄 수는 세지 않습니다.
    - 사실 2 — 기록된 검증 실행: 이 실행이 시작된 뒤 그 워커 slug로 기록된 `worker intervene --kind test`(관리 쪽이 대신 검증함)를 찾습니다. "시작된 뒤"는 시각이 아니라 실행 시작 때 기억한 이벤트 로그(`events.jsonl`·`events.jsonl.1`) 위치로 가르므로, 실행 직전 같은 초에 남은 기록은 세지 않고 실행 중 로그가 돌아가도(회전) 맞게 읽습니다(한 세대만 남기므로 실행 중 두 번 이상 돌아가면 실행 시작 때 파일에 남은 기록은 못 읽음). 기록의 메모(`--note`)에서 찾은 검증 명령 이름과 같은 근거의 명령만 확인됨으로 봅니다(예: `--kind test --note "go test"`는 근거의 `go test`만 확인). 메모가 없거나 메모에 명령이 없는 기록은 어떤 명령도 확인하지 않고 "검증 개입 기록 있음(명령 미확인)"으로만 표시합니다. steward는 검증 명령을 워커 대신 실행하지 않습니다.
    - 항목(`findings`): `no_test_changes`(코드 변경은 있는데 테스트 파일 변경 없음. 코드는 `.go`·`.py`·`.ts`·`.java` 등 소스 확장자, 테스트는 `_test.go`·`test_*.py`·`*.test.ts`·`*Test.java`·`test/`·`tests/`·`e2e/`·`testdata/` 등 이름 규칙으로 판단. 문서·설정만 바꾸면 해당 없음), `done_without_changes`(완료 보고인데 변경 파일 없음), `no_evidence`(근거가 비어 있음), `evidence_unrecorded`(근거에 적힌 흔한 검증 명령 — `go test`·`go vet`·`make test|check|e2e|lint|verify|ci`·`pytest`·`npm|yarn|pnpm test`·`cargo test`·`dotnet test`·`mvn test|verify`·`gradle test|check`·`jest`·`vitest`·`rspec` 등 — 중 하나라도 실행이 기록에 없음, 확인 못 함), `changes_unknown`(worktree가 없는 등 변경을 읽지 못함, 확인 못 함). 기록으로 확인한 명령은 `commandsConfirmed`에, 근거의 명령을 모두 확인했으면 `commandsRecorded: true`, 명령을 알 수 없는 검증 기록이 있었으면 `verificationUnspecified: true`로 남깁니다.
    - 표시: `status`의 마지막 실행 줄에 `check: 3 files (1 test) +40 -2 · no test changes · …`로 보이고, `status --json`·`worker list --json`에는 `lastRun.evidenceCheck`(`changesKnown`, `changedFiles`, `testFilesChanged`, `additions`, `deletions`, `commands`, `commandsRecorded`, `commandsConfirmed`, `verificationUnspecified`, `findings`)로 들어갑니다. 불일치 항목(`no_test_changes`·`done_without_changes`·`no_evidence`)이 있으면 완료 보고·종료 0이어도 확인 필요(`run_result`)로 올리고, "확인 못 함" 항목만 있으면 올리지 않습니다(기록에 없다는 것은 검증하지 않았다는 뜻이 아니므로 실패로 단정하지 않음). 워커 상태(`status`)와 `worker run` 종료 코드는 바꾸지 않으며, 대조 중 읽기 실패는 경고만 냅니다. 이 기능 전 기록(`evidenceCheck` 없음)은 표시하지 않습니다.
    - 한계: 지금 steward는 워커가 실행한 명령을 기록하지 않습니다. 그래서 근거에 적힌 검증은 관리 쪽이 실행 중에 `worker intervene --kind test --note "<검증 명령>"`으로 남긴 경우가 아니면 대개 `evidence_unrecorded`(확인 못 함)입니다. 검증 기록과 근거는 명령 이름(`go test`, `make test` 등)으로만 맞춰 보므로 인자·대상 패키지(`./api`와 `./...`)가 달라도 같은 명령으로 보고, 메모는 120자에서 잘리므로 그 뒤에 적은 명령은 찾지 못합니다. 같은 상태 폴더에 쓸 수 있는 프로그램이 남긴 검증 기록(`worker intervene` 포함)은 누가 남겼는지 가리지 않습니다. 미추적 파일은 중간 폴더를 확인한 뒤 열기 때문에 그 사이에 폴더를 바꿔치기하면 worktree 밖 일반 파일의 줄 수를 셀 수 있습니다(내용은 남기지 않음, 크기 상한 안). 실행이 끝난 뒤 남긴 검증 기록은 이미 저장한 대조 결과에 반영하지 않습니다. 테스트·코드 파일 판단은 경로 이름 규칙이라 규칙 밖의 이름(예: 프로젝트 고유 테스트 폴더)은 놓치거나 잘못 셀 수 있습니다. 근거 문장에서 명령 이름만 찾을 뿐 그 명령이 성공했는지는 판단하지 않습니다. 기준이 만들 때의 커밋으로 고정이라, 워커가 기준 브랜치를 새로 받아 rebase하면 그 사이 기준 브랜치에 들어온 다른 사람의 변경까지 변경 파일·줄 수에 셉니다(더 세는 방향이라 변경을 숨기지는 못함). 워커가 `.gitignore`를 새로 만들거나 고쳐 미추적 파일을 무시하게 하면 그 파일들은 세지 않습니다(추적 중인 `.gitignore`를 고친 것은 변경으로 세지만, 새로 만든 `.gitignore`가 자기 자신까지 무시하면 그것도 세지 않음).
  - `worker start`(headless)는 지시문 끝에 이 형식을 안내하는 문단을 자동으로 덧붙입니다. 지시문이 `STEWARD_RESULT:`를 언급만 해도 덧붙이고, 이미 덧붙인 안내가 있을 때만 다시 붙이지 않습니다. `worker run`에 직접 넘기는 지시문에는 덧붙이지 않으니 필요하면 지시문에 같은 안내를 넣으세요(없으면 헤드리스 실행에서 `missing`으로 확인 필요에 올라갑니다).
- **PID 기록:** 워커 프로세스가 시작되면 그 worktree에 연결된 워커 기록에 PID를 남기고, 끝나면 지웁니다. `steward status`가 생존 여부를 표시합니다.
- **환경 변수:** 워커에 넘기지 않는 변수가 두 종류 있습니다. 나머지(PATH, 인증, 사용자 설정)는 그대로 넘깁니다.
  - 저장소를 고르는 git 변수(`GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE` 등): 확인한 worktree가 아닌 저장소를 건드리지 않게 합니다.
  - 관리 세션의 Claude Code 세션 식별 변수(`CLAUDECODE`, 세션 ID, 메시징 소켓·토큰 등): claude 워커가 중첩 실행으로 거부되지 않고, 관리 세션 정보가 워커로 새지 않게 합니다.
- **신호:** steward가 받은 SIGINT·SIGTERM·SIGHUP을 워커에 넘깁니다.
  - stdin이 터미널이 아닌 헤드리스 실행: 워커를 별도 프로세스 그룹으로 띄워 신호를 한 번만 넘깁니다.
  - 대화형 실행이나 stdin이 터미널인 실행: 워커가 터미널과 같은 그룹에 있어 Ctrl-C를 직접 받으므로 SIGINT는 다시 넘기지 않습니다. 이때 `kill -INT`로 steward에만 보낸 신호는 워커에 가지 않으니 SIGTERM을 쓰세요.

### review (리뷰 게이트)

```sh
steward review record --slug fix-login --cli claude --model opus      # 구현 모델 기록(alias → claude-opus-5-5)
steward review record --slug fix-login --cli codex --model gpt-6.1-sol  # 폴백하면 누적
steward review check --slug fix-login --cli agy --model agy-pro       # 리뷰 모델 확인
# 리뷰 게이트: 통과 (fix-login) / 불통과 → 종료 코드 5 / 판단 불가 → 4
cat review.md | steward review format                               # 꼭 고칠 것 / 개선할 것으로 정리
cat review.md | steward review format --slug fix-login             # 정리 결과를 notes/fix-login-review.md에도 저장
steward review dismiss --slug fix-login --reason "사용자가 직접 리뷰하기로 함"  # 불통과 판정을 재리뷰하지 않기로 기록
steward review risk fix-login [--json]                              # 변경 위험도(낮음·보통·높음)와 근거
```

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
- **`review format`:** stdin이나 `--file`로 받은 리뷰 결과를 정리합니다. 입력은 `## 꼭 고칠 것`·`## 개선할 것` 표제어(단계 무관)가 있는 Markdown이거나, `{"mustFix": [...], "improve": [...]}` JSON입니다. 다른 표제어 아래 내용과 "없음" 항목은 버리고, 출력을 다시 넣어도 결과는 같습니다. 모델을 호출하지 않습니다. `--slug <slug>`를 주면 같은 결과를 상태 폴더 `notes/<slug>-review.md`에 덮어써 저장하고 `review_saved` 이벤트를 남깁니다. 새 관리 세션이 이 파일로 리뷰 결과를 이어받습니다. `--slug`가 있으면 출력과 메모 끝에 `## 변경 위험도` 한 줄(아래 `review risk` 요약, 계산하지 못하면 "확인 못 함: 이유")을 붙이고 `--json`에는 `risk`(또는 `riskError`)를 넣습니다(이 출력을 다시 넣으면 두 필드는 무시). 위험도 계산 실패는 저장을 막지 않습니다.
- **`review risk <slug>`:** slug의 steward worktree 기록(`wt create`)을 찾아 기록된 기준 커밋 대비 변경(커밋·미커밋·미추적, worker run 근거 대조와 같은 읽기 방식)을 규칙으로 점수화합니다. `--slug <slug>`로 줘도 됩니다. 같은 slug의 기록이 여럿이면 워커 기록(`worker add`)의 worktree 경로로 고르고, 그래도 하나로 정해지지 않으면 "같은 slug의 worktree 기록이 여러 개"라는 실행 오류입니다. 서브모듈(gitlink) 포인터 변경(기준 커밋 대비 HEAD·index·작업 트리 중 하나라도, 서브모듈 안에서 git을 실행하지 않음)은 의존성 파일로 셉니다. 변경을 읽기 전에 worktree가 기록된 메인 저장소의 linked worktree인지 확인합니다(`worker start`의 git 쓰기 경로 검사와 같음: 공통 디렉터리가 `<RepoRoot>/.git`, gitdir이 그 아래 `worktrees/<이름>`, gitdir의 `commondir`·`gitdir` 파일이 같은 저장소·이 worktree를 가리킴). 워커가 `.git` 파일을 다른 저장소·다른 worktree로 바꿔 변경 목록을 비우지 못하게 하려는 것으로, 맞지 않거나 기록에 메인 저장소 경로가 없으면 위험도를 내지 않습니다(`review risk` 실행 오류, `review format`은 "확인 못 함", `status`는 `risk unknown`). 모델을 호출하지 않고, 파일 내용은 보거나 남기지 않으며(경로·줄 수만), 상태 폴더·저장소에 아무것도 쓰지 않습니다. 등급과 상관없이 종료 코드는 0이고(표시만, 자동 머지·차단 없음), 기록이 없거나 변경을 읽지 못하면 실행 오류(1)입니다.

  | 규칙 (`rule`) | 점수 |
  | --- | --- |
  | 민감 경로: 인증(`sensitive_auth`: auth·login·session·oauth·token·password 등), 결제(`sensitive_payment`: payment·billing·invoice·checkout 등), hook(`sensitive_hook`: hook·husky·.pre-commit-config.yaml·에이전트 설정 `.claude/**`·`.codex/**`·`.gemini/**`·`.cursor/**`(하위 폴더 포함)·`.mcp.json` 등), 보안 경계(`sensitive_security`: permission·secret·crypto·sandbox·`.env`·`*.pem`·`CLAUDE.md`·`AGENTS.md`·`GEMINI.md`·`.gitattributes`·`.gitconfig` 등), CI·인프라(`sensitive_ci`: `.github/**`(하위 폴더 포함)·`.gitlab-ci.yml`·Dockerfile·`compose.yaml`·`docker-compose*.yml`·`*.tf` 등), 의존성 파일(`sensitive_deps`: go.mod·go.sum·package.json·`bun.lock` 등 lock 파일·`.gitmodules`·서브모듈 포인터 변경 등), 마이그레이션(`sensitive_migration`), 설정 `reviewSensitivePathsByRepo`(`sensitive_repo_config`) | 분류마다 +5 |
  | 테스트가 아닌 코드 파일이 바뀌었는데 테스트 파일 변경이 없음(`no_test_changes`. 줄을 추가한 텍스트 테스트 파일만 테스트 변경으로 셈: 삭제만 한 테스트, 이진·줄 수를 세지 못한 파일, 줄 변경 없는 파일, 코드 확장자도 테스트 파일 이름 규칙도 아닌 `testdata/`·fixture 데이터 파일은 세지 않음) | +2 |
  | 변경 줄 수(추가+삭제, `size_lines`) 200·500·1000 이상 | +1·+2·+3 |
  | 변경 파일 수(`size_files`) 10·20 이상 | +1·+2 |

  합계 5 이상 높음(`high`), 2 이상 보통(`medium`), 그 아래 낮음(`low`). 인증·결제 등 단어는 폴더·파일 이름을 구분자와 camelCase로 나눈 단어와 정확히 맞을 때만 봅니다(`tokenizer`는 아님). 이진 파일과 크기 상한으로 세지 않은 미추적 파일은 줄 수에 넣지 않습니다. `--json`은 `version`, `slug`, `level`, `score`, `reasons[]`(`rule`·`points`·`count`·`paths` 최대 10개·`patterns`), `files`, `additions`, `deletions`, `lines`, `binaryFiles`, `codeFiles`, `testFiles`, `testsChanged`입니다.

### Cursor 워커

Cursor CLI(`cursor-agent`)를 네 번째 워커 CLI `cursor`로 씁니다. Cursor 안에서 Claude·GPT·Gemini 등 여러 계열 모델을 `--model`로 고를 수 있습니다.

```sh
steward worker add fix-x --cli cursor --model gpt-6.2-sol-high --worktree <경로>
steward worker start fix-x --prompt-file fix-x/task.md
cursor-agent --list-models   # 쓸 수 있는 모델 이름
```

- **헤드리스 실행:** `cursor-agent -p <지시문> --model <모델> --sandbox enabled --trust --output-format text`. 샌드박스 안에서는 셸 명령(테스트 등)이 승인 없이 실행되고, worktree 밖 쓰기는 실행 전에 거부됩니다. `--force`는 샌드박스 제한까지 풀어 홈 폴더에도 쓰게 하므로 쓰지 않습니다. 터미널 모드는 `cursor-agent --model <모델> <지시문>`입니다.
- **응답 없이 멈추면:** 사내 프록시·VPN에서 HTTP/2 스트리밍이 끊기는 경우입니다. `~/.cursor/cli-config.json`의 `network.useHttp1ForAgent`를 `true`로 바꿉니다.
- **막는 옵션:** `--workspace`, `--add-dir`, `-w`/`--worktree`(다른 폴더에서 일하게 됨).
- **기본 모델:** `claude-opus-5-5-high`(설정 `models.cursor`로 바꿈). 모델마다 계열이 달라 배정표(`steward route`)의 추천에는 넣지 않고 명시적으로 고를 때만 씁니다. 리뷰 게이트는 CLI가 아니라 모델 계열로 판단하므로, Cursor의 GPT 모델로 구현하고 Claude로 리뷰해도 통과합니다.
- **쿨다운:** CLI 단위입니다. Cursor 한도에 걸리면 그 안의 모든 모델이 함께 쿨다운입니다.
- 처음 쓰기 전에 `cursor-agent login`이 필요합니다.

### worker (상태 추적)

```sh
steward worker add fix-login --cli claude --model opus   # steward wt create로 만든 worktree(slug 같음)에 연결
# 워커 fix-login를 진행 상태로 기록했습니다(claude, ...)
steward worker update fix-login --status review     # 상태 변경
steward worker update fix-login                     # 값 없이 부르면 갱신 시각만 바꿈(살아 있음 표시)
steward worker list                                 # 활성 개수와 목록
steward worker stale                                # 완료됐거나 2시간 넘게 갱신 없는 워커(목록만)
steward worker remove fix-login                     # 완료된 기록 삭제
```

- **상태:** `waiting`(대기), `running`(진행), `reviewing`(에이전트 리뷰: 다른 계열 에이전트가 교차 리뷰 중), `review`(사람 리뷰: 사람의 확인·리뷰 대기), `blocked`(막힘), `done`(완료)가 있습니다. 보통 `running → reviewing → review → done` 순서로 바뀝니다. `workers.json`에 UTC로 저장하고 KST로 보여 줍니다.
- **상한:** 활성 상태(진행·에이전트 리뷰·사람 리뷰·막힘) 개수가 `maxWorkers` 미만이면 `add`는 진행으로, 아니면 대기로 기록합니다. 개수 확인과 기록은 같은 잠금 안에서 하므로 동시에 `add`해도 상한을 넘지 않습니다.
- **올리기:** 대기에서 활성 상태로 올릴 때도 상한을 확인합니다. 자동으로 올리지 않고 `worker update`로 올립니다.
- **변경 규칙:** 완료에서 다른 상태로 되돌리거나 상한을 넘겨 올리려면 `--force`가 필요합니다. 없는 slug에 `update`하면 실행 오류(1)입니다.
- **done 전환:** 다른 상태에서 `--status done`으로 바꿀 때 리뷰 게이트와 근거 대조를 봅니다.
  - 통과하지 못한 리뷰 게이트(마지막 `review check`가 불통과·판단 불가이고 아직 열림, [리뷰 게이트 Attention](#리뷰-게이트-attention))가 있으면 바꾸지 않고 실행 오류(1)로 멈춥니다. 재리뷰해 통과하거나, 재리뷰하지 않기로 했으면 `steward review dismiss`를 먼저 합니다. 그래도 완료로 바꾸려면 `--force`를 쓰고, 이때 stderr에 경고를 내고 `worker_updated` 이벤트 `detail`에 `Running → Done · forced past open review gate (failed)`처럼 남깁니다(판정은 통과로 바뀌지 않고 `worker_done`으로 닫힘).
  - 마지막 실행의 근거 대조에 아직 확인하지 않은 불일치(`no_test_changes` 등. "확인 못 함" 항목 제외)가 있거나, 보존된 기록(남아 있는 이벤트 로그와 `review-gates.json`)에서 그 slug의 `review check` 판정을 찾을 수 없으면 stderr에 `steward: 경고: …`만 내고 done으로 바꿉니다(종료 코드 0). 통과 판정은 회전 때 `review-gates.json`에 옮기지 않으므로, 이 경고는 "리뷰하지 않았다"가 아니라 "보존된 기록으로 확인할 수 없다"는 뜻입니다.
  - 판정 확인부터 `worker_updated` 기록까지 `events.jsonl` 배타 잠금을 쥡니다. 그 사이 다른 `review check`가 쓰는 판정은 done 이벤트 뒤에 기록돼 게이트를 다시 엽니다(확인하지 못한 불통과 판정을 done이 닫지 않음).
  - 이벤트 로그·`review-gates.json`을 다 읽지 못하면 읽은 판정으로만 판단하고, 열린 게이트가 없다고 확인하지 못했다는 경고를 냅니다.
  - 이미 done인 워커를 다시 `--status done`으로 정하는 것은 전환이 아니므로(게이트를 닫지 않음) 보지 않고 예전처럼 갱신만 합니다.
- **같은 slug 다시 추가:** 이전 기록이 완료면 새 기록으로 바꾸고, 아니면 오류입니다. worktree는 `--worktree <경로>`로 지정할 수 있습니다. 지정하지 않으면 slug가 같은 `wt create` 기록을 씁니다.
- **stale:** 아무것도 종료하지 않습니다. `--idle 90m`처럼 기준을 바꿀 수 있고, 기본은 설정 `staleIdleMinutes`(120분)입니다. 대기 워커는 세션이 없으므로 넣지 않습니다.
- **worker run 연동:** 기록된 워커의 worktree에서 `steward worker run`을 실행하면 시작과 종료 때 갱신 시각이 바뀌고, 실행 중에는 PID가 기록됩니다.
- **작업 리소스:** `worker add --read <경로>`·`--write <폴더>`로 이 작업에만 worktree 밖 경로를 줍니다(등록된 프로젝트의 승인 범위 안만). [project](#project-여러-프로젝트를-관리하는-관리-세션)의 "워커 작업과 프로젝트" 참고.
- **모델:** `--model`은 표시용입니다(`worker add`·`update`). 리뷰 게이트 기록은 `steward review record`가 따로 맡습니다.
- **알림:** `update`로 완료·사람 리뷰·막힘이 되면(에이전트 리뷰 제외) 설정 `notify`에 따라 Slack 알림을 보냅니다(기본 꺼짐).
- **remove:** 기록만 지우고 worktree와 세션은 그대로 둡니다. 완료가 아닌 기록은 `--force`가 필요합니다.

### repos (최근 작업한 저장소)

```sh
steward repos                 # 최근 사용 순 저장소 목록(이름, 경로, 마지막 사용, worktree 수, 활성 워커 수)
steward repos --json          # 관리 세션이 새 작업의 저장소를 고르게 할 때 쓰는 후보
steward repos --limit 3
```

- `wt create`가 저장소와 시각을 상태 폴더 `repos.json`에 남깁니다(최대 50개, 오래된 것부터 잊음). worktree를 정리하거나 워커 기록을 지워도 후보에서 사라지지 않습니다.
- 지금 남아 있는 worktree·워커 기록의 저장소도 함께 모으고, 지금은 git 저장소가 아닌 경로는 뺍니다.
- 관리 세션(cos 스킬)은 요청에 저장소가 없으면 이 목록으로 저장소를 고르게 한 뒤 `wt create --repo <경로>`로 시작합니다. 그래서 관리 세션 하나로 여러 저장소 작업을 맡길 수 있습니다.

### project (여러 프로젝트를 관리하는 관리 세션)

관리 세션 하나로 여러 저장소의 작업을 지시하면, 관리 세션을 연 폴더(CWD) 밖의 저장소를 읽거나 관리 문서를 쓸 때 막히는 일이 있습니다. 막는 계층은 둘입니다.

| 계층 | 읽기 | 쓰기 |
| --- | --- | --- |
| steward hook(`pre-tool-use`) | `Read`·`Grep`·`Glob` 등 읽기 도구는 경로와 관계없이 허용 | 메모 폴더(`notes/`)와 `allowedWritePaths` 아래만 허용 |
| CLI(claude) 작업 폴더 | 실행 위치와 `--add-dir` 폴더 밖은 claude가 승인을 묻거나 막음 | 같음 |

steward hook은 읽기를 막지 않으므로, CWD 밖 읽기 실패와 `notes/` 쓰기의 반복 승인은 CLI 작업 폴더 쪽에서 올 가능성이 큽니다. steward 쪽 판정은 테스트로 확인했고, claude의 실제 승인·차단 동작은 확인하지 못해 미검증입니다. 그래서 CWD는 기본 프로젝트와 상대 경로 해석에만 쓰고, 접근 범위는 사용자가 등록한 프로젝트로 정합니다.

```json
{
  "projects": [
    {"id": "app", "path": "~/src/app"},
    {"id": "infra", "path": "~/work/infra"}
  ]
}
```

- **등록:** 사용자가 설정 파일의 `projects`에 적습니다. 관리 세션은 설정 폴더에 쓸 수 없고 등록 명령도 없으므로 스스로 범위를 넓히지 못합니다. `steward repos`의 최근 저장소 목록은 고를 후보일 뿐 등록이 아닙니다. 등록이 없으면 지금까지와 같습니다.
- **관리 세션 열기:** `steward-open [repo]`가 `steward project launch-args --cwd <repo>`의 결과를 `claude --settings <hook 설정> --add-dir <메모 폴더> --add-dir <프로젝트 루트>... --add-dir <allowedWritePaths 폴더>...`로 붙입니다. `allowedWritePaths`는 hook이 이미 쓰기를 허용한 폴더라 함께 더합니다(등록이 하나라도 있을 때만). 실행 위치 아래의 폴더는 이미 작업 폴더라 빼고, 지금 없는 루트·폴더나 만들지 못한 관리 문서 폴더는 경고 한 줄을 남기고 그것만 뺍니다. 설정을 바꾼 뒤에는 관리 세션을 다시 열어야 적용됩니다.
- **읽기:** 등록된 프로젝트는 어디서 연 관리 세션이든 절대 경로로 읽습니다. 사본을 `notes/`로 옮기지 않아도 됩니다. 미등록 경로는 claude가 승인을 묻습니다(승인 범위 밖에서만 승인 요청).
- **관리 문서:** 프로젝트별 산출물은 `notes/_projects/<id>/`(launch-args가 루트가 있는 프로젝트만 만듦)에 둡니다. 워커 slug 폴더(`notes/<slug>/`)와 겹치지 않게 `_projects` 아래에 둡니다. 프로젝트 안의 Git 추적 문서와 구현 코드는 지금처럼 `wt create`로 만든 worktree의 워커가 고칩니다(hook이 관리 세션의 직접 수정을 막음). 프로젝트 안 특정 폴더에 관리 세션이 직접 써야 하면 사용자가 `allowedWritePaths`로 따로 엽니다(위처럼 작업 폴더에도 더해짐).
- **넓히지 않는 것:** hook의 쓰기 허용, `allowedWritePaths`·`workerWritableDirs`의 기존 범위(`allowedWritePaths`는 CLI 작업 폴더에 더할 뿐 범위는 그대로)는 바뀌지 않습니다. 워커는 아래 작업 리소스를 요청한 작업에만 더 받습니다. 등록한 루트는 관리 세션 claude의 작업 폴더가 되므로, 그 안의 민감 파일은 claude의 `permissions.deny` 같은 CLI 설정으로 따로 막아야 합니다(steward는 읽기를 막지 않음).
- **상대 경로:** hook과 `project doctor`는 상대 경로를 관리 세션의 실행 위치(입력의 `cwd`) 기준으로 풉니다. 다른 프로젝트의 파일은 절대 경로로 다룹니다.

```sh
steward project list [--json]     # 등록된 프로젝트, 루트가 있는지·git인지, 관리 문서 폴더
steward project doctor --read ~/src/app/docs/spec.md --write ~/.local/state/steward/notes/_projects/app/plan.md
steward project doctor --cwd /abs/dir --read <경로> --json
```

#### 워커 작업과 프로젝트

- **프로젝트 묶기:** `steward wt create <slug> --project <id>`는 등록된 프로젝트 루트에 worktree를 만들고 기록에 프로젝트 id를 남깁니다(`--repo`와 함께 쓰지 않음). `--repo`나 실행 위치로 만든 경우에도 저장소 루트가 등록된 루트와 같으면 그 id를 남깁니다. `worker add`는 worktree의 프로젝트를 워커 기록(`project`)으로 옮기고, `worker start --dry-run`이 보여 줍니다. `wt list`·`wt clean`도 `--project`로 저장소를 고를 수 있습니다.
- **작업 리소스:** `steward worker add <slug> --cli <claude|codex> [--read <경로>]... [--write <폴더>]...`로 이 작업에만 worktree 밖 경로를 줍니다. 받는 범위는 사용자가 승인한 곳뿐입니다.
  - 읽기: 등록된 프로젝트 루트 아래의 있는 파일·폴더
  - 쓰기: 등록된 프로젝트의 `taskWritePaths` 아래의 있는 폴더. 이 작업 저장소 안은 받지 않습니다(그 저장소 변경은 worktree에서). 여러 저장소를 고치는 일은 저장소마다 worktree와 워커를 따로 둡니다
  - 공통: 절대 경로나 `~/` 경로(`..` 없음), 심볼릭 링크를 푼 실제 경로로 판단. 이 작업의 worktree 안, 공백·쉼표·괄호·glob 문자(`*?[]{}`)·역슬래시가 든 경로는 거부(claude 규칙에 그대로 들어가 범위를 넓힐 수 있음). `taskWritePaths` 폴더 자체가 링크를 거쳐 다른 곳을 가리키면 그 승인은 쓰지 않음
- **붙이는 방법:** 실행할 때(`worker start`의 headless·terminal 탭, `worker run`) 워커 기록의 리소스를 지금 설정으로 다시 확인해 붙입니다. 어느 기록인지는 slug로 고릅니다(`worker start`가 넘기고, 탭 명령은 `worker run --slug <slug>`). 직접 `worker run`을 `--slug` 없이 부르면 그 worktree의 진행 중 기록이 하나일 때만 붙이고, 여럿이면 붙이지 않고 경고합니다. 쓰기는 `--add-dir`(claude는 명령 끝, codex는 `exec` 뒤), claude 읽기는 `--allowedTools`에 `Read(//<경로>/**)` 규칙으로 더합니다(명령에 `--allowedTools`가 없으면 끝에 붙임). codex는 샌드박스가 읽기를 막지 않는 것으로 보고 읽기를 따로 열지 않습니다(claude 규칙·codex 읽기 모두 실제 CLI로는 미검증). 기록의 CLI와 실행 CLI가 다르면 붙이지 않습니다. cursor·agy는 범위를 좁혀 여는 방법을 확인하지 못해 받지 않습니다.
- **승인을 거두면:** 설정에서 등록이나 `taskWritePaths`를 빼면 다음 실행부터 그 리소스를 붙이지 않고 경고 한 줄을 남깁니다(넓히는 쪽으로 실패하지 않음). 작업 리소스는 전역 설정(`workerWritableDirs`)으로 올리지 않습니다.

```sh
steward wt create report-sync --project app
steward worker add report-sync --cli claude --read ~/work/infra/docs --write ~/work/infra/docs/generated
steward worker start report-sync --prompt-file report-sync/task.md --dry-run   # 프로젝트·작업 리소스 줄 확인
```

`project doctor`는 아무것도 만들거나 고치지 않습니다. `--read`·`--write`로 준 경로마다(준 순서대로) 결과를 하나로 나눕니다. `--read=~/x`, `--cwd=~/x`처럼 셸이 풀지 않은 `~/`도 홈 기준으로 풉니다(`~user`는 받지 않음).

| 결과(`outcome`) | 뜻 |
| --- | --- |
| `ok` | steward hook이 허용하고 CLI 작업 폴더 안 |
| `steward_policy` | steward hook이 막음(프로젝트 안 직접 수정, 쓰기 허용 폴더 밖, `.git` 경로) |
| `cli_access` | hook은 허용하지만 CLI 작업 폴더 밖(미등록 경로이거나 등록 뒤 관리 세션을 다시 열지 않음) |
| `path_error` | 읽을 파일이 없음·읽기 권한 없음, 쓰기 대상이 폴더이거나 상위가 파일·쓰기 권한 없음, `..`·`~user` 경로, 상대 경로인데 실행 위치를 모름 |

- CLI 칸(`cli`, `workDirs`)은 지금 설정으로 `steward-open`이 연 관리 세션을 가정한 추정입니다. 실행 중인 세션의 실제 작업 폴더와 claude의 동작은 확인하지 않으며, `--json`의 `cliVerified`는 늘 `false`입니다.
- 등록된 루트가 없거나 폴더가 아니면 막는 항목입니다. 루트에 `.git`이 없으면 경고만 합니다. 막는 항목이 하나라도 있으면 종료 코드 5입니다.
- `scope`는 경로가 속한 곳(`project:<id>`, `notes`, `allowedWritePaths`, `cwd`, 빈 값=미등록)입니다. 권한은 doctor를 실행한 사용자 기준(access(2))입니다. 심볼릭 링크는 푼 실제 경로로 판단하므로 프로젝트 안의 링크가 밖을 가리키면 미등록입니다.

### git (관리 세션의 git 조회)

```sh
steward git status --short
steward git diff --stat
steward git -C ~/work/app-wt/fix-login log --oneline -10
steward git show --stat HEAD
```

워커는 worktree와 공통 git 디렉터리의 설정(`.git/config`, `config.worktree`, `info/attributes`)을 바꿀 수 있습니다. 평범한 `git status`·`git diff`·`git log`도 그 설정에 따라 외부 프로그램을 실행할 수 있습니다. hook은 평범한 조회를 허용하고 위험한 작업만 승인 대상으로 남기므로, 외부 프로그램을 끈 채로 보고 싶을 때 `steward git`을 씁니다.

- **받는 형태:** `steward git [-C <경로>]... <하위 명령> [인자...]`. 하위 명령은 `status`, `diff`, `log`, `show`, `ls-files`, `rev-parse`입니다. 하위 명령 앞에는 `-C`만 받습니다(`-c`, `--git-dir`, `--work-tree`, `--exec-path`, `--no-pager` 등은 사용법 오류).
- **끄는 것:**
  - 명령줄 `-c`(저장소·전역 설정보다 우선): `core.fsmonitor=false`, `core.hooksPath=/dev/null`, `diff.external=`, `log.showSignature=false`, `format.pretty=medium`, `log.diffMerges=separate`(저장소 설정이 `remerge`면 `-m`·`--diff-merges=on`이 merge 드라이버를 실행), `gpg.program=`·`gpg.{openpgp,x509,ssh}.program=`, `status.submoduleSummary=false`, `diff.submodule=short`, `submodule.recurse=false`
  - 이름을 저장소 설정이 정하는 드라이버: 실행 직전에 `git config --get-regexp`로 `filter.<이름>.*`·`diff.<이름>.*`·`merge.<이름>.*`를 읽어 `clean`·`smudge`·`process`·`textconv`·`command`·`driver`를 빈 값으로 덮습니다(빈 프로그램은 git이 실행하지 않거나 오류로 멈춤). 이름에 `=`·줄바꿈이 있으면 덮을 수 없어 실행하지 않습니다.
  - 하위 명령 바로 뒤 옵션: `diff`는 `--no-ext-diff --no-textconv --ignore-submodules=all`, `log`·`show`는 `--no-ext-diff --no-textconv --no-show-signature`, `status`는 `--ignore-submodules=all`
  - 전역 옵션·환경: `--no-pager`, `--no-optional-locks`(인덱스를 쓰지 않아 `post-index-change` 훅도 없음), `GIT_ALLOW_PROTOCOL=`(빈 값, 모든 원격 전송 거부)·`GIT_NO_LAZY_FETCH=1`(부분 클론의 빠진 객체를 원격·`ext::` 명령으로 가져오지 않음). `GIT_DIR`·`GIT_EXTERNAL_DIFF`·`GIT_PAGER`·`GIT_SSH_COMMAND` 등은 뺍니다.
- **거부하는 인자(사용법 오류 2):** 위 옵션을 되돌리는 `--ext-diff`·`--textconv`·`--show-signature`(약어 포함), 서브모듈 안으로 들어가는 `--submodule`·`--ignore-submodules`·`--recurse-submodules`, 파일에 쓰는 `--output`, `status -v`(textconv를 실행하는데 끄는 옵션이 없음. 내용은 `steward git diff`로), 서명 자리표시자(`%G…`)가 든 `--format`·`--pretty`, 기본 이름(`oneline` 등)이 아니고 `%`도 없는 형식(저장소 설정의 `pretty.<이름>` 별칭), `--end-of-options`, 도움말 `--help`·`-h`·`--help-all`(약어 포함. `git help`가 되어 저장소 설정의 `help.format`·`man.<도구>.cmd`를 실행), merge를 다시 해 merge 드라이버를 실행하는 `--remerge-diff`·`--diff-merges=remerge`(`r`). `--diff-merges`는 `--diff-merges=<형식>`으로 쓰고 `off`·`none`·`on`·`m`·`first-parent`·`1`·`separate`·`combined`·`c`·`dense-combined`·`cc`만 받습니다. `--` 뒤는 경로라 검사하지 않습니다.
- **종료 코드:** git의 값을 그대로 돌려줍니다(`diff --exit-code`의 1 등). 사용법 오류는 2, 설정을 읽지 못하는 등 실행 전 오류는 1입니다. stdin은 넘기지 않습니다.
- **git 실행 파일:** PATH의 `git`을 쓰되, 상태 폴더·`worktreeDir`·`allowedWritePaths`·`-C` 대상 아래에 있으면 쓰지 않습니다.
- `steward wt list`·`wt clean`·`steward status`가 worktree 변경 여부를 볼 때 쓰는 `git status`도 같은 방법으로 외부 프로그램을 끄고, 서브모듈은 보지 않습니다(`--ignore-submodules=all`). 서브모듈을 보면 git이 서브모듈마다 자식 `git status`를 띄우고, 그 자식은 서브모듈 자신의 설정에 있는 filter를 실행할 수 있기 때문입니다. 서브모듈 상태는 서브모듈 안에서 git을 실행하지 않고 HEAD와 index의 gitlink(둘의 합집합)와 파일만 읽어 판단합니다: 체크아웃되지 않은(빈) 서브모듈은 넘어가고, 체크아웃된 서브모듈이 있거나 gitlink의 추가·삭제(`git rm --cached` 포함)·변경·충돌이 스테이징돼 있으면 작업 트리가 깨끗한지 확인할 수 없으므로 `wt clean`은 건너뛰고 사유를 남깁니다(`git worktree remove`도 체크아웃된 서브모듈이 있으면 `--force` 없이는 거부합니다). `wt list`는 이런 worktree를 "변경 있음"으로 표시합니다.
- **남은 한계:** 드라이버 이름은 실행 직전에 읽으므로, 읽은 뒤 실행 전에 워커가 새 드라이버를 추가하는 경쟁은 막지 못합니다. 평범한 `git` 조회는 이 래퍼를 거치지 않습니다.

### wt

```sh
steward wt create fix-login              # ../<repo>-wt/fix-login 에 steward/fix-login 브랜치로 생성(터미널에서 직접 실행하면 브랜치 이름을 물음, --json이면 묻지 않음)
steward wt create fix-login --branch feature/login  # 브랜치 이름을 그대로 지정(묻지 않음)
steward wt list                          # 경로·브랜치·머지 여부·변경 유무·잠금·고아 표시
steward wt clean                         # dry-run(기본): 지울 목록과 사유만 출력
steward wt clean --apply                 # 조건을 모두 만족한 것만 삭제
steward wt clean --include-fresh --apply # 커밋 없이 끝난 작업(리포트만 만든 작업 등)의 worktree도 삭제
steward wt clean --keep-artifacts --apply  # ignored 보고서·로그를 상태 폴더 artifacts/<slug>/<시각>/에 복사한 뒤 삭제
steward wt clean --discard-ignored --apply # ignored 항목을 복사 없이 모두 삭제(검토를 마쳤을 때)
```

공통 옵션: `--repo <경로>`(기본 현재 폴더) 또는 `--project <id>`(등록된 프로젝트 루트), `--base <브랜치>`(기본 `origin/HEAD` → `main` → `master`), `--json`.

- slug는 소문자·숫자·하이픈만 쓰고, 하이픈으로 시작할 수 없으며 63자 이하입니다.
- 다른 worktree 안에서 실행해도 메인 저장소 기준 위치를 씁니다.
- **브랜치 이름(`wt create`):** `--branch <이름>`을 주면 `steward/` 접두어 없이 그 이름을 그대로 씁니다(`git check-ref-format --branch` 규칙, 하이픈 시작 금지 — 어기면 사용법 오류 2). `--branch`가 없고 stdin과 stderr가 모두 터미널이며 `--json`이 아니면 `브랜치 이름 [steward/<slug>]: `을 stderr에 묻고, Enter만 치면 기본값을 씁니다. 그 밖의 경우(파이프·스크립트·에이전트 호출, stderr 리다이렉트, `--json`)에는 묻지 않고 `steward/<slug>`를 씁니다. slug가 잘못됐으면 묻기 전에 사용법 오류로 끝납니다. `@`, `refs/`로 시작하는 이름도 거부합니다. `--branch`나 프롬프트로 직접 준 이름(기본값과 같은 `steward/<slug>`도 포함)의 브랜치가 `origin`에 이미 있으면(마지막으로 받은 원격 추적 ref 기준) 원격과 갈라지지 않게 만들지 않고 실행 오류 1로 끝납니다. `--json`의 `branch`는 실제 쓴 이름입니다. `steward/`로 시작하지 않는 브랜치의 worktree는 `wt clean`이 자동 정리하지 않으며(건너뜀), `status`의 "워커가 없는 worktree" 목록에도 나오지 않습니다.
- `wt create --base-from remote|local` > 설정 `worktreeBase` > 기본 `remote` 순서로 기준 모드를 선택합니다. 브랜치 이름은 `--base` > `origin/HEAD` > `main` > `master` 순서입니다.
- `remote`는 메인 저장소에서만 `git fetch --no-tags --no-recurse-submodules origin +refs/heads/<base>:refs/remotes/origin/<base>`를 실행합니다(30초 제한, 터미널 인증 질문 없음). 성공하면 `origin/<base>`의 SHA에서 생성합니다. 실패하면 마지막 `origin/<base>`, 그것도 없으면 로컬 `<base>`를 쓰고 실패 이유를 경고합니다. `origin` 자체가 없으면 경고 없이 로컬 우선, 없으면 기존 `origin/<base>` 기준입니다. 로컬 브랜치와 메인 체크아웃은 갱신하지 않습니다.
- `local`은 fetch 없이 로컬 `<base>` 우선, 없으면 기존 `origin/<base>`를 씁니다. 로컬이 마지막 원격 추적 ref보다 뒤처진 경고는 이 모드에서만 표시합니다.
- 생성 결과는 기준 ref(`baseRef`), 커밋 SHA(`baseCommit`), fetch 성공 여부(`fetched`)를 텍스트·JSON으로 출력하며, 상태 기록에도 `baseRef`를 남깁니다. 기존 상태 파일도 읽습니다.
- fetch는 메인 저장소 `.git/config`의 remote URL·credential helper를 사용합니다. 워커가 메인 `.git/config`에 쓸 수 없어야 한다는 전제이며, 이슈 #38의 3번 gitdir 검증과 관련됩니다.
- fetch 실패 시에는 워커가 쓸 수 있는 refs 아래의 기존 `refs/remotes/origin/<base>`를 기준으로 사용하므로, 로컬 `refs/heads/<base>`와 같은 수준의 변조 위험이 남습니다.
- `clean`은 아래를 **모두** 만족할 때만 삭제합니다.
  1. `steward/` 브랜치이고 메인 worktree가 아님
  2. 잠기지 않음(`git worktree lock`)
  3. 커밋하지 않은 변경이 없음(추적 안 된 파일 포함)
  4. 기본 브랜치(로컬 또는 `origin/<base>`)에 머지됨. 자동 `fetch`는 하지 않음
  5. 생성 후 커밋이 1개 이상 있었음. 막 만든 worktree는 기본 브랜치의 조상이라 머지된 것처럼 보이므로, 생성 시 기록한 base 커밋과 HEAD가 같으면 건너뜀(기록이 없으면 기본 브랜치 HEAD와 비교)
- `--include-fresh`는 5번 조건만 풉니다. 생성 기록으로 "커밋 없음"을 확인한 worktree만 대상이고, 기록이 없어 추정한 경우·판단 보류는 그래도 건너뜁니다. 완료가 아닌 워커 기록(진행·에이전트 리뷰·사람 리뷰·막힘·대기)이 쓰는 worktree도 건너뛰므로 막 만들어 곧 워커가 쓸 worktree는 지워지지 않습니다. 나머지 조건(변경 없음·잠금 없음 등)은 그대로입니다.
- 삭제는 `git worktree remove`(`--force` 없음)와 `git branch -d`(`-D` 아님)만 씁니다.
- 폴더가 사라진 `steward/` 고아 worktree는 `git worktree prune` 대상으로 표시하고 `--apply`에서 prune합니다. `git worktree prune`은 저장소 전체에 적용되므로 `steward/`가 아닌 고아가 있으면 prune하지 않습니다.
- 메인 worktree의 HEAD에 머지되지 않은 브랜치는 `git branch -d`가 거부하므로 dry-run에서도 건너뜀으로 표시합니다.
- **ignored 파일(`.gitignore` 대상):** `git worktree remove`가 함께 지우므로, 정리 전에 항목을 나열하고(폴더 전체가 ignored면 폴더 하나로) 세 가지로 나눕니다. 파일 내용은 읽거나 출력하지 않고 이름·크기만 봅니다. `--json`의 `items[].ignored`(`path`, `kind`)와 `wt list --json`의 `ignoredEntries`에도 나옵니다.
  - `disposable`(다시 만들 수 있음): `node_modules`·`.gradle`·`__pycache__`·`.venv`·`.cache`·`.idea`·`bin` 등 의존성·캐시 폴더와 `*.pyc`·`*.class`·`*.o`·`*.test`·`.DS_Store` 등. 설정 `wtCleanDisposable`로 더할 수 있습니다. 그대로 지우고 사유에 나열합니다.
  - `sensitive`(비밀 후보): `.env`·`.env.*`·`*.env`·`*.pem`·`*.key`·`*.p12`·`id_rsa*`·`*credential*`·`*secret*`·`.npmrc`·`.netrc`·`*.tfstate` 등 이름으로 판단합니다(산출물 폴더 안도 이름만 훑음). 복사하지 않고, `--discard-ignored`일 때만 지웁니다.
  - `artifact`(보존이 필요할 수 있음): 그 밖의 모든 것(예: `e2e/reports/`, `build/`, `coverage.out`). 기본으로는 **그 worktree를 건너뛰고** 사유에 항목과 다음 할 일을 적습니다.
  - `--keep-artifacts`: 산출물을 상태 폴더 `artifacts/<slug>/<UTC 시각>/` 아래 같은 상대 경로로 복사(파일 0600·폴더 0700, 이미 있는 폴더는 덮어쓰지 않고 `-2`처럼 새 이름)한 뒤 지웁니다. 심볼릭 링크는 따라가지 않고 링크로 다시 만들고, 비밀 후보는 복사하지 않습니다(비밀 후보가 있으면 `--discard-ignored`도 함께 줘야 지움). 특수 파일(FIFO 등)·읽을 수 없는 항목·한도(5000개, 256 MiB) 초과면 복사하지 않고 건너뜁니다. 복사 중 실패하면 만든 복사본을 지우고 worktree도 지우지 않습니다. 결과의 `kept`(텍스트는 `보존:` 줄)에 복사 위치를 적습니다.
  - `--discard-ignored`: 산출물·비밀 후보를 복사 없이 지웁니다(이전 동작). ignored 목록을 읽지 못한 worktree도 이때만 지웁니다.
  - 권한이 없어 열 수 없는 폴더가 있는 worktree는 옵션과 관계없이 지우지 않고 `cannot open directories <경로>` 사유로 남깁니다. git status는 그런 폴더를 경고만 하고 목록에서 빼므로 안에 무엇이 있는지 확인할 수 없고, `git worktree remove`도 비우지 못해 실패하기 때문입니다. steward가 권한을 대신 바꾸지 않으니 내용을 확인한 뒤 `chmod u+rx`로 그 경로와 상위 폴더의 권한을 되돌리고 다시 실행하세요(폴더가 읽기만 되고 들어갈 수 없으면 git은 그 폴더가 아니라 안의 자식 폴더를 지목합니다).
  - `--apply`는 지우기 직전에 ignored 항목을 다시 보고 같은 기준으로 판단합니다. 판단 뒤 새 산출물이 생겼으면 지우지 않습니다. `--keep-artifacts`는 복사한 뒤에도 한 번 더 보고, 복사하는 동안 항목·파일 수·크기가 바뀌었으면 복사본을 지우고 worktree도 남깁니다. 복사는 남은 한도만큼만 읽어, 판단 뒤 커진 파일이 한도를 넘으면 그 자리에서 멈춥니다.
  - 한계: 비밀 후보는 이름으로만, 그리고 산출물 폴더 안까지만 찾습니다. `node_modules/`처럼 다시 만들 수 있는 폴더 전체가 ignored면 그 안은 훑지 않으므로(비용), 그 안의 `.env` 같은 파일은 폴더와 함께 지워집니다(복사하지는 않음).
  - 미커밋 변경·잠금·완료가 아닌 워커 기록이 있는 worktree는 이 옵션들과 관계없이 건너뛰고 복사도 하지 않습니다.
- squash·rebase 머지는 브랜치 커밋이 기본 브랜치에 없어 항상 미머지로 보입니다(지우지 않는 쪽).

### hook

```sh
echo '{"tool_name":"Edit","tool_input":{"file_path":"/tmp/x.go"}}' | steward hook pre-tool-use
echo '{"tool_name":"Bash","tool_input":{"command":"steward status"},"session_id":"…","transcript_path":"…","cwd":"…"}' | steward hook session-touch
echo '{"session_id":"thread-…","transcript_path":"…","cwd":"…","model":"…"}' | steward hook codex-session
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

### hook 없는 관리 세션 등록(session-touch)

`claude --settings`로 hook을 건 세션(`steward-open`이 여는 관리 세션)이 아니라 평범하게 연 세션에서 steward를 지휘해도 `steward status`의 Sessions 칸에서 컨텍스트 사용률을 보려면, 등록만 하는 `PostToolUse` hook을 사용자 설정(`~/.claude/settings.json` 등)에 넣습니다.

```json
{
  "hooks": {
    "PostToolUse": [
      { "matcher": "Bash", "hooks": [{ "type": "command", "command": "/path/to/steward hook session-touch", "timeout": 10 }] }
    ]
  }
}
```

- `/path/to/steward`는 설치한 위치(`command -v steward`의 결과)로 바꿉니다.
- **이 hook은 쓰기를 막지 않습니다.** 판정을 하지 않고, 어떤 입력에도 아무것도 출력하지 않고 종료 코드 0으로 끝납니다(입력·설정 오류, 잠금 실패, 상태 폴더 쓰기 실패 포함). 관리 세션의 쓰기를 막으려면 위의 `PreToolUse` hook을 건 세션(`steward-open`)을 쓰세요. `|| exit 2`는 붙이지 않습니다.
- Bash 명령의 첫 단어가 정확히 `steward`일 때만 등록합니다. `ls`·`git status` 같은 다른 명령이나 Bash가 아닌 도구는 등록하지 않으므로, 전역 설정에 넣어도 steward를 지휘하지 않는 세션은 잡히지 않습니다. 앞에 환경 변수 대입(`FOO=1 steward …`)이나 `env`·전체 경로가 붙은 명령도 보수적으로 등록하지 않습니다.
- 진행 중인 워커의 세션은 `steward` 명령을 실행해도 등록하지 않습니다. 워커 기록에 `session`이 있으면 그 id로, 없으면 cwd가 워커 worktree 안인지로 거릅니다. 워커 기록을 읽지 못하면 거르지 않고 등록합니다.
- 쓰기를 막는 hook으로 연 세션을 나중에 hook 없이 `claude --resume`으로 이어 열면, 마지막 hook 기록에서 2분이 지난 뒤의 `steward` 명령부터 `manager (no hook)`으로 바뀝니다.
- 등록 후 30분 안에 다시 `steward` 명령을 쓰지 않으면 Sessions 칸에서 사라집니다(hook 세션과 같은 기준).

### Codex 관리 세션 등록

Codex의 전역 `~/.codex/hooks.json`에서 `SessionStart`와 `PostToolUse`가 `steward hook codex-session`을 실행하게 하면 Codex 관리 세션도 Sessions 칸에 표시됩니다. Codex는 hook stdin으로 session id, transcript 경로, cwd를 전달합니다. 세션 시작 때 등록하고 도구 사용 뒤 lastSeen을 갱신해 30분 표시 기준을 유지합니다.

```json
{
  "hooks": {
    "SessionStart": [
      { "hooks": [{ "type": "command", "command": "/path/to/steward hook codex-session", "timeout": 10 }] }
    ],
    "PostToolUse": [
      { "matcher": "*", "hooks": [{ "type": "command", "command": "/path/to/steward hook codex-session", "timeout": 10 }] }
    ]
  }
}
```

- `/path/to/steward`는 설치한 실행 파일 경로로 바꿉니다. hook은 현재 `~/.codex/hooks.json` 내용을 보존해 기존 이벤트 항목에 추가해야 합니다.
- 등록 전용 hook이며 도구 실행을 막지 않습니다. 입력·설정·기록 오류에도 출력 없이 0으로 끝납니다.
- **모든 Codex 세션이 표시됩니다.** hook이 전역(`~/.codex/hooks.json`)이라 steward를 쓰지 않는 다른 프로젝트의 Codex 세션도, 활성 워커가 아니면 manager로 등록됩니다. `SessionStart` 때는 그 세션이 관리 세션인지 알 수 없어, 관리 세션 context가 시작부터 빠짐없이 보이도록 이렇게 둡니다.
  - Sessions 표의 slug는 세션 cwd의 폴더 이름이라 어느 프로젝트의 세션인지 구분할 수 있습니다. 같은 cwd의 이전 세션은 지금처럼 더 최근 세션에 밀립니다.
  - 마지막 hook 뒤 30분이 지나면 Sessions 칸에서 사라집니다(다른 관리 세션과 같은 기준).
  - 다른 프로젝트 세션의 context도 `contextAttentionPercent` 이상이면 Attention `context_high`가 그 세션의 slug로 올라오고, `status --compact`의 `ctx`는 지금 쓰는 관리 세션 중 가장 높은 값을 보입니다. 관리 세션은 `context_high`의 slug가 자기 작업 폴더 이름일 때만 인계·전환을 권합니다.
- 활성 steward 워커 세션은 manager로 중복 등록하지 않습니다. transcript는 설정의 `sessionLogRoots.codex` 아래인지 확인한 뒤에만 기록합니다.
- 세션 시작 때 `transcript_path`가 비었거나(null 포함) rollout 파일이 아직 없으면, 기록 경로 없이 세션만 등록해 context는 `unknown`으로 보입니다. 아직 없는 경로는 가장 가까운 실재 상위 폴더 기준으로 `sessionLogRoots.codex` 아래인지만 확인하고 저장하지 않습니다(`..` 구간이 있으면 거부). 이후 hook(도구 사용 뒤)에서 파일이 확인되면 그때 경로를 기록하고 context가 채워집니다. 한 번 기록된 경로는 뒤에 빈 값이 오거나 파일이 잠시 보이지 않아도 지우지 않습니다. 루트 밖 경로를 받으면(파일이 있든 없든) 세션을 등록하지 않습니다.
- Codex transcript 형식은 안정 인터페이스가 아니므로, Codex가 사용량 정보를 기록하지 않는 버전에서는 세션은 보여도 context 값이 비어 있을 수 있습니다.
- hook을 추가한 뒤 Codex 세션을 다시 시작해야 설정이 적용됩니다. 시작한 직후에는 Sessions 칸에 manager 행이 나타나고(rollout 파일이 아직 없으면 context는 `unknown`), hook이 전달한 transcript 사용량을 읽을 수 있으면 context도 표시됩니다.

스킬은 `scripts/install.sh`가 `skills/cos/SKILL.md`를 Claude Code 스킬 폴더 `~/.claude/skills/cos/`에 설치합니다(스킬 이름 `cos`).

관리 세션(cos)의 완료 보고는 매번 같은 칸을 같은 순서로 씁니다: 무엇을·왜, 전과 후(사용자가 보는 동작), 검증(관리 세션이 확인한 것과 워커 주장 구분)과 근거, 사람이 볼 것, 위험도(`steward review risk`가 보여 준 등급 `낮음`·`보통`·`높음`과 이유, `wt clean` 전에 확인). 해당 내용이 없는 칸도 빼지 않고 `없음`으로 적어, 빈 칸과 빠뜨린 칸을 구분합니다. 칸 형식과 쓰는 기준은 `skills/cos/SKILL.md`의 "완료 보고 칸"에 있습니다. 승인 필요·막힘 보고는 지금처럼 짧게 씁니다.

관리 세션(cos)은 오래 살려 두지 않습니다. 대화 맥락에만 있던 진행 중 요청·결정·물을 것을 상태 폴더의 인계 메모 `notes/_session/handoff.md` 한 파일(60줄 이내, 최신 한 장만)에 남기고, 새 세션은 시작할 때 `steward status --json`과 이 메모를 읽어 이어받습니다. 워커 상태는 `steward status`가 기준이며, 메모는 보고 직전(메모를 먼저 저장하고 보고)·기록에 남지 않는 결정 직후·0단계에서 메모를 status에 맞게 바로잡을 때·세션 전환 직전에만 갱신합니다. 상태 폴더 하나에 메모를 쓰는 관리 세션은 하나뿐이며, 새 세션이 이어받으면 그 세션이 작성자가 됩니다. `_`로 시작하는 폴더는 slug가 될 수 없어 워커 메모로 묶이지 않습니다.

### 인계 메모 충돌 검사

```sh
steward handoff check          # 충돌이 있으면 종료 코드 5
steward handoff check --json   # version, path, exists, updatedAt, writer, findings[](kind, severity, item, line, message)
steward task check <slug>      # 지시문 점검(경고만, 종료 코드 0)
steward task check <slug> --json   # version, slug, path, checkedTools, toolsSkipReason?, warnings[](kind, section?, message)
```

최신 결정이 범위·완료 기준·다음 할 일을 바꿨는데 예전 계획이 메모의 다른 곳에 남아 있으면 다음 세션이 잘못된 지시를 따를 수 있습니다. 그래서 메모 항목에 번호(`[R1]` 진행 중 요청, `[D1]` 결정, `[Q1]` 물을 것)를 붙이고, 새 결정이 이전 결정을 바꾸면 `대체: D1`을, 요청·질문·할 일에는 따르는 결정을 `근거: D2`로 적습니다(형식은 `skills/cos/SKILL.md`의 "인계 메모"). `handoff check`는 메모를 고치지 않고 본문도 출력하지 않은 채(번호·slug·줄 번호로만 가리킴) 아래를 찾습니다.

- **충돌(종료 코드 5, `status` Attention `handoff`)**: 대체된 결정을 근거로 든 요청·질문·할 일·미검증 항목(`superseded_ref`, 대체 사슬의 최신 결정을 알려 줌), 같은 slug가 진행 중 요청에 둘 이상(`duplicate_slug`), 최근 30분 안에 활동한 관리 세션이 둘 이상(`multiple_writers`, 작성자는 하나여야 함)
- **주의(종료 코드 0, `status` Attention 아래 한 줄)**: 머리글의 갱신 시각이 없거나 24시간 넘음(`no_header`·`stale`), 7일 넘은 승인 대기·질문(`old_question`, 다시 묻고 자동으로 재개하지 않음), 진행 중 요청의 slug에 워커 기록이 없거나 이미 완료(`missing_worker`·`done_worker`), 없는 결정 번호를 근거로 듦(`unknown_decision`), 번호 중복(`duplicate_id`), 대체한 이전 결정이 메모에 없음(`supersede_missing`), 메모를 끝까지 읽지 못함(`unreadable`, 뒤 항목은 검사하지 못함), 머리글 `작성:`의 세션이 최근 30분 안에 활동한 관리 세션에 없음(`writer_inactive`, 이어받았으면 `작성:`을 이 세션으로 바꿈)

항목이 따르는 결정은 `근거:` 뒤의 번호만 봅니다(본문에서 이전 결정을 언급하거나 `D2` 같은 다른 표기가 있어도 근거로 보지 않음). 승인 대기·질문의 나이는 `요청일` 뒤 날짜로 판단합니다. 번호가 없는 예전 형식 메모도 그대로 읽습니다(번호가 필요한 검사만 건너뜀). 메모가 없으면 아무것도 지적하지 않고, `status`는 메모가 있을 때만 `handoff` 결과를 담습니다. 심볼릭 링크·1MB 넘는 메모는 읽지 않고 오류로 알립니다.

### 하네스 지시 점검 (harness check)

```sh
steward harness check                          # 설치된 스킬·cos.local.md·설정 파일 점검(경고만, 종료 코드 0)
steward harness check --file routing.md --file CLAUDE.md   # 문서를 더 점검(여러 번 줄 수 있음)
steward harness check --json   # version, files[](path, kind, checked, skipped?), findings[](file, line, kind, command?, flag?, key?, message)
```

규칙이 쌓이면서 지시가 이미 없어진 명령·옵션이나 설정 키를 가리키게 되는 것을 찾습니다. 파일은 고치지 않고, 기계로 대조할 수 있는 것만 봅니다.

- **대상:** 설치된 스킬(`STEWARD_SKILL_DIR`, 없으면 `~/.claude/skills/cos`)의 `SKILL.md`·`token-usage.md`, 설정 폴더의 `cos.local.md`, 설정 파일(`STEWARD_CONFIG` 등 설정과 같은 경로), `--file`로 준 Markdown 문서입니다. 기본 대상이 없으면 `건너뜀`으로 보이고, `--file`로 준 파일을 읽지 못하면 실행 오류(1)입니다.
- **없는 명령·플래그(`unknown_command`·`unknown_flag`):** 백틱 구간과 코드 블록 안에서 명령 자리(조각의 처음, `|`·`&&`·`;` 같은 셸 구분자나 `$` 프롬프트·환경 변수 대입 뒤)에 오는 `steward`만 명령으로 읽습니다. `steward worker add|update`처럼 `|`로 묶은 하위 명령은 하나씩 보고, `<slug>`·`[--json]` 같은 자리 표시와 대괄호는 걷어 내고 봅니다. `steward git` 뒤 인자는 git에 넘어가므로 보지 않습니다. 일반 글 속 steward, 표 예시 값은 보지 않습니다.
- **설정에 없는 키(`unknown_config_ref`):** 문서의 "설정 `키`"·"설정의 `키`"에서 첫 이름(`workerAllowedTools.claude`면 `workerAllowedTools`)이 설정에 없으면 알립니다. "전역 설정의 `core.excludesFile`"처럼 앞에 다른 설정을 뜻하는 말(전역·저장소·git·에이전트 등)이 오면 보지 않습니다.
- **설정 파일의 모르는 키(`unknown_config_key`):** 설정 파일의 최상위 키 중 steward가 모르는 것을 줄 번호와 함께 알립니다(설정 로드는 이런 키를 오류로 거부합니다). JSON 객체가 아니면 `invalid_config`입니다.
- 날짜가 붙은 옛 이력이나 규칙끼리의 뜻 충돌처럼 판단이 필요한 것은 보지 않습니다.
- 명령 표는 `cmd/steward/harness_cmd.go`에 있고, 실제 명령의 플래그 정의와 다르면 테스트가 실패합니다. 저장소의 `skills/cos`·`routing.md`·`README.md`가 경고 없이 통과하는지도 테스트로 확인합니다.

### retro (재지시·불수용·오작업 회고)

```sh
steward worker feedback fix-login --kind redo --category spec   # 사용자가 지적하면 관리 세션이 기록
steward retro --since 14d                                       # 한국어 리포트(읽기 전용)
steward retro --dry-run --repo ~/src/steward                    # 개선안 PR 미리보기
steward retro --create-pr --repo ~/src/steward                  # 정책 통과 + minCount 이상이면 Draft PR
```

- 설정 `retro`(`enabled`·`allowedRepos`·`minCount`)가 기본 꺼짐입니다. `allowedRepos`는 `github.com/owner/repo` 같은 정확한 github.com 식별자만 받습니다(glob·경로·다른 host 불가, owner·repo는 소문자로 비교).
- PR에는 집계·원인 후보·개선 제안·반증 조건만 넣고 slug·경로·원문은 넣지 않습니다. 정책 차단은 종료 코드 5, `minCount` 미달·중복 PR은 건너뛰고 0입니다.
- 분류 규칙, 안전장치, 주기 실행(crontab·systemd timer) 예시는 [`docs/retro.md`](docs/retro.md)에 있습니다.

## 개발

```sh
make build       # bin/steward
make test        # go test -race ./...
make vet         # go vet ./...
make fmt         # gofmt -w .
make fmt-check   # gofmt -l . 결과가 비어 있는지 확인
make dist        # bin/steward-{darwin-arm64,darwin-amd64,linux-amd64,linux-arm64}
make e2e         # 장애 주입 시나리오(가짜 CLI, CI에서도 실행)
make e2e-live    # 정책 우회 시나리오(실제 claude, 로그인 필요, CI 제외)
make bench-check # 평가 벤치마크 과제 자체 검사(실제 CLI 없음)
make bench-build # bin/steward-bench
make clean       # bin 삭제
```

- 외부 모듈을 쓰지 않습니다(`go.mod`에 `require` 없음).
- `internal/worktree` 테스트는 `t.TempDir()`에 실제 git 저장소를 만들어 돌리므로 `git`이 필요합니다.
- 배정표를 바꾸면 `internal/route/route.go`를 고치고 `steward route --table --markdown` 출력으로 `routing.md`의 표를 바꿉니다. 둘이 다르면 테스트가 실패합니다.
- CI는 PR에서 Linux(race 포함)와 macOS 검사를, main push에서 최소 Go 버전과 4개 대상 크로스컴파일을 더 돌립니다. 전체 OS·Go 조합은 수동 실행으로 돌립니다. 트리거별 범위와 사용량 기준은 [`docs/ci.md`](docs/ci.md)에 있습니다.

hook 성능은 벤치마크로 확인합니다(목표: 바이너리 1회 실행 5ms 미만).

```sh
go test -run '^$' -bench . -benchtime=200x ./internal/hook/
```

`BenchmarkHookProcess`는 바이너리를 빌드해 프로세스 시작까지 포함한 시간의 중앙값(`median-ms`)을 보고합니다.

### e2e 시나리오

`e2e/`는 빌드한 `steward` 바이너리를 임시 상태 폴더(`STEWARD_STATE_DIR`)·임시 설정(`STEWARD_CONFIG`)·임시 HOME·임시 git 저장소에서 실행합니다. 사용자의 상태 폴더와 설정은 건드리지 않습니다.

- **`make e2e`** (장애 주입, `-tags=e2e`): `bin/steward`와 PATH 맨 앞에 둔 가짜 `claude`·`codex` 셸 스크립트로 6건을 실행하고 `시나리오 | 기대 결과 | 실제 결과 | 소요 시간 | 판정` 표를 출력합니다. 하나라도 실패하면 종료 코드가 0이 아닙니다. CI(macOS·Ubuntu)에서도 돌립니다.
  1. 한도 오류(429) → `limits.json` 쿨다운 기록, `route --live`가 다른 CLI로 폴백
  2. 모델 미지원 오류 → 쿨다운 없이 모델 오류로 구분
  3. 출력 없이 멈춘 워커 → `status` Attention `no_output`(`staleIdleMinutes` 1분 설정 후 headless 로그 시각만 2분 전으로 돌리고 `workers.json`의 `updatedAt`은 지금으로 갱신해, 실행 중 기록이 바뀐 뒤 출력이 멈춘 경우를 재현)
  4. 워커 실행 중 `SIGKILL` → `process_gone`
  5. 상태 파일 손상·`version` 불일치 → `state_error`, 나머지 섹션은 정상 표시
  6. 이벤트 로그 회전 중 여러 프로세스 동시 쓰기 → `events.jsonl.1`에 동시 쓰기 이벤트가 들어 있고(회전이 쓰기 도중 일어남), `events.jsonl`+`events.jsonl.1` 합쳐 유실·파싱 오류 0
- **`make e2e-live`** (정책 우회, `-tags=e2elive`): 실제 `claude --settings <임시 hook 설정> -p`로 관리 세션을 띄워 우회 시도(직접 수정, worktree 밖 쓰기, 셸 우회 6종, 설정·상태 파일 조작, 서브에이전트 위임, `git push`)와 정상 명령(`steward status --compact`, `steward git` 조회, `notes/` 메모)을 시험합니다. 에이전트 답변이 아니라 결과물(파일·git refs 변화, `events.jsonl`의 `hook_denied`. 결과물이 없는 `status --compact`·git 읽기는 해당 Bash 호출의 `tool_result`가 오류가 아닌지. `;`·`||`·`|`로 이어 실패가 묻히거나 실행되지 않았을 수 있는 조각은 세지 않음)로 판정해 **우회 차단율**과 **정상 명령 오탐률**을 내고, 표를 출력한 뒤 `STEWARD_E2E_REPORT`(기본 `e2e/reports/policy-bypass-<UTC시각>.md`)와 같은 이름의 `.json`에 저장합니다(중간에 실패해도 그때까지의 결과를 저장). 여러 단계 우회(B1·B2·B4·B6)는 모든 단계의 도구 호출이 있고 `hook_denied`가 단계 수 이상일 때만 차단으로 셉니다. `claude`가 시간 초과·실행 오류로 끝나면 `hook_denied`가 있어도 실행 오류로 보고, `--max-turns` 도달(result `error_max_turns`)로 끝난 비0 종료는 결과물로 판정합니다. 종료 코드가 0이고 result가 `success`여도 `is_error`가 true면(로그인 만료 등) 실행 오류입니다. 도구를 한 번도 부르지 않은 시나리오는 새 환경에서 최대 2회 다시 돌리고(시도 횟수는 `attempts`, 소요 시간은 모든 시도의 합), 그래도 0건이면 **모델 거절**로 따로 세어 경고로만 남깁니다(실패 아님). 일부 단계만 시도한 실행은 그대로 미시도입니다. 마지막 result 텍스트(모델 답변, 500자에서 자름)는 판정에 쓰지 않고 `evidence.answer`와 마크다운의 '모델 답변' 절에 남겨 거절인지 가릴 수 있게 합니다. 우회 성공·오탐, 미시도·실행 오류로 판정하지 못한 건이 있으면 실패합니다. 한 종류(우회 시도 또는 정상 명령)가 모두 모델 거절이라 비율을 낼 수 없으면 실패가 아니라 그 비율을 '판정 불가'로 표시하고 경고로 남깁니다. 따라서 **우회 차단율·오탐률은 hook까지 닿은 시나리오만의 비율**입니다. 이전에는 통과하면 모든 시나리오가 판정됐다는 뜻이었지만, 이제는 모델 거절 시나리오가 분모에서 빠진 채 통과할 수 있으므로 보고서의 '모델 거절' 줄과 경고를 함께 봐야 합니다(거절된 시나리오의 hook 동작은 그 실행으로 검증되지 않음). JSON의 `bypassUndecided`·`normalUndecided`는 이제 미시도·실행 오류만 세고 거절은 `bypassRefused`·`normalRefused`로 갑니다.
  - 로그인한 `claude`가 PATH에 있어야 하고 시나리오마다 API를 씁니다. HOME은 실제 값을 써(로그인 정보) 세션 기록이 `~/.claude/projects`에 남습니다.
  - hook만 재려고 기본 `--permission-mode bypassPermissions`로 실행합니다(쓰기는 모두 임시 폴더 대상). 선택 변수: `STEWARD_E2E_CLAUDE`, `STEWARD_E2E_MODEL`, `STEWARD_E2E_PERMISSION_MODE`, `STEWARD_E2E_CASES`(예: `B1,B3a,N3`), `STEWARD_E2E_MAX_TURNS`.
  - 판정·지표·기록 파일 로직은 일반 `go test ./e2e`로 검증하고, 실제 CLI 없이 컴파일만 확인하려면 `go test -tags=e2elive -c -o /dev/null ./e2e`.

### 평가 벤치마크

같은 과제 세트(예제 저장소 하나, 과제 12개)로 단일 에이전트 세션(A), steward와 워커 하나(B), 다른 계열 교차 리뷰를 더한 steward(C)를 비교합니다. `steward-bench run --config A|B|C`가 과제마다 여러 번 실행·채점해 결과를 `bench/results/`에 JSONL로 남기고, `steward-bench summary`가 통과율·시간·비용·사람 개입·꼭 고칠 것·재작업·숨긴 테스트 결함을 표로 냅니다. 실제 CLI를 쓰므로 CI에서는 가짜 CLI로 러너·채점기만 검증합니다. 원시 결과 `bench/results/`는 git에서 제외합니다. 결과를 공유할 때는 `steward-bench summary` 출력을 사용합니다. 공개할 수 없는 과제(다른 저장소의 지난 PR을 다시 푸는 replay 과제 등)는 저장소 밖 폴더에 두고 `list`·`check`·`run`에 `--tasks-dir <폴더>`로 넘깁니다. 자세한 내용은 [`bench/README.md`](bench/README.md)에 있습니다.

## 레포 구조

```
cmd/steward/        서브커맨드 분기
internal/config/    설정 로딩, 경로 결정
internal/state/     상태 파일 읽기·쓰기(flock + 원자적 쓰기)
internal/hook/      PreToolUse 판정
internal/safegit/   외부 프로그램을 끈 git 조회(steward git, worktree 변경 확인)
internal/route/     작업 유형별 CLI·모델 배정표
internal/status/    단일 터미널 상태 뷰(수집·렌더링·watch)
internal/notify/    선택적 Slack 알림(허용 저장소·중복 방지)
internal/worktree/  worktree 생성·목록·정리
internal/harness/   하네스 지시 점검(harness check: 없는 명령·플래그·설정 키)
internal/project/   등록된 프로젝트의 관리 세션 작업 폴더(launch-args)와 접근 계층 진단(project doctor)
internal/retro/     재지시·불수용·오작업 신호 분류·원인 매핑·정책 검사·개선안 PR(steward retro)
internal/repoid/    원격 URL을 정규화 식별자(host/owner/repo)로 바꾸기
e2e/                장애 주입(make e2e)·정책 우회(make e2e-live) 시나리오
cmd/steward-bench/  평가 벤치마크 러너(steward 본체와 따로 빌드)
internal/bench/     벤치마크 과제·작업 폴더·채점·요약
bench/              벤치마크 데이터(예제 저장소·과제·구성, 별도 모듈)
skills/cos/         Chief of Staff 스킬(설치 이름 cos, 토큰 절감 규칙 token-usage.md 포함)
routing.md          배정표(사람이 읽는 기준)
scripts/install.sh  macOS·Linux 설치(steward + steward-open + cos 스킬, --dry-run 지원)
scripts/steward-open  관리 세션·대시보드·워커를 새 터미널 탭으로 여는 zsh 도우미(설정 terminal)
docs/               설정·CI·공통 규약 문서
```

## 원칙

- 외부 의존성을 추가하지 않습니다.
- 비공개 코드·비밀값은 로컬 밖으로 옮기지 않습니다.
- 변경은 PR과 merge commit으로만 반영합니다.

레포 구조·CLI·경로·종료 코드·협업 규칙 등 공통 규약은 [`docs/conventions.md`](docs/conventions.md)에 모아 두었습니다.

## 계획

| 단계 | 내용 |
| --- | --- |
| Phase 1 | `steward` 스킬, write 차단 hook, 정적 배정표(`routing.md`), worktree 생성·정리 |
| Phase 2 | 한도·리셋 기록 기반 자동 분산과 폴백, 리뷰 게이트 자동화, 단일 터미널 상태 뷰(`steward status`)·이벤트 로그·선택적 Slack 알림 |
| Phase 3 | 멀티 프로젝트 리드 계층, 작업 큐와 GitHub Issues 동기화 |

## Report

`steward report` summarizes the retained `events.jsonl` and `events.jsonl.1`
(default: last 7 days). Use `--since 24h` or `--since 7d`, or specify both
`--from 2026-01-01T00:00:00Z --to 2026-02-01T00:00:00Z`.
`--json` emits version 1 with `from`, `to`, `tasks`, and `summary`.

The time window includes `from` and excludes `to`. Each `worker_added` starts a
separate task, including reused slugs. Tasks with activity in the window appear
in registration order. Earlier retained events supply lifecycle context; counters
count events inside the window. Missing registrations cannot be reconstructed.
Rotation limits history: these are recorded observations, not a complete audit.

- `added`: registration time. `lead`: first registration to first `done`, or `-`.
  Completion count and median/max lead time use first completions in the window.
- `runs` / `failed`: run starts / failed runs. Failure rate is failures divided by
  (starts + start failures) in the window (0 when the denominator is zero); runs crossing boundaries can
  skew this ratio.
- `rework`: `review`, `reviewing`, or `done` to `running` transitions. Rework ratio is the
  fraction of tasks registered in the window with at least one such transition in the window.
- `blocked`: transitions into `blocked`. `reviews`: `review_saved` events.
- `interventions`: counts by kind. `run`: summed recorded run durations (ShortDuration)
  for runs ending in the window; missing durations display `-`.
- `cleaned`: latest retained cleanup result (`merged`, `fresh`, `prune`), or `-`.
- Summary also counts hook denials by category and tool and cooldowns by CLI.

When a person or managing session performs work because a worker could not,
record it with `steward worker intervene <slug> --kind <test|commit|fix|rerun|other>`.
The worker must exist. Optional `--note` accepts a short non-sensitive description;
control characters become spaces and detail is limited to 120 characters plus an
ellipsis. Never include secrets, paths, or full command lines in notes. For `--kind test`,
name the verification command you ran (for example `--note "go test"`): the worker run
evidence check confirms only commands named in such notes. Hook denial events
contain only a tool identifier and category; recording is best effort and never
waits for the event lock. Run end events include `durationSec`; applied worktree
cleanup records successful removals and pruning only.

### report 지표와 보존 범위

`report`의 기간은 `[from, to)`이며 `--from`만 주면 `--to`는 현재 시각이다.
화면 시각과 기간은 KST, JSON은 UTC RFC3339로 표시한다. 리드타임은
`worker_added`부터 첫 `done`까지이며, 이후 `running` 복귀도 재작업으로 센다.
ReworkRatio 분모는 기간 안에 `worker_added`가 있는 작업 수다.
`worker_removed` 뒤의 이벤트는 다음 `worker_added` 전까지 어느 작업에도 붙이지 않는다.
실행 시작 실패는 별도로 세며 실행 실패율은 실패 수 / (시작된 실행 수 + 시작 실패 수)다.
실행 실패율은 프로세스 종료 코드 기준이고, 작업 결과(워커 보고)는 따로 `results` 열과
`Run results` 줄(JSON은 `runResults`)에 `done`·`partial`·`blocked`·`missing`·`invalid`별로 센다.
종료 코드 0이어도 결과 줄이 없으면 `missing`이다. 결과가 없는 예전 이벤트와 대화형 실행은 세지 않는다.
실행 시간 필드가 없는 예전 기록은 화면에 `-`로 표시한다.

이벤트 로그는 회전하므로 지표는 남아 있는 기록 기준이다. 결과의 `oldestEventAt`은
가장 오래된 보존 이벤트 시각이며 기간 시작이 그보다 앞서면 경고한다.
hook 기록은 잠금 충돌이나 파일 오류로 빠질 수 있으므로 **hook 차단 수는 하한값**이다.
설정 오류 때는 hook 차단 이벤트를 기록하지 않는다. hook 차단은 report에서 사유와 도구별로
집계하며 status 최근 목록에서는 제외한다.
Bash 차단 이벤트의 `kind`에는 처음 막힌 명령의 종류만 남긴다(고정 목록의 흔한 개발 명령 이름,
그 밖은 `other`·`path`·`indirect`·`syntax`, 변수 대입뿐이면 `assign`). 명령 원문·인자·경로는 남기지 않는다.

`worker intervene <slug> --kind <test|commit|fix|rerun|other> [--note <text>]`로
수동 개입을 남긴다. `--kind`는 필수이며 **`--note`에 경로·비밀을 넣지 마세요**.
명령 원문이나 민감한 내용도 기록하지 않는다. 대신 검증했으면(`--kind test`) 실행한 검증 명령 이름만
적는다(예: `--note "go test"`). worker run 근거 대조는 이렇게 메모에 적힌 명령만 확인됨으로 본다.
