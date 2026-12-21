# Claude Code hook 연결

`steward hook pre-tool-use`는 Claude Code의 `PreToolUse` hook으로 동작해 **관리 세션**이 코드·문서를 직접 고치지 못하게 막습니다.
워커 세션은 같은 저장소의 worktree에서 실제로 코드를 고쳐야 하므로, hook이 워커에는 걸리지 않게 연결하는 것이 핵심입니다.

## 판정 규칙 요약

| 입력 | 판정 |
| --- | --- |
| `Read`, `Grep`, `Glob`, `LS`, `WebFetch`, `WebSearch`, `TodoWrite`, `TodoRead`, `Task`, `Agent`, `AskUserQuestion`, `Skill` | 허용 |
| 설정 `allowedTools`에 있는 도구(`Bash`, `Edit`, `Write`, `MultiEdit`, `NotebookEdit`는 넣을 수 없음) | 허용 |
| `Edit`, `Write`, `MultiEdit`, `NotebookEdit` | 상태 폴더·`allowedWritePaths` **아래**일 때만 허용 |
| `Bash` | 허용 목록에 있는 읽기·조회 명령만 허용(아래) |
| 그 밖의 모든 도구(`mcp__...` 포함) | 차단 |
| JSON 파싱 실패, `tool_name` 누락, 설정 파일 오류, 판단할 수 없는 입력 | 차단(fail-closed) |

허용이면 아무것도 출력하지 않고, 차단이면 아래 JSON을 출력합니다. 두 경우 모두 종료 코드는 0입니다.

```json
{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"steward는 관리만 합니다: 워커에 맡겨 주세요"}}
```

### 쓰기 경로

- 상대 경로는 입력의 `cwd` 기준으로 바꿉니다(`cwd`가 없으면 차단).
- 경로를 정리한 뒤 존재하는 가장 깊은 상위 폴더의 심볼릭 링크를 풀어서 비교합니다. 상태 폴더 안의 링크로 저장소를 가리키는 우회는 막힙니다.
- 허용 루트와 `filepath.Rel`로 비교하므로 `~/.local/state/steward-evil/` 같은 접두사 함정도 막힙니다.

### Bash

명령을 따옴표 밖의 `&&`, `||`, `;`, `|`로 나누고 **모든 조각이 허용 목록을 통과해야** 허용합니다.

- 허용 명령: `ls`, `cat`, `head`, `tail`, `wc`, `pwd`, `which`, `echo`, `printf`, `grep`, `rg`, `fd`, `stat`, `file`, `tree`, `env`, `date`, `uname`, `ps`, `true`, `false`, `find`(`-delete`·`-exec` 등 제외)
  - 쓰기·실행 옵션은 차단: `rg --pre`, `fd -x/-X/--exec*`, `tree -o/--output/-R`, `file -C/--compile`, `date -s/--set`. GNU 긴 옵션 약어(`--compi`, `--se` 등)도 접두어로 막습니다.
- `git`: `status`, `log`, `diff`, `show`, `rev-parse`, `ls-files`(`--output`, `--ext-diff`, `--textconv` 제외), `remote`(인자 없음, `-v` 단독, `show`, `get-url`), `tag`(목록), `branch`(목록), `worktree list`. 전역 옵션은 `-C <dir>`, `--no-pager` 등 읽기용만 허용하고 `-c`는 차단합니다.
- `gh`: `issue view|list`, `pr view|list|diff|checks|status`, `repo view`, `run view|list`
- `steward`, `herdr`, `forge status|list|card|verify|task|confirm-plan`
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
             { "type": "command", "command": "steward hook pre-tool-use", "timeout": 10 }
           ]
         }
       ]
     }
   }
   ```

   `steward`가 PATH에 없다면 `command`에 설치 경로를 적습니다(예: `$HOME/.local/bin/steward hook pre-tool-use`).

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
- 설정 파일(`~/.config/steward/config.json`)이 깨지면 hook은 `Read`까지 포함해 모든 도구를 차단합니다. 관리 세션 밖에서 설정을 고친 뒤 다시 시작하세요.
- hook은 Claude Code에만 걸립니다. 관리 세션을 다른 CLI로 띄우는 경우는 Phase 1 범위 밖입니다.

## 동작 확인

```sh
echo '{"tool_name":"Edit","tool_input":{"file_path":"/tmp/x.go"}}' | steward hook pre-tool-use
# → 차단 JSON 출력, 종료 코드 0

echo '{"tool_name":"Bash","tool_input":{"command":"git status"}}' | steward hook pre-tool-use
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
