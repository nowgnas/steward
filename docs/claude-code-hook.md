# Claude Code hook 연결

`steward hook pre-tool-use`는 Claude Code의 `PreToolUse` hook으로 동작해 **관리 세션**이 코드·문서를 직접 고치지 못하게 막습니다.
워커 세션은 같은 저장소의 worktree에서 실제로 코드를 고쳐야 하므로, hook이 워커에는 걸리지 않게 연결하는 것이 핵심입니다.

## 판정 규칙 요약

| 입력 | 판정 |
| --- | --- |
| `Read`, `Grep`, `Glob`, `LS`, `NotebookRead`, `WebFetch`, `WebSearch`, `TodoWrite`, `TodoRead`, `Task`, `Agent`, `AskUserQuestion`, `Skill`, `ExitPlanMode`, `EnterPlanMode`, `BashOutput`, `TaskOutput`, `KillShell`, `KillBash`, `ListMcpResourcesTool`, `ReadMcpResourceTool` | 허용 |
| 설정 `allowedTools`에 있는 도구(`Bash`, `Edit`, `Write`, `MultiEdit`, `NotebookEdit`는 넣을 수 없음) | 허용 |
| `Edit`, `Write`, `MultiEdit`, `NotebookEdit` | 상태 폴더의 `notes/`·`allowedWritePaths` **아래**일 때만 허용(`.git` 경로·`..` 포함 경로는 차단) |
| `Bash` | 허용 목록에 있는 읽기·조회 명령만 허용(아래) |
| 그 밖의 모든 도구(`mcp__...` 포함) | 차단 |
| JSON 파싱 실패, `tool_name` 누락, 설정 파일 오류, 판단할 수 없는 입력 | 차단(fail-closed) |

