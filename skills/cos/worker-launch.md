# cos — 워커 실행 세부 절차

이 파일은 cos 스킬(`SKILL.md`)의 3단계·5단계에서 가리키는 상세 절차다. 워커를 `--mode terminal`이나 특정 터미널로 띄울 때, `steward worker run`으로 CLI 인자를 직접 정할 때, claude 워커의 허용 도구(`--allowedTools`)가 기본 목록으로 부족할 때, 워커가 worktree 밖 폴더나 git 쓰기 경로를 써야 할 때, stdin을 넘겨야 할 때 읽는다. 지시문을 `notes/` 파일로 넘기는 것과 워커 CLI를 직접 실행하지 않는 것은 `SKILL.md` 본문이 기준이다.

## 쓰기 허용 폴더와 git 쓰기 경로

- 설정 `workerWritableDirs`에 적은 폴더(예: 작업 도구의 상태 폴더)는 예외로, `worker start`가 codex·claude 워커에 쓰기 허용한다(`--dry-run`의 `쓰기:` 줄로 확인).
- codex 워커에는 `worker start`가 worktree의 git 쓰기 경로(gitdir·공통 디렉터리의 `objects`·`refs`·`logs`, hooks·config 제외)도 자동으로 허용해 워커가 커밋할 수 있다(`--dry-run`의 `git:` 줄로 확인, `worker run`은 `--git-dirs`를 붙일 때만).

## 터미널 모드

- 사용자가 터미널을 지정하면 `--terminal <이름>`을 붙이고, 이름은 `steward terminal list`로 확인한다.
- `--mode terminal`(설정 `terminal`의 터미널 새 탭에 대화형으로, 기본 macOS Terminal.app, 바로 돌아옴)은 사람이 지켜보거나 이어서 대화해야 한다고 요청한 작업에만 쓴다.

## `worker run`으로 직접 인자 정하기

- 워커 CLI를 직접 실행하지 않는다. 직접 인자를 정해야 할 때만 `steward worker run --cli <cli> --dir <worktree 경로> -- <cli> <인자...>`를 쓴다. 인자는 CLI별 허용 목록(저장소 `docs/workers.md`의 `worker run` "옵션 허용 목록")에 있는 옵션만 받는다. 권한·샌드박스·설정·프로필·플러그인·MCP를 바꾸는 옵션(`--yolo`, `-c/--config`, `-p/--profile`, `--settings`, `--plugin-dir`, `--mcp-config`, `--permission-mode bypassPermissions`, `--sandbox danger-full-access` 등)과 `--add-dir`, CLI 하위 명령(`mcp`·`login` 등)과 하위 명령 이름 모양의 한 단어 영문 지시문은 거부된다(두 단어 이상으로 쓴다). 설정 `workerWritableDirs`의 폴더는 steward가 허용한다(`worker run`은 `--writable-dirs`를 붙일 때만). codex의 git 쓰기 경로도 같은 방식이다(`--git-dirs`).
- `worker run`은 stdin이 파이프·소켓이면 넘기지 않는다(필요하면 `--stdin`). 터미널·일반 파일·문자 장치는 그대로 넘기며, `*os.File`이 아닌 비터미널 reader도 기본으로 넘기지 않는다.

## claude 워커의 지시문 위치와 허용 도구

`claude -p`의 지시문은 `--allowedTools`처럼 값을 여러 개 받는 옵션보다 **앞에** 둔다(뒤에 두면 지시문이 도구 이름으로 먹힌다). 기본 권한은 `--permission-mode acceptEdits`에 작업에 필요한 도구만 담은 `--allowedTools`(쉼표 구분)를 더해 준다. `worker start`는 이미 `claude -p <지시문> --model <모델> --permission-mode acceptEdits --allowedTools <기본 목록>` 순서로 조립한다. 기본 목록은 Go 저장소 예시인 검증·로컬 커밋용 고정 인자 Bash(`git status`·`diff`·`diff --stat|--cached`·`log --oneline -20`·`show --stat HEAD`·`add -A`, 끝 와일드카드는 `git commit -m:*` 하나, `make test|vet`, `go test|vet|build ./...`, `gofmt -l .`)이고 `git push`는 없다(`--dry-run`의 `tools:` 줄로 확인). 기본 목록으로 부족할 때만 사람에게 설정 `workerAllowedTools.claude`(기본 목록을 통째로 대체)를 요청하거나 `worker run`으로 직접 조립한다. `worker run`의 `--allowedTools`는 설정과 같은 기준으로 넓은 항목(제한 없는 `Bash`, git push, 셸·인터프리터·네트워크 명령, 앞·중간 와일드카드)을 거부한다. 넓은 항목은 사람이 설정에 적은 것만 통과한다. 넓은 설정 항목은 막히지 않고 `tools:` 아래 `경고:` 줄로 보이니, 경고가 있으면 보고에 적는다. 허용 목록은 격리 경계가 아니다(테스트로 워커 코드가 실행됨). 격리가 필요하면 codex(샌드박스)에 맡긴다. 예: `steward worker run --cli claude --dir <worktree> -- claude -p "<한 줄 지시문>" --permission-mode acceptEdits --allowedTools "Bash(make test),Bash(git add -A),Bash(git commit -m:*)"`.
