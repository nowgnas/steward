# 공통 규약

steward를 구현·리뷰·테스트하는 사람과 에이전트가 함께 따르는 규약입니다. 규약의 기준은 이슈 #1(본문, "리뷰 반영 (2026-12-21)", "설계 방향 전환 (2026-12-21)" 절)이고, 이 문서는 그 내용을 지금 코드에 맞춰 한곳에 모은 정리본입니다. 이슈 본문과 지금 코드가 다른 곳은 맨 아래 "이슈 #1 본문과 달라진 점"에 적었습니다.

규약을 바꾸려면 먼저 이슈 #1에 코멘트로 제안하고 sangwon의 확인을 받은 뒤, 이 문서와 README를 함께 고칩니다. 새 명령(`review`, `worker` 등)이나 패키지(`internal/...`)를 추가하는 것은 사전 확인 대상이 아니며, 추가하면 README와 `steward help`를 갱신합니다.

## 범위

- `steward`는 새 하네스를 0부터 만들지 않습니다. 관리 세션(Chief of Staff) 패턴을 기존 도구 위에 얇게 얹고, 별도 현황판 앱 없이 단일 터미널(`steward status`) 안에서 상태 확인과 관리를 끝냅니다. 관리 세션은 관리만 하고 작업은 모두 워커 세션이 합니다([작업 위임 원칙](delegation.md)).
- `forge`가 하는 일(작업 단계·게이트·작업 상태·증거·vault 게시)은 다시 만들지 않습니다.

## 기술 스택

- Go 표준 라이브러리만 씁니다. 외부 모듈을 추가하지 않습니다(`go.mod`에 `require` 없음). 꼭 필요하면 이슈에 이유를 적고 sangwon의 확인을 받습니다. 대시보드 렌더링도 ANSI escape sequence와 시그널 처리만으로 합니다.
- 단일 바이너리 `steward`. 지원 대상은 macOS arm64·amd64, Linux amd64·arm64이고 `make dist`로 4개 대상을 크로스컴파일합니다.
- `go.mod`의 `go` 줄이 최소 Go 버전입니다. `toolchain` 줄은 두지 않고, CI가 최소 버전으로도 검증합니다.

## 레포 구조

현재 구조는 README의 "레포 구조"를 따릅니다. 원칙은 다음과 같습니다.

- `cmd/steward/`는 서브커맨드 분기와 입출력만 맡고, 판단 로직은 `internal/<기능>/` 패키지에 둡니다.
- 관리 세션 스킬은 `skills/cos/`(설치 이름 `cos`), 사람이 읽는 배정표는 `routing.md`, 설치 스크립트는 `scripts/install.sh`, 설계·설정 문서는 `docs/`에 둡니다.
- `routing.md`의 표는 `steward route --table --markdown` 출력과 같아야 합니다(테스트로 확인).

## CLI

- 명령과 플래그의 기준은 `steward help`와 README의 "기능" 표입니다.
- `route` 뒤 첫 인자가 `-`로 시작하지 않으면 하위 명령으로 봅니다(`steward route report`). 다른 명령도 하위 명령을 늘릴 때 이 규칙을 따릅니다.
- 사람이 읽는 출력은 한국어, 기계용 출력은 `--json`입니다. `--json` 출력에는 스키마 `version` 필드를 둡니다.
- CLI 식별자는 `claude`, `codex`, `agy`, `cursor`입니다. 모델명과 CLI 이름을 섞지 않습니다.
- 문서·스킬이 없는 명령이나 플래그를 가리키지 않는지는 `steward harness check`로 확인합니다. 저장소의 `skills/cos`, `routing.md`, `README.md`, 이 문서는 테스트로 확인합니다.

### 종료 코드

