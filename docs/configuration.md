# 설정

steward의 경로 결정 규칙, 설정 파일(`config.json`)의 모든 키, 터미널 설정을 모았습니다. 설정 파일은 없어도 됩니다.

## 경로

경로는 환경 변수와 기본 규칙으로 정해지며 macOS·Linux가 같습니다.

| 항목 | 결정 순서 |
| --- | --- |
| 설정 파일 | `STEWARD_CONFIG` → `$XDG_CONFIG_HOME/steward/config.json` → `~/.config/steward/config.json` |
| 상태 폴더 | `STEWARD_STATE_DIR` → 설정 `stateDir` → `$XDG_STATE_HOME/steward` → `~/.local/state/steward` |


## 설정 파일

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
| `allowedTools` | 없음 | 관리 세션 hook이 추가로 허용할 도구 이름(워커 CLI에 넘기는 `workerAllowedTools`와 별개). `Bash`·`Edit`·`Write`·`MultiEdit`·`NotebookEdit`는 hook 판정을 건너뛰게 되므로 넣으면 설정 오류입니다. 기본으로 막는 `Task`/`Agent` 서브에이전트는 `"Agent"`(예전 Claude Code는 `"Task"`)를 넣으면 허용되며, 허용해도 서브에이전트의 도구 호출은 같은 hook을 받습니다([서브에이전트](claude-code-hook.md#서브에이전트)) |
| `allowedWritePaths` | 없음 | hook이 추가로 쓰기를 허용할 폴더. 설정 폴더나 상태 폴더(메모 폴더 밖)를 덮으면 설정 오류. git 저장소 작업 트리 안(자신이나 상위 폴더에 `.git`이 있음)을 가리키면 쓰기는 그대로 허용하되 설정을 읽을 때마다 stderr에 경고가 나옵니다. 저장소 작업은 worktree 워커에 맡기고 이 경로는 저장소 밖(개인 메모 폴더 등)에 두세요([쓰기 경로](claude-code-hook.md#쓰기-경로)) |
| `allowedBashPrefixes` | 없음 | hook이 추가로 허용할 Bash 명령 접두어(단어 단위). 관리 세션은 `cd`가 막혀 있으므로, `go`·`make` 접두어는 첫 인자 `-C <폴더>`를 건너뛰고 맞춥니다: `["go test", "make test"]`면 `go -C <worktree> test ./...`·`make -C <worktree> test`도 허용됩니다(그 폴더가 `notes/`·`allowedWritePaths` 아래이거나 glob·`~user`·`..`를 쓰면 막음). 테스트는 워커가 바꾼 코드를 관리 세션 권한으로 실행한다는 뜻이라, `go`·`make` 같은 실행기로 시작하는 항목은 설정을 읽을 때마다 stderr에 경고가 나옵니다(동작은 막지 않음) |
| `managerCommands` | 없음 | hook이 추가로 허용할 명령과 하위 명령. `{"command", "subcommands"}` 목록이며 첫 인자가 `subcommands` 중 하나일 때만 허용합니다. `allowedBashPrefixes`와 달리 `cwd`와 경로 인자가 쓰기 허용 폴더 밖인지, 인자에 glob·`~user`가 없는지를 함께 검사합니다. 셸·간접 실행 명령(`bash`, `sudo`, `xargs` 등)과 hook이 따로 판정하는 `git`·`gh`·`steward`, 빈 `subcommands`는 설정 오류. 아래 [추가 관리 명령과 워커 쓰기 경로](#추가-관리-명령과-워커-쓰기-경로) 예시 참고 |
| `workerWritableDirs` | 없음 | `worker start`가 codex·claude 워커에 `--add-dir`로 덧붙일 쓰기 허용 폴더. 항목마다 고정 경로 `{"path": "~/x"}`나 worktree에서 실행해 stdout 마지막 줄을 경로로 쓰는 명령 `{"command": ["도구", "인자"]}` 중 하나만 적습니다. 상태 폴더·설정 폴더와 겹치는 고정 경로는 설정 오류이고, 실행 때 찾은 경로가 겹치거나 저장소·worktree를 덮으면 경고 후 뺍니다. [worker start](workers.md#worker-start-관리-세션의-워커-띄우기) 참고 |
| `projects` | 없음 | 관리 세션이 실행 위치와 관계없이 읽고 관리 문서를 쓸 프로젝트. `{"id": "app", "path": "~/src/app", "taskWritePaths": ["docs/generated"]}` 항목의 배열이며(`taskWritePaths`는 선택: 워커 작업이 `worker add --write`로 요청할 수 있는 루트 기준 상대 폴더. `.`·`..`·`.git`·절대 경로는 설정 오류) 사용자만 설정 파일로 등록합니다(관리 세션은 설정 폴더에 쓸 수 없음). [project](projects.md) 참고. `id`는 영문 소문자·숫자·하이픈(63자 이하), `path`는 절대 경로나 `~/` 경로. id·경로 중복, 서로 겹치는 경로, 루트·홈 자체, 설정 폴더를 품은 경로, 상태 폴더와 겹치는 경로는 설정 오류. 경로가 지금 없어도 설정 오류는 아닙니다(`project doctor`가 알림) |
| `cooldownMinutes` | `30` | 리셋 시각을 모르는 한도 기록의 쿨다운(분, 1 이상) |
| `models` | 없음 | `route --live`의 CLI별 모델 덮어쓰기. 예: `{"codex": "gpt-x"}`. 배정표의 기본 모델 이름은 예시라 계정에서 쓸 수 있는 모델로 바꿔 쓰세요 |
| `limitPatterns` | 아래 기본값 | `worker run`이 한도 오류로 볼 CLI별 정규식(Go RE2) 목록. 있으면 그 CLI의 기본값을 통째로 바꿈 |
| `staleIdleMinutes` | `120` | `worker stale`이 활성 워커를 오래된 것으로 보는 유휴 시간(분, 1 이상). `status`의 유휴 초과와 `no_output`(PID가 살아 있는 워커의 마지막 활동이 이 시간을 넘음) 기준이기도 합니다 |
| `modelGrades` | 아래 기본 등급표(예시) | `review check` 등급표. `{"name", "vendor", "tier", "aliases"}` 목록이며 같은 이름은 덮어쓰고 새 이름은 더함 |
| `cliCommands` | 없음 | `worker run`이 그 CLI로 인정할 실행 파일 이름(경로 아님). 예: `{"agy": "agy-run"}`. cursor는 설정이 없어도 `cursor-agent`를 씁니다 |
| `workerAllowedTools` | 아래 기본 목록 | `worker start`(headless)가 워커 CLI에 `--allowedTools`로 넘길 CLI별 목록. 지금은 `claude`만 받고, 기본은 기본 목록 교체(`replace`). `workerAllowedToolsMode`로 더하기(`extend`) 선택 가능. 예: `{"claude": ["Bash(npm test)", "Bash(git commit -m:*)"]}`. 형식이 깨진 항목(빈 항목·앞뒤 공백·`-`로 시작·쉼표·줄바꿈·제어 문자, 괄호가 맞지 않거나(`Bash(make test`) 닫는 괄호 뒤에 글자가 더 있는 항목(`Bash(ls)x`), 빈 목록, 모르거나 아직 지원하지 않는 CLI 키)만 설정 오류이고, 넓은 항목(셸 전체·git push·셸·인터프리터·네트워크 명령·앞이나 중간 와일드카드)은 허용하되 `worker start`가 경고합니다([worker start](workers.md#worker-start-관리-세션의-워커-띄우기)의 허용 도구 참고). 관리 세션 hook과는 관계없음 |
| `workerAllowedToolsMode` | `"replace"` | 전역 목록 적용 방식. `replace`는 기본 목록 교체, `extend`는 기본 목록 + 설정 목록(첫 등장 순서로 중복 제거). 다른 값은 설정 오류 |
| `workerAllowedToolsByRepo` | 없음 | `{"repo": "/src/projects/*", "mode": "extend", "claude": ["Bash(make e2e)"]}` 항목의 배열. 절대 경로 또는 glob 중 가장 긴 패턴 하나가 전역 규칙을 대신함. 항목의 `mode` 기본값도 `replace`. 상대 경로·잘못된 glob·지원하지 않는 CLI 키·잘못된 도구 목록은 설정 오류 |
| `reviewSensitivePathsByRepo` | 없음 | `{"repo": "/src/projects/*", "paths": ["internal/billing/**", "*.tf"]}` 항목의 배열. `review risk`·`status`·`review format --slug`가 기본 민감 경로에 **더해** 민감 경로로 볼 패턴(기본값을 끄지 않음). `repo`는 `workerAllowedToolsByRepo`와 같은 절대 경로 또는 glob이고, 맞는 항목을 모두 합칩니다. `paths`는 저장소 루트 기준 슬래시 경로 glob(슬래시 없으면 어느 폴더의 파일 이름에든 맞음, `**`는 0개 이상의 폴더). 상대 `repo`·빈 `paths`·잘못된 glob·절대 경로·`..`·역슬래시·제어 문자는 설정 오류 |
| `notify` | 꺼짐 | 선택적 Slack 알림. [Slack 알림](status.md#slack-알림-선택) 참고 |
| `retro` | 꺼짐 | `steward retro --create-pr`의 정책(`enabled`·`allowedRepos`·`minCount`, `minCount` 기본 3). `--include-transcripts`의 저장소 필터도 `allowedRepos`를 씁니다. [retro 설정](retro.md#설정) 참고 |
| `sessionLogRoots` | `{"claude": "~/.claude/projects", "codex": "~/.codex/sessions"}` | CLI별 세션 기록(transcript·rollout) 루트. 키는 `claude`·`codex`만 받고, 주지 않은 키는 기본값을 씁니다. steward는 이 루트 아래(심볼릭 링크를 푼 실제 경로 기준)의 기록만 엽니다. 루트·홈 자체는 설정 오류 |
| `contextWindows` | 없음 | 모델 이름(정확 일치)별 컨텍스트 창 크기(토큰, 양수). 기본 표·기록 값보다 우선합니다. 예: `{"claude-opus-5-5": 200000}` |
| `contextWarnPercent` | `60` | 이 사용률(%) 이상이면 `status`의 context를 노랑으로 표시(1~100) |
| `contextAttentionPercent` | `80` | 이 사용률(%) 이상이면 빨강으로 표시하고, 관리 세션은 Attention `context_high`로 올림(1~100, `contextWarnPercent` 이상이어야 함) |
| `terminal` | `"terminal"` | 기본 터미널 이름 또는 명령 템플릿 `{"command": [...]}`. 아래 [터미널 설정](#터미널-설정) 참고 |
| `terminals` | 없음 | 이름 → 내장 프리셋 이름 또는 명령 템플릿. 내장 이름은 재정의할 수 없습니다. |

## 터미널 설정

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

## 추가 관리 명령과 워커 쓰기 경로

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

## 경로 값과 상태 파일

경로 값은 절대 경로나 `~/`로 시작해야 합니다. 상태 파일에는 브랜치·경로·커밋 SHA 같은 메타데이터만 기록하고 코드 본문은 저장하지 않습니다.
상태 파일에는 저장소의 절대 경로가 들어가 비공개 프로젝트 이름이 남을 수 있으므로, 상태 폴더는 백업·클라우드 동기화 대상에 넣지 마세요.
