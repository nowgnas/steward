`steward worker run --cli codex -- codex exec ...`를 비대화형 환경에서 실행하면, stdin이 터미널이 아닌 열린 파이프일 때(관리 세션의 Bash 도구 등) codex가 "Reading additional input from stdin. Close stdin to start the turn."을 내고 시작하지 않은 채 멈춥니다. `worker start`는 stdin을 비워 두어 문제가 없지만 `worker run`은 받은 stdin을 그대로 넘깁니다.

고쳐 주세요.

- `worker run`은 stdin이 파이프·소켓이면 워커에 넘기지 않고(빈 입력), 넘기지 않았다는 안내를 stderr에 한 줄 남깁니다. 터미널이거나 파일을 리다이렉트한 stdin은 지금처럼 넘깁니다.
  - 안내 문구는 정확히 `steward: stdin(파이프)을 워커에 넘기지 않습니다. 넘기려면 --stdin` 한 줄입니다(소켓도 같은 문구). 워커가 정상 종료하면 steward가 stderr에 쓰는 것은 이 한 줄뿐입니다.
  - 넘기지 않으면 워커는 바로 EOF를 받습니다. 파이프의 쓰는 쪽이 계속 열려 있어도 워커가 끝나면 `worker run`도 끝나고, 종료 코드는 지금처럼 워커의 값입니다.
  - 일반 파일을 리다이렉트한 stdin은 내용을 그대로 넘기고 안내를 남기지 않습니다(stderr 비어 있음).
- 정말 넘겨야 할 때를 위해 `--stdin` 옵션을 두면 파이프 입력도 그대로 넘깁니다. 다른 `worker run` 옵션처럼 명령 구분자 `--` 앞에 씁니다: `steward worker run --cli codex --dir <worktree> --stdin -- codex exec ...`. 이때는 안내를 남기지 않습니다.
- stdin 처리(터미널·파이프·파일·옵션)를 확인하는 테스트를 더하고, README와 cos 스킬의 `worker run` 설명에 이 동작을 적어 주세요.