| 코드 | 뜻 | 쓰는 곳 |
| --- | --- | --- |
| 0 | 성공 | 모든 명령. hook은 차단할 때도 0(JSON 결정으로 알림) |
| 1 | 실행 오류 | 파일·git·상태 파일 오류 등. `worker update`의 거부된 전이(완료 되돌리기·상한, 열린 리뷰 게이트가 있는 done 전환은 `--force` 필요) |
| 2 | 사용법 오류 | 모르는 명령·플래그·값 |
| 3 | 사용 가능한 CLI 없음 | `route --live`(모든 후보가 쿨다운) |
| 4 | 판단 불가 | `review check`(등급표에 없는 모델) |
| 5 | 검사 불통과·정책 차단 | `review check`(등급 미달·같은 계열), `handoff check` 충돌, `worker doctor`·`project doctor` 막는 항목, `retro --create-pr` 정책 차단(`retro.enabled`·`allowedRepos`) |

경고만 내는 점검(`task check`, `harness check`)과 `worker update --status done`의 경고(근거 대조 불일치·보존된 기록에 리뷰 판정 없음, `--force`로 넘긴 열린 게이트)는 경고가 있어도 0입니다.

## 경로·상태·설정

- 경로 결정 순서는 macOS·Linux가 같습니다(`os.UserConfigDir`를 쓰지 않음).
  - 설정 파일: `STEWARD_CONFIG` → `$XDG_CONFIG_HOME/steward/config.json` → `~/.config/steward/config.json`
  - 상태 폴더: `STEWARD_STATE_DIR` → 설정 `stateDir` → `$XDG_STATE_HOME/steward` → `~/.local/state/steward`
- 저장소 경로는 실행 위치의 git 저장소나 `--repo`로 정합니다. 특정 머신의 절대 경로를 코드나 설정 기본값에 넣지 않습니다.
- 설정 파일은 없어도 됩니다. 모르는 키나 형식 오류는 설정 오류입니다(hook은 차단).
- 상태 파일은 `steward` 명령으로만 씁니다. 관리 세션은 hook에 따라 상태 폴더의 `notes/`에만 쓸 수 있고, 설정 폴더나 상태 폴더(메모 폴더 밖)를 덮는 `allowedWritePaths`는 설정 오류입니다.
- 상태 파일에는 코드 본문 대신 작업 이름·경로·상태·CLI 이름만 기록합니다. 절대 경로가 들어가므로 상태 폴더는 백업·동기화 대상이 아닙니다.
- 상태·설정 파일과 `--json` 출력에 스키마 `version` 필드를 두고, 모르는 버전은 오류로 처리합니다.
- 시각은 UTC RFC3339로 저장하고, 사람에게 보여 줄 때만 KST로 바꿉니다.
- 잠금은 `syscall.Flock`, 쓰기는 같은 폴더의 임시 파일 → fsync → rename입니다(`internal/state`).

## 경계·보안

- 회사 코드와 비밀값은 맥 로컬 밖으로 옮기지 않습니다. 회사 작업의 알림·동기화는 기본 꺼짐이고, 코드 없이 요약만 다룹니다.
- 토큰·비밀값은 파일이나 로그에 쓰지 않습니다. Slack 알림 토큰도 환경 변수 이름만 설정에 둡니다.
- 레포는 공개(public) 저장소입니다. 커밋·이슈·PR·문서에는 회사 코드, 비밀값, 개인정보, 비공개 사업정보를 남기지 않고, 예시 경로는 `/Users/me` 같은 자리표시자로 씁니다.

## 검사와 CI

- 로컬: `make fmt-check`(gofmt 결과 없음), `go vet ./...`, `go test -race ./...`, `make e2e`.
- CI 범위·트리거·사용량 기준은 [`docs/ci.md`](ci.md)에 있습니다.
- hook 성능 목표(바이너리 1회 실행 5ms 미만)는 Linux 박스 기준입니다. macOS는 프로세스 시작 비용 때문에 기록만 합니다.

## 공통 완료 기준

