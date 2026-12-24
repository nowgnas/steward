`steward wt create`는 지금 로컬 기본 브랜치에서 worktree를 만들어, 메인 체크아웃을 오래 갱신하지 않으면 워커가 낡은 기준에서 일을 시작합니다. 기본 생성 기준을 원격 최신으로 바꿔 주세요.

- 설정 `worktreeBase`(`remote`·`local`, 기본 `remote`)와 `wt create`·`worker start`의 `--base-from remote|local` 플래그를 더합니다. 플래그가 설정보다 우선합니다.
- `remote`면 메인 저장소에서 제한 시간 안에 `origin`을 fetch하고 `origin/<기준 브랜치>`에서 만듭니다. 로컬 기본 브랜치(`main`)는 움직이지 않습니다. linked worktree 안에서 실행해도 메인 저장소의 설정을 씁니다.
- fetch가 실패하면 이미 받아 둔 `origin/<기준 브랜치>`로, 그것도 없으면 로컬 브랜치로 대체하고, 실제로 쓴 기준 ref와 fetch 결과를 출력(`--json` 포함)에 남깁니다. fetch가 인증을 기다리거나 끝나지 않는 일이 없게 시간 제한과 출력 파이프 대기 제한을 둡니다.
- 기준 ref가 없던 예전 worktree 기록도 그대로 읽혀야 합니다.
- 실제 bare 원격과 클론으로 생성 기준, 대체 동작, 플래그 우선순위, 예전 기록 호환을 확인하는 테스트를 더하고 README를 고쳐 주세요.
