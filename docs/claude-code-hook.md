# Claude Code hook 연결

`steward hook pre-tool-use`는 Claude Code의 `PreToolUse` hook으로 동작해 **관리 세션**이 코드·문서를 직접 고치지 못하게 막습니다.
워커 세션은 같은 저장소의 worktree에서 실제로 코드를 고쳐야 하므로, hook이 워커에는 걸리지 않게 연결하는 것이 핵심입니다.

## 판정 규칙 요약

| 입력 | 판정 |
| --- | --- |
| `Read`, `Grep`, `Glob`, `LS`, `NotebookRead`, `WebFetch`, `WebSearch`, `TodoWrite`, `TodoRead`, `AskUserQuestion`, `Skill`, `ExitPlanMode`, `EnterPlanMode`, `BashOutput`, `TaskOutput`, `KillShell`, `KillBash`, `ListMcpResourcesTool`, `ReadMcpResourceTool` | 허용 |
| 설정 `allowedTools`에 있는 도구(`Bash`, `Edit`, `Write`, `MultiEdit`, `NotebookEdit`는 넣을 수 없음) | 허용 |
| `Task`, `Agent`(서브에이전트) | 차단. 사유에 worktree 워커 위임 방법을 넣습니다(아래 [서브에이전트](#서브에이전트)). `allowedTools`에 넣으면 허용 |
| `Edit`, `Write`, `MultiEdit`, `NotebookEdit` | 상태 폴더의 `notes/`·`allowedWritePaths` **아래**일 때만 허용(`.git` 경로·`..` 포함 경로는 차단) |
| `Bash` | 허용 목록에 있는 읽기·조회 명령만 허용(아래) |
| 그 밖의 모든 도구(`mcp__...` 포함) | 차단 |
| JSON 파싱 실패, `tool_name` 누락, 설정 파일 오류, 판단할 수 없는 입력 | 차단(fail-closed) |

허용이면 아무것도 출력하지 않고, 차단이면 아래 JSON을 출력합니다. 두 경우 모두 종료 코드는 0입니다.
판정을 출력한 뒤 입력의 `session_id`·`transcript_path`·`cwd`로 관리 세션을 상태 폴더의 `sessions.json`에 남깁니다(`steward status`의 Sessions용). `transcript_path`가 claude 세션 기록 루트 아래일 때만 남기고, 실패해도 판정·종료 코드는 바뀌지 않습니다. 자세한 규칙은 [세션 컨텍스트](status.md#세션-컨텍스트-sessions)에 있습니다.

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"steward는 관리만 합니다: 코드·문서 수정은 steward wt create <slug>로 worktree를 만든 뒤 그 worktree의 워커 세션에 맡겨 주세요. 메모는 상태 폴더의 notes/ 아래에만 쓸 수 있습니다. git 조회(status·diff·log·show·ls-files·rev-parse)는 저장소 설정의 외부 프로그램을 끈 steward git <하위 명령>으로 실행하세요."}}
```

### 서브에이전트

관리 세션은 지시·판단·리뷰·머지 판단만 하고, 조사·문서 작성·코드 수정 같은 작업은 worktree 워커가 합니다. `Task`/`Agent` 서브에이전트는 같은 세션의 hook을 받아 쓰기는 막히지만, 조사나 문서 초안처럼 관리 세션 안에서 작업을 대신하게 되므로 기본으로 차단합니다. 차단 사유는 다음과 같습니다(이벤트에는 `tool`이 `Task`/`Agent`, `detail`이 `unknown_tool`로 남습니다).

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"steward는 관리만 합니다: 관리 세션에서는 Task/Agent 서브에이전트를 쓰지 않습니다. 조사·문서 작성·코드 수정 같은 작업은 steward wt create <slug>로 worktree를 만들고 steward worker add <slug> --cli <cli>로 기록한 뒤 steward worker start <slug> --prompt-file <경로>로 그 worktree의 워커 세션에 맡겨 주세요. 메모는 상태 폴더의 notes/ 아래에만 쓸 수 있습니다."}}
```

- 설정 파일을 읽지 못한 경우는 다른 도구와 같은 일반 차단 JSON을 씁니다.
- `TaskOutput`(실행 중인 백그라운드 셸 출력 조회)은 서브에이전트가 아니므로 계속 허용합니다.
- 관리 세션에서 서브에이전트가 꼭 필요하면 관리 세션 밖에서 설정 `allowedTools`에 `"Agent"`(예전 Claude Code는 `"Task"`)를 넣습니다. 허용해도 서브에이전트의 도구 호출은 같은 hook을 받습니다.

### 쓰기 경로

- 쓸 수 있는 곳은 상태 폴더의 `notes/`(기본 `~/.local/state/steward/notes/`)와 `allowedWritePaths`뿐입니다. `worktrees.json` 같은 상태 기록은 `steward` 명령만 씁니다(관리 세션이 기록을 조작해 정리·게이트 판단을 바꾸지 못하게).
- `allowedWritePaths`가 git 저장소 작업 트리 안(자신이나 상위 폴더에 `.git` 폴더, 또는 worktree·submodule의 `.git` 파일이 있음)을 가리키면 관리 세션이 저장소 문서·코드를 직접 고칠 수 있게 됩니다. 기존 설정을 갑자기 못 쓰게 하지 않도록 쓰기 허용은 그대로 두고, 설정을 읽을 때마다(`steward status`, `steward project doctor`, hook 등) stderr에 `steward: 경고: allowedWritePaths(...)가 git 저장소 작업 트리(...) 안에 있어 ...` 경고를 냅니다. hook은 판정을 stdout JSON으로만 내고 종료 코드는 0이므로 이 경고는 판정에 영향을 주지 않습니다. 저장소 작업은 worktree 워커에 맡기고 이 경로는 저장소 밖(개인 메모 폴더 등)으로 옮기세요. 상태 폴더의 `notes/` 아래는 경고하지 않습니다. 허용 경로 **아래에** 저장소가 있는 경우(예: 여러 저장소를 담은 폴더)는 검사하지 않습니다.
- 경로에 `.git` 구성 요소가 있으면 차단합니다. 허용 폴더에 가짜 저장소(`.git/config`의 `core.fsmonitor` 등)를 만들어 `git -C`로 명령을 실행시키는 우회를 막기 위해서입니다.
- 경로에 `..`가 있으면 차단합니다(`링크/..`를 글자로 정리하면 OS 해석과 달라질 수 있음).
- 상대 경로는 입력의 `cwd` 기준으로 바꿉니다(`cwd`가 없으면 차단).
- 경로를 정리한 뒤 존재하는 가장 깊은 상위 폴더의 심볼릭 링크를 풀어서 비교합니다. 상태 폴더 안의 링크로 저장소를 가리키는 우회는 막힙니다.
- 허용 루트와 `filepath.Rel`로 비교하므로 `~/.local/state/steward-evil/` 같은 접두사 함정도 막힙니다.

### Bash

명령을 따옴표 밖의 `&&`, `||`, `;`, `|`로 나누고 **모든 조각이 허용 목록을 통과해야** 허용합니다.

- 허용 명령: `ls`, `cat`, `head`, `tail`, `wc`, `pwd`, `which`, `echo`, `printf`, `grep`, `rg`, `fd`, `stat`, `file`, `tree`, `date`, `uname`, `ps`, `true`, `false`, `find`(`-delete`·`-exec` 등 제외)
  - 쓰기·실행 옵션은 차단: `rg --pre`, `fd -x/-X/--exec*`, `tree -o/--output/-R`, `file -C/--compile`, `date -s/--set`. GNU 긴 옵션 약어(`--compi`, `--se` 등)도 접두어로 막습니다.
  - `env`는 토큰이 든 환경 변수를 그대로 출력하므로 허용하지 않습니다.
- `git`: 읽기 전용 조회(`status`, `diff`, `log`, `show`, `ls-files`, `rev-parse`, `remote` 이름 목록, `tag`·`branch` 목록, `worktree list`)는 평범한 형태 그대로 허용합니다. 위험한 작업만 승인 대상으로 남깁니다: 쓰기 하위 명령(commit·push·reset·checkout 등), `--output`, 외부 프로그램을 켜는 `--ext-diff`·`--textconv`·`--show-signature`·서명 형식(`%G`가 든 인자), man viewer를 실행하는 `--help`(약어·`--help-all` 포함), merge 드라이버를 실행하는 `--remerge-diff`·`--diff-merges`(=로 붙인 `off`·`first-parent`·`separate`·`cc` 등 안전한 값만 허용)와, 형식을 저장소 설정 `log.diffMerges`에서 가져와 설정이 `remerge`면 merge 드라이버를 실행하는 `log`·`show`의 `-m`·`--diff-merges=on`·`--diff-merges=m`(merge의 diff는 `--diff-merges=separate`·`--cc`·`--diff-merges=first-parent` 등 형식을 직접 쓰거나 `steward git`으로), 서명을 읽는 `branch --format=%(signature…)`·`--sort=signature`, 임의 `-c`(`core.pager` 등. 외부 프로그램을 끄는 `-c core.fsmonitor=`·`-c log.showSignature=false`·`-c core.hooksPath=/dev/null`은 허용), 토큰이 든 URL을 출력하는 `remote -v`·`show`·`get-url`.
  - 알려진 한계: 평범한 조회에서는 저장소 설정(워커가 바꿀 수 있음)의 `core.fsmonitor`, `diff.external`, textconv, `.gitattributes`의 clean/process filter, `log.showSignature`·형식 별칭으로 인한 gpg.program, 부분 클론의 지연 가져오기가 실행될 수 있습니다. 이것들을 끈 채로 조회하는 `steward git`이 있고, 방법은 [git 조회](worktree-and-git.md#git-관리-세션의-git-조회)에 있습니다.
  - 전역 옵션은 `-C <dir>`, `--no-pager` 등 읽기용과 위 `-c` 값만 허용합니다. 경로 인자에 glob(`*?[...]`)이나 `~user`가 있으면 셸 확장과 검사 경로가 달라질 수 있어 차단합니다.
  - `git`·`steward git`의 `cwd`·`-C` 대상이 쓰기 허용 폴더(`notes/`, `allowedWritePaths`) 안이면 차단합니다.
- `gh`: `issue view|list`, `pr view|list|diff|checks|status`, `repo view`, `run view|list`
- `steward`(모든 하위 명령, `steward status`·`steward git` 포함. `steward git`의 인자 검사는 명령 자신이 합니다). 그래서 새 탭에서 임의 명령을 실행하는 하위 명령은 두지 않습니다. `steward terminal launcher`는 새 탭을 열 명령을 출력할 뿐 실행하지 않고, 실행은 hook이 허용하지 않는 `steward-open`이 합니다
- 설정 `managerCommands`로 추가한 명령: 첫 인자가 그 항목의 `subcommands` 중 하나일 때만 허용합니다. 기본값은 없습니다(예전 버전에서 내장 허용하던 도구 명령은 이 설정으로 옮겼습니다. 옮기는 예시는 [추가 관리 명령과 워커 쓰기 경로](configuration.md#추가-관리-명령과-워커-쓰기-경로)에 있습니다).
  - `cwd`와 경로 인자가 쓰기 허용 폴더(`notes/`, `allowedWritePaths`) 안이면 차단합니다. 경로 인자는 경로 옵션(`--repo`·`--dir`·`--path`처럼 이름에 repo·dir·path·root·file·cwd·state·vault·out·config가 든 긴 옵션과 `-C`)의 값과, `/`·`~`가 들었거나 `.`으로 시작하는 인자(`k=v`의 `v` 포함)입니다. 이 값에 glob(`*?[...]`)이나 `~user`가 있거나, 인자 전체가 glob(`*`, `?`, `[ab]*`)이면 차단하고, 제목 같은 다른 인자(`tool task add 'why?'`)는 보지 않습니다.
  - 이 검사는 같은 명령을 `allowedBashPrefixes`로 허용할 때도 그대로 받습니다.
  - 셸·간접 실행 명령과 `git`·`gh`·`steward`는 이 설정에 넣을 수 없습니다(설정 오류).
- 리다이렉션은 `>/dev/null`, `1>/dev/null`, `2>/dev/null`, `&>/dev/null`, `2>&1`, `1>&2`, `>&1`, `>&2`만 허용합니다.
- 명령 치환(`$(`, 백틱), 프로세스 치환(`<(`, `>(`), 변수 확장(`$VAR`), 개행, 백그라운드 `&`, 서브셸 `( )`, 따옴표 밖의 중괄호 `{ }`(중괄호 확장), `sh -c`·`bash -c`·`xargs`·`eval`·`exec`·`source`·`.`는 차단합니다.

설정 `allowedBashPrefixes`로 단어 단위 접두어를 추가할 수 있습니다(예: `"make test"`는 `make test -v`를 허용, `make install`은 차단). 추가한 접두어도 위의 위험 구문 검사는 그대로 받습니다. `sh`, `bash`, `xargs`, `eval` 같은 간접 실행 명령은 접두어로도 허용되지 않습니다.

관리 세션은 `cd`가 막혀 있으므로 `go`·`make`로 시작하는 접두어는 첫 인자 `-C <폴더>`를 건너뛰고 맞춥니다. `["go test", "make test"]`면 `go -C <worktree> test ./...`·`make -C <worktree> test`도 허용되고, 그 폴더가 `notes/`·`allowedWritePaths` 아래이거나 glob·`~user`·`..`를 쓰면 막습니다. `go`·`make` 같은 실행기로 시작하는 접두어는 워커가 바꾼 코드를 관리 세션 권한으로 실행한다는 뜻이라, 설정을 읽을 때마다 stderr에 경고가 나옵니다(동작은 막지 않음).

차단하면 상태 폴더 `events.jsonl`에 `hook_denied` 이벤트(도구 이름과 사유 분류, Bash는 처음 막힌 명령의 종류 `kind`)를 남깁니다. 명령 원문·인자·경로는 남기지 않고, 잠금을 기다리지 않아 빠질 수 있습니다. 집계는 [report](report.md)에서 봅니다.

> 주의: `allowedBashPrefixes`는 접두어 뒤의 인자를 검사하지 않습니다. `"make"`처럼 짧게 넣으면 `make install`·`make -f 다른파일` 등 쓰기를 하는 호출까지 모두 허용되므로, 인자까지 포함한 가장 좁은 접두어를 넣으세요.

## 관리 세션에만 hook 걸기

hook을 저장소의 `.claude/settings.json`에 넣지 마세요. worktree는 추적 파일을 그대로 체크아웃하므로 **워커 세션까지 모든 수정이 막힙니다**.
사용자 전역 설정(`~/.claude/settings.json`)에 넣어도 모든 세션에 걸립니다.

관리 세션만 전용 설정 파일로 띄웁니다. `claude --settings <파일>`은 기존 설정에 그 파일을 더해 읽습니다.

1. 전용 설정 파일을 만듭니다. 위치는 자유지만 steward 설정 폴더 옆을 권합니다.

   `~/.config/steward/claude-settings.json`

   ```json
   {
     "hooks": {
       "PreToolUse": [
         {
           "matcher": "*",
           "hooks": [
             { "type": "command", "command": "steward hook pre-tool-use || exit 2", "timeout": 10 }
           ]
         }
       ]
     }
   }
   ```

   `steward`가 PATH에 없다면 `command`에 설치 경로를 적습니다(예: `$HOME/.local/bin/steward hook pre-tool-use || exit 2`).

   > **`|| exit 2`를 빼지 마세요.** Claude Code는 hook 종료 코드가 0·2가 아니면(명령을 못 찾음 127, 실행 권한 없음 126 등) 막지 않는 오류로 보고 도구를 **그대로 실행**합니다. `steward`가 PATH에 없거나 실행되지 않을 때도 차단되도록 실패를 종료 코드 2로 바꿉니다. 시간 초과도 같은 이유로 통과되므로 `timeout`을 너무 짧게 두지 마세요.

2. 관리 세션만 이 파일로 시작합니다.

   ```sh
   claude --settings ~/.config/steward/claude-settings.json
   ```

   자주 쓰면 셸 설정에 별칭을 둡니다.

   ```sh
   alias steward-session='claude --settings "$HOME/.config/steward/claude-settings.json"'
   ```

3. 워커는 평소처럼 `--settings` 없이 각 worktree에서 띄웁니다. 워커에는 hook이 걸리지 않습니다.

   `steward-open [repo]`로 열면 이 명령에 설정 `projects`에 등록된 프로젝트 루트와 메모 폴더를 `--add-dir`로 더합니다(등록이 없으면 위 명령 그대로). 관리 세션이 실행 위치 밖의 등록된 저장소를 읽고 `notes/`에 쓸 때 claude 작업 폴더 제한에 걸리지 않게 하려는 것이고, hook의 쓰기 허용은 바뀌지 않습니다. 직접 `claude`로 띄운다면 `steward project launch-args --cwd <실행 위치>`가 출력하는 인자(인자마다 NUL로 끝남)를 같은 방식으로 붙입니다. 자세한 내용은 [project](projects.md)에 있습니다.

### 주의

- hook은 읽기 도구의 경로를 막지 않습니다. 관리 세션이 실행 위치 밖 파일을 읽지 못하거나 `notes/` 쓰기마다 승인을 묻는다면 claude 작업 폴더 제한일 가능성이 큽니다(claude 동작은 미검증). `steward project doctor --read|--write <경로>`로 막는 계층을 나눠 봅니다.
- 관리 세션의 `Task`/`Agent` 서브에이전트는 기본으로 차단됩니다. `allowedTools`로 허용해도 서브에이전트는 **같은 세션의 hook을 받으므로** 코드·문서 수정은 worktree의 별도 워커 세션에 맡겨야 합니다.
- `allowedWritePaths`나 `STEWARD_CONFIG`가 설정 폴더(`config.json`, `claude-settings.json`)나 상태 폴더의 기록 파일을 덮으면 설정 오류로 보고 모든 도구를 차단합니다. 관리 세션이 허용 목록을 스스로 넓히지 못하게 하기 위해서입니다.
- 설정 파일(`~/.config/steward/config.json`)이 깨지면 hook은 `Read`까지 포함해 모든 도구를 차단합니다. 관리 세션 밖에서 설정을 고친 뒤 다시 시작하세요.
- hook은 Claude Code에만 걸립니다. 관리 세션을 다른 CLI로 띄우는 경우는 Phase 1 범위 밖입니다.

## hook 없는 관리 세션 등록(session-touch)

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

## Codex 관리 세션 등록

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

## 상태 보기

관리 세션의 현황은 `steward status` 하나로 봅니다(별도 앱 없음). hook이 `steward` 명령을 모두 허용하므로 관리 세션 안에서 그대로 실행할 수 있습니다.

- 관리 세션(Bash 도구): `steward status --compact` 또는 `steward status --json`. 한 번 출력하고 끝납니다.
- 사람이 보는 대시보드: 다른 터미널 창·tmux 분할에서 `steward status --watch`. 끝나지 않는 명령이므로 관리 세션의 Bash 도구로 실행하지 않습니다.
- `steward status`는 상태 파일과 git을 읽기만 합니다. 상태 파일·`events.jsonl`은 계속 `steward` 명령만 씁니다(관리 세션의 쓰기 허용은 `notes/`뿐).

## 동작 확인

hook 연결은 `steward`가 없을 때도 차단되는지까지 확인합니다.

```sh
echo '{}' | sh -c 'steward-없음 hook pre-tool-use || exit 2'; echo "종료 코드: $?"
# → 종료 코드: 2 (Claude Code가 차단)
```

```sh
echo '{"tool_name":"Edit","tool_input":{"file_path":"/tmp/x.go"}}' | steward hook pre-tool-use
# → 차단 JSON 출력, 종료 코드 0

echo '{"tool_name":"Bash","tool_input":{"command":"git status"}}' | steward hook pre-tool-use
# → 출력 없음(허용), 종료 코드 0

echo '{"tool_name":"Bash","tool_input":{"command":"git push"}}' | steward hook pre-tool-use
# → 차단 JSON 출력, 종료 코드 0
```

등록 전용 hook(`session-touch`, `codex-session`)은 판정하지 않고 아무것도 출력하지 않으며 언제나 종료 코드 0입니다.

```sh
echo '{"tool_name":"Bash","tool_input":{"command":"steward status"},"session_id":"…","transcript_path":"…","cwd":"…"}' | steward hook session-touch
echo '{"session_id":"thread-…","transcript_path":"…","cwd":"…","model":"…"}' | steward hook codex-session
```

## 설정 파일 예시

`~/.config/steward/config.json` (없으면 기본값으로 동작합니다. 모르는 키가 있으면 오류로 보고 차단합니다)

```json
{
  "maxWorkers": 3,
  "worktreeDir": "~/work/steward-wt",
  "allowedTools": ["mcp__notes__search"],
  "allowedWritePaths": ["~/notes/steward"],
  "allowedBashPrefixes": ["make test", "go test"]
}
```