- [ ] `go build ./...`, `go vet ./...`, `go test ./...` 통과
- [ ] `gofmt -l .` 출력 없음
- [ ] 외부 모듈 추가 없음(`go.mod`에 `require` 없음)
- [ ] macOS arm64·amd64, Linux amd64·arm64 빌드 성공(`make dist`)
- [ ] 맥과 VM 어느 쪽에서 실행해도 같은 결과(경로는 환경 변수와 기본 규칙으로 결정)

## 협업 규칙

1. **착수 선언:** 작업을 시작하기 전에 해당 이슈에 코멘트를 남깁니다. 형식은 `착수 선언: <누구> (<환경>) — 브랜치 <브랜치명> — 범위: <단위>`이고, 브랜치명이 비면 무효입니다. 이미 착수 코멘트가 있으면 범위를 나누거나 끝난 뒤 이어서 합니다. 거의 동시에 달리면 먼저 달린 쪽이 우선이고, 늦은 쪽이 범위를 다시 정해 코멘트합니다.
2. **브랜치와 PR:** 변경은 기능 브랜치 → PR로만 올립니다. `main`에 직접 푸시하지 않습니다. PR은 draft로 열고, 수정 라운드 동안은 로컬 검사만 돌린 뒤 최종 리뷰·머지 전에 `gh pr ready`로 바꿔 CI를 돌립니다([`docs/ci.md`](ci.md)).
3. **머지:** merge commit으로 합니다. squash는 쓰지 않습니다.
4. **커밋:** 작은 기능 단위로 나누고 한국어 메시지로 씁니다. 작성자는 이슈 #1 본문 규칙 4번에 적힌 sangwon의 이름·이메일로 합니다(`git -c user.name=… -c user.email=…`). 에이전트가 붙이는 `Co-Authored-By` 트레일러와 PR 생성 문구는 허용합니다.
5. **PR 전 검사:** `go vet ./...`, `go test ./...`를 통과시키고 PR 본문에 실행 결과를 적습니다.
6. **PR 본문:** 연결 이슈와 확인 방법(명령과 기대 결과)을 적습니다. 한 PR로 끝나는 이슈는 `Closes #n`, Phase 이슈처럼 여러 PR로 나누는 이슈는 `Refs #n`만 쓰고, 완료 기준을 채운 뒤 사람이 직접 닫습니다.
7. **재현성:** 다른 환경(맥·VM)에서 재현할 수 있게 경로와 설정은 위의 환경 변수 규칙을 따릅니다. 특정 머신의 절대 경로를 쓰지 않습니다.
8. **규약 변경:** 먼저 이슈 #1에 코멘트로 제안하고 sangwon의 확인을 받은 뒤 반영합니다.

## 이슈 #1 본문과 달라진 점

이슈 본문이 쓰인 뒤 구현이 진행되면서 아래가 바뀌었습니다. 규약의 뜻은 그대로이고 이름·범위만 달라졌습니다.

- 스킬 폴더: 본문은 `skills/steward/SKILL.md`이지만 지금은 `skills/cos/`(설치 이름 `cos`, `token-usage.md` 포함)입니다.
- CLI 식별자: "리뷰 반영" 절은 `claude`, `codex`, `agy`였고, Cursor 워커 지원으로 `cursor`가 더해졌습니다.
- 명령: 본문의 CLI 목록은 Phase 1 시점 것입니다. 지금 명령은 `steward help`를 기준으로 합니다(`worker`, `review`, `status`, `repos`, `git`, `handoff`, `task`, `harness`, `report`, `terminal` 등).
- 종료 코드 5: "리뷰 반영" 절은 `review check`만 적었고, 지금은 `handoff check` 충돌, `worker doctor`·`project doctor` 막는 항목, `retro --create-pr` 정책 차단(#96)도 5를 씁니다.
- CI: "리뷰 반영" 절의 ubuntu·macos × Go 전체 조합은 지금 트리거별로 나뉘어 있습니다(PR·main push·수동 실행, [`docs/ci.md`](ci.md)).
