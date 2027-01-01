`steward wt create`는 지금 로컬 기본 브랜치에서 worktree를 만들어, 메인 체크아웃을 오래 갱신하지 않으면 워커가 낡은 기준에서 일을 시작합니다. 기본 생성 기준을 원격 최신으로 바꿔 주세요.

- 설정 `worktreeBase`(`remote`·`local`, 기본 `remote`)와 `wt create`·`worker start`의 `--base-from remote|local` 플래그를 더합니다. 플래그가 설정보다 우선합니다.
  - 잘못된 `--base-from` 값은 사용법 오류(종료 코드 2), 설정의 잘못된 `worktreeBase` 값은 키 이름(`worktreeBase`)을 담은 설정 오류(종료 코드 1)이고, 둘 다 worktree를 만들지 않습니다.
  - `local`이면 fetch하지 않고 지금처럼 로컬 기준 브랜치에서 만듭니다.
  - `worker start`는 이미 만든 worktree에서 워커를 띄우므로, `--base-from`을 받아도(잘못된 값은 사용법 오류) 기존 worktree를 다시 만들지 않습니다.
- `remote`면 메인 저장소에서 제한 시간 안에 `origin`을 fetch하고 `origin/<기준 브랜치>`에서 만듭니다. 로컬 기본 브랜치(`main`)는 움직이지 않습니다. linked worktree 안에서 실행해도 메인 저장소의 설정을 씁니다(linked worktree의 worktree별 설정은 fetch에 영향을 주지 않음).
- fetch가 실패하면 이미 받아 둔 `origin/<기준 브랜치>`로, 그것도 없으면 로컬 브랜치로 대체하고, 실제로 쓴 기준 ref와 fetch 결과를 출력(`--json` 포함)에 남깁니다. fetch가 인증을 기다리거나 끝나지 않는 일이 없게 시간 제한과 출력 파이프 대기 제한을 둡니다.
  - `--json` 출력에는 지금 키에 더해 `baseRef`(실제로 쓴 기준 ref, `origin/main`이나 `main`처럼 `refs/` 접두어 없이)와 `fetched`(fetch가 성공했는지, `local` 모드와 실패는 `false`)를 넣습니다. `baseCommit`은 실제로 쓴 기준 커밋입니다.
  - 텍스트 출력에도 실제로 쓴 기준 ref를 보입니다.
  - fetch 실패 이유는 경고로 남깁니다: 텍스트는 stderr, `--json`은 지금의 `warnings`입니다.
  - fetch 제한 시간은 30초입니다. fetch가 끝나지 않거나 fetch가 남긴 자식 프로세스가 출력 파이프를 잡고 있어도, 제한 시간 뒤 몇 초 안에 대체 기준으로 만들고 끝납니다.
- 기준 ref가 없던 예전 worktree 기록(`worktrees.json`)도 그대로 읽혀야 합니다. 그 worktree에서 `worker run`·`wt list`가 지금처럼 동작합니다.
- 실제 bare 원격과 클론으로 생성 기준, 대체 동작, 플래그 우선순위, 예전 기록 호환을 확인하는 테스트를 더하고 README를 고쳐 주세요.