허용이면 아무것도 출력하지 않고, 차단이면 아래 JSON을 출력합니다. 두 경우 모두 종료 코드는 0입니다.
판정을 출력한 뒤 입력의 `session_id`·`transcript_path`·`cwd`로 관리 세션을 상태 폴더의 `sessions.json`에 남깁니다(`steward status`의 Sessions용). `transcript_path`가 claude 세션 기록 루트 아래일 때만 남기고, 실패해도 판정·종료 코드는 바뀌지 않습니다. 자세한 규칙은 README의 [세션 컨텍스트](../README.md#세션-컨텍스트-sessions)에 있습니다.

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"steward는 관리만 합니다: 코드·문서 수정은 steward wt create <slug>로 worktree를 만든 뒤 그 worktree의 워커 세션에 맡겨 주세요. 메모는 상태 폴더의 notes/ 아래에만 쓸 수 있습니다."}}
```

### 쓰기 경로

- 쓸 수 있는 곳은 상태 폴더의 `notes/`(기본 `~/.local/state/steward/notes/`)와 `allowedWritePaths`뿐입니다. `worktrees.json` 같은 상태 기록은 `steward` 명령만 씁니다(관리 세션이 기록을 조작해 정리·게이트 판단을 바꾸지 못하게).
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
- `git`: `status`, `diff`, `ls-files`는 `-c core.fsmonitor=`를 붙인 형태만 허용합니다(`git -c core.fsmonitor= status`, `git -c core.fsmonitor= diff --stat`, `git -c core.fsmonitor= ls-files`). 셋 다 작업 트리와 index를 비교하며 저장소 설정의 `core.fsmonitor` 프로그램을 실행합니다(git 2.47 재현: `diff --stat`·`--cached`·`--no-ext-diff`, `ls-files -m` 포함). `diff`는 커밋끼리 비교할 때는 실행하지 않지만, 인자로 가리지 않고 `diff` 전체에 요구합니다. `log`·`show`·`rev-parse`는 요구하지 않습니다.
  - `log`, `diff`, `show`가 패치를 내거나 내용을 비교하면 저장소 설정의 `diff.external`·textconv 드라이버가 실행되므로 `--no-ext-diff --no-textconv`를 함께 붙인 형태만 허용합니다. 패치 옵션이 하나라도 있으면 통계 옵션이 함께 있어도 패치로 봅니다(`git diff --stat -p`는 둘 다 냄). 패치 옵션: `-p`·`-u`·`--patch`, `-U<n>`·`--unified`, `--patch-with-stat`·`--patch-with-raw`, `--binary`, 머지 diff(`-c`·`--cc`·`--dd`·`-m`·`--remerge-diff`·`--diff-merges=<off·none 외>`, `show --first-parent`), `-W`·`--function-context`·`--word-diff`·`--color-words`·`--inter-hunk-context`, `-L`, pickaxe(`-S`·`-G`·`--pickaxe-regex`·`--pickaxe-all`). 짧은 옵션 묶음(`-sp`)은 글자 하나라도 해당하면 패치로 봅니다. `diff`·`show`는 기본이 패치라, 패치 옵션 없이 `--stat[=…]`·`--shortstat`·`--numstat`·`--dirstat`·`--name-only`·`--name-status`·`--summary`·`--compact-summary`·`--raw`·`--check`·`-s`/`--no-patch`만 있을 때만 그대로 허용합니다. `log`는 패치 옵션이 없으면 그대로 허용합니다.
  - `--ext-diff`, `--textconv`, `--show-signature`, 서명 형식(`%G?`, `%GG` 등 `%G`가 든 인자)은 외부 프로그램(gpg.program 포함)을 실행해 차단합니다. `--output`도 차단합니다.
  - 그 밖에 `rev-parse`, `remote`(인자 없이 이름 목록만. `-v`·`show`·`get-url`은 토큰이 든 URL을 출력해 차단), `tag`(목록), `branch`(목록), `worktree list`.
  - 전역 옵션은 `-C <dir>`, `--no-pager` 등 읽기용과, 외부 프로그램을 끄는 정확한 `-c` 값만 허용합니다: `-c core.fsmonitor=`, `-c log.showSignature=false`, `-c core.hooksPath=/dev/null`. 그 밖의 `-c`(`core.pager` 등)는 차단합니다. `log`·`show`는 `-c log.showSignature=false`를 붙이고 형식을 명령줄에서 명시한 형태만 허용합니다(`git -c log.showSignature=false log --oneline -1`, `git -c log.showSignature=false show --stat --oneline HEAD`). 저장소 설정의 `log.showSignature=true`나 `format.pretty`·`pretty.<이름>` 별칭에 든 `%G`가 서명된 커밋에서 gpg.program을 실행할 수 있기 때문입니다(`-c log.showSignature=false`만으로는 `format.pretty`를 막지 못함). 형식으로는 `--oneline`, 내장 이름의 `--pretty=<oneline|short|medium|full|fuller|reference|email|raw>`, `%`가 든 `--format=…`·`--pretty=…`와 `format:…`·`tformat:…` 형식만 받습니다. `%`가 없는 `--format=X`는 `--pretty=X`처럼 설정 `pretty.X` 별칭으로 해석되므로 내장 이름이 아니면 차단합니다. 서명(`%G…`)·reflog(`%g…`) 자리표시자는 수식자(`%+G?`, `%-GG`, `% GS`)가 붙어도 차단합니다. `-c diff.external=`(빈 값)은 git이 빈 이름의 프로그램을 실행하려다 실패해 허용하지 않습니다. 경로 인자에 glob(`*?[...]`)이나 `~user`가 있으면 셸 확장과 검사 경로가 달라질 수 있어 차단합니다.
  - 알려진 한계: `status`·`ls-files`·작업 트리를 비교하는 `diff`는 작업 트리 파일을 읽으며 `.gitattributes`의 `filter=<이름>`과 저장소 설정의 `filter.<이름>.clean`·`process`를 실행할 수 있습니다(git 2.47 재현). 이를 끄는 git 옵션은 확인하지 못했습니다. 워커가 설정을 심었을 수 있는 저장소에서는 작업 트리를 읽지 않는 `git diff --cached --stat`, `git diff <커밋> <커밋> --stat`, `git show`, `git log`를 쓰세요(`diff --cached`에도 `-c core.fsmonitor=`는 필요합니다).
  - `git`의 `cwd`·`-C` 대상과 `forge`의 경로 인자·`cwd`가 쓰기 허용 폴더(`notes/`, `allowedWritePaths`) 안이면 차단합니다. `forge`의 경로 인자는 경로 옵션(`--repo`·`--dir`·`--path`처럼 이름에 repo·dir·path·root·file·cwd·state·vault·out·config가 든 긴 옵션과 `-C`)의 값과, `/`·`~`가 들었거나 `.`으로 시작하는 인자(`k=v`의 `v` 포함)입니다. 이 값에 glob(`*?[...]`)이나 `~user`가 있으면 차단하고, 제목 같은 다른 인자(`forge task add 'why?'`)는 보지 않습니다.
- `gh`: `issue view|list`, `pr view|list|diff|checks|status`, `repo view`, `run view|list`
- `steward`(모든 하위 명령, `steward status` 포함), `forge status|list|card|verify|task|confirm-plan`
- 리다이렉션은 `>/dev/null`, `1>/dev/null`, `2>/dev/null`, `&>/dev/null`, `2>&1`, `1>&2`, `>&1`, `>&2`만 허용합니다.
- 명령 치환(`$(`, 백틱), 프로세스 치환(`<(`, `>(`), 변수 확장(`$VAR`), 개행, 백그라운드 `&`, 서브셸 `( )`, 따옴표 밖의 중괄호 `{ }`(중괄호 확장), `sh -c`·`bash -c`·`xargs`·`eval`·`exec`·`source`·`.`는 차단합니다.

설정 `allowedBashPrefixes`로 단어 단위 접두어를 추가할 수 있습니다(예: `"make test"`는 `make test -v`를 허용, `make install`은 차단). 추가한 접두어도 위의 위험 구문 검사는 그대로 받습니다. `sh`, `bash`, `xargs`, `eval` 같은 간접 실행 명령은 접두어로도 허용되지 않습니다.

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

### 주의

- 관리 세션 안에서 `Task`/`Agent`로 띄운 서브에이전트는 **같은 세션의 hook을 받습니다**. 코드 수정은 서브에이전트가 아니라 worktree의 별도 워커 세션에 맡겨야 합니다.
- `allowedWritePaths`나 `STEWARD_CONFIG`가 설정 폴더(`config.json`, `claude-settings.json`)나 상태 폴더의 기록 파일을 덮으면 설정 오류로 보고 모든 도구를 차단합니다. 관리 세션이 허용 목록을 스스로 넓히지 못하게 하기 위해서입니다.
- 설정 파일(`~/.config/steward/config.json`)이 깨지면 hook은 `Read`까지 포함해 모든 도구를 차단합니다. 관리 세션 밖에서 설정을 고친 뒤 다시 시작하세요.
- hook은 Claude Code에만 걸립니다. 관리 세션을 다른 CLI로 띄우는 경우는 Phase 1 범위 밖입니다.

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

echo '{"tool_name":"Bash","tool_input":{"command":"git -c core.fsmonitor= status"}}' | steward hook pre-tool-use
# → 출력 없음(허용), 종료 코드 0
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
