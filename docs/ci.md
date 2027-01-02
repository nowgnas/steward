# CI (GitHub Actions)

워크플로는 `.github/workflows/ci.yml` 하나입니다. 비공개 저장소라 실행 시간이 계정의 월간 무료 시간에서 차감되고, macOS 러너는 Linux의 10배로 차감됩니다(작업마다 분 단위로 올림). 그래서 같은 검사를 여러 번 돌리지 않도록 트리거마다 범위를 나눕니다.

## 트리거별 검사 범위

| 작업 | PR(ready) | main push | 수동 실행 | 내용 |
| --- | :---: | :---: | :---: | --- |
| `linux (go stable, race)` | ✓ | ✓ | | gofmt, 외부 모듈 없음, `go vet`, `go test -race`, `make e2e` |
| `macos (go stable)` | `ci:macos` 라벨일 때만 | ✓ (GitHub PR 병합 커밋 포함) | | `go test`(race 없음), `make e2e` |
| `linux (go 1.23.x) + dist` | | ✓ | | go.mod 최소 Go로 `go test`, `make dist`(4개 대상 크로스컴파일) |
| `full (os, go)` | | | ✓ | 예전과 같은 Ubuntu·macOS × Go 1.23.x·stable 4개 조합, 모두 race, Ubuntu에서 `make dist` |

- **Draft PR:** 워커는 PR을 draft로 엽니다. draft PR에서는 모든 작업을 건너뛰고(워크플로 실행은 생기지만 작업은 skipped라 차감 없음), 수정 라운드 동안에는 로컬 검증 5종(`make fmt-check`, `make vet`, `go test -race ./...`, `make e2e`, `make bench-check`)만 돌립니다. 최종 리뷰나 머지 판단 전에 `gh pr ready <번호>`로 ready로 바꾸면 그때 CI가 돕니다(`ready_for_review`). ready 상태에서 새 커밋을 올리면(`synchronize`) 다시 돕니다. 그래서 ready 뒤에 수정 라운드가 다시 생기면 push 전에 `gh pr ready <번호> --undo`로 draft로 되돌리고, 로컬 검증을 마친 뒤 다시 ready로 바꿉니다. draft로 연 PR의 `opened`·`reopened`도 건너뜁니다. 작업 조건은 `github.event.pull_request.draft == false`입니다.
- **macOS는 라벨로:** PR에서는 Linux만 돌립니다. OS별 동작(경로·터미널·프로세스)을 바꾼 PR처럼 macOS 검사가 필요하면 `ci:macos` 라벨을 붙입니다. ready PR에 라벨을 붙이면(`labeled`) macOS 작업만 돌고 Linux는 다시 돌리지 않습니다. draft PR에 붙인 라벨은 아무것도 돌리지 않고, ready로 바꿀 때나 ready 상태에서 새 커밋을 올릴 때 라벨이 있으면 Linux와 macOS를 함께 돌립니다. 라벨 `ci:macos`는 저장소에 한 번 만들어 둬야 합니다(`gh label create ci:macos`).
- **다른 라벨:** `labeled` 이벤트는 라벨 이름으로 거를 수 없어 어떤 라벨이든 워크플로 실행이 생깁니다. `ci:macos`가 아닌 라벨의 실행은 모든 작업을 건너뛰고, concurrency 그룹을 실행마다 따로(`run_id`) 둬 진행 중인 CI를 취소하지 않습니다.
- **main push:** 이 저장소는 항상 merge commit으로 병합하므로 main push는 GitHub PR 병합 커밋(`Merge pull request #…`)을 포함해 언제나 macOS를 돌립니다. PR에서 macOS를 기본으로 돌리지 않으므로 main이 macOS를 확인하는 기본 지점입니다. macOS가 main에서 실패하면 병합 뒤에 알게 되니, OS별 동작을 바꾸는 PR은 라벨로 미리 돌립니다.
- **markdown만 바꾼 변경:** markdown만 바꾼 PR·push는 워크플로를 돌리지 않습니다. 예전부터 무시하던 `README.md`·`docs/**`·`bench/README.md`는 그대로 무시하고, 그 밖의 markdown(지금은 `bench/fixture/README.md`)도 무시합니다. `paths`를 `**` → `!**/*.md` → 테스트가 읽는 markdown 다시 포함 → `!docs/**` 순서로 둡니다(뒤의 패턴이 앞의 패턴을 덮어씀). 예전에도 CI를 돌렸고 테스트가 내용을 읽는 아래 파일은 계속 CI를 돌립니다.

  | 파일 | 읽는 테스트 | 무시하면 숨겨지는 실패 |
  | --- | --- | --- |
  | `skills/**`(`skills/cos/SKILL.md`, `token-usage.md`) | `cmd/steward/harness_cmd_test.go`의 `TestHarnessCheckRepoDocs`, `cmd/steward/install_sh_test.go`(설치한 `SKILL.md`가 원본과 같은지) | 스킬이 없는 명령을 가리키는 것, 설치 결과 불일치 |
  | `routing.md` | `TestHarnessCheckRepoDocs`, `internal/route/route_test.go`(배정표가 코드와 같은지) | 배정표와 코드 불일치 |
  | `bench/tasks/**`(`prompt.md`, `solution/output.md`) | `cmd/steward-bench/main_test.go`(`../../bench`의 과제를 `list`·`check`·`run`) | 과제 형식 오류 |

  `README.md`와 `docs/*.md`도 `TestHarnessCheckRepoDocs`가 읽지만(없는 명령·플래그·설정 키를 찾음) 원래부터 제외돼 있어 그대로 둡니다. 문서만 고친 PR에서 이 검사 실패는 로컬 `go test ./cmd/steward/`나 다음 CI 실행에서 드러납니다. 새 테스트가 markdown을 읽게 되면 이 목록과 `.github/workflows/ci.yml`의 `paths` 두 곳(pull_request·push)에 함께 더합니다.
- **같은 PR의 이전 실행:** 새 커밋을 올리면 대기 중이거나 진행 중인 이전 실행을 취소합니다(`concurrency`, 그룹은 PR 번호). `ci:macos` 라벨 실행은 PR별 라벨 그룹(`<PR 번호>-label`)이라 진행 중인 Linux 검사를 취소하지 않고, 라벨을 다시 붙이면 이전 라벨 실행만 취소합니다. main push와 수동 실행은 실행마다 그룹을 `run_id`로 따로 두어 서로 취소하지 않습니다. 같은 그룹이면 `cancel-in-progress: false`여도 대기 중인 이전 실행은 새 실행이 취소하기 때문입니다.
  - **macOS 작업:** macOS 작업은 작업 단위 concurrency(그룹 `ci-macos-pull_request-<PR 번호>`)를 따로 둬, 라벨 실행의 macOS가 도는 중에 새 커밋을 올리면 새 실행의 macOS가 이전 macOS를 취소합니다. 워크플로 그룹(`ci-<이벤트>-…`)과 이름이 겹치지 않게 해 작업이 자기 실행을 기다리지 않습니다. ready 상태로 PR을 열면서 라벨을 함께 붙여 `opened`와 `labeled`에서 macOS가 함께 생겨도 나중 것이 먼저 것을 취소합니다(먼저 것이 이미 돈 시간만큼은 차감). 워커는 draft로 열므로 보통은 생기지 않습니다.
- **시간 제한:** 테스트가 멈춰도 기본 제한(6시간)까지 차감되지 않게 작업마다 `timeout-minutes`를 둡니다(전체 조합 20분, 나머지 15분).
- **race 범위:** race 검사는 Linux 작업에서만 합니다. macOS 작업은 OS별 동작(경로·터미널·프로세스)을 확인하는 데 집중합니다. macOS에서도 race까지 보려면 수동 실행을 씁니다.
- **최소 Go 버전:** main push에서 한 번 확인합니다. PR에서 최소 버전에 없는 표준 라이브러리 기능을 쓰면 병합 뒤 main에서 실패할 수 있습니다.
- **빌드 캐시:** `go.sum`이 없어 `setup-go`의 기본 캐시 키를 만들 수 없으므로 `cache-dependency-path: go.mod`로 Go 빌드 캐시를 씁니다.
- **e2e-live:** 실제 claude를 부르는 `make e2e-live`는 CI에서 돌리지 않습니다.

수동 실행: Actions 탭의 `ci` 워크플로에서 Run workflow를 누르거나 `gh workflow run ci --ref <브랜치>`.

### 필수 상태 검사(branch protection)

지금은 비공개 저장소의 무료 플랜이라 branch protection·ruleset을 쓸 수 없고 필수 상태 검사도 없습니다. 그래서 작업 이름을 바꾸거나 문서 전용 변경에서 워크플로를 건너뛰어도 PR이 대기 상태로 남지 않습니다. 나중에 필수 상태 검사를 켜면 다음을 지켜야 합니다.

- 필수 검사는 `linux (go stable, race)`만 지정합니다. `macos (go stable)`는 라벨이 없는 PR에서 건너뛰므로(skipped) 필수로 두면 의도와 달라집니다.
- `paths`로 건너뛴 PR은 필수 검사가 "Expected"(대기)로 남아 병합할 수 없습니다. 그때는 `paths`를 빼고 작업 안에서 변경 경로를 보고 단계를 건너뛰는 방식으로 바꿉니다. draft PR에서 건너뛴 작업도 ready로 바꿔 CI가 돈 뒤에야 검사 결과가 생깁니다.

## 사용량 기준

비교는 실행 하나에서 작업마다 `completed_at - started_at`(대기 시간 제외)를 재고, 작업마다 분 단위로 올린 뒤 macOS에 10배를 곱한 "청구 환산 분"으로 합니다. 실제 청구량은 계정 조건(무료 시간, 러너 종류, 배수)에 따라 다르므로 Settings > Billing의 사용량과 함께 봅니다. 아래 명령으로 실행 하나를 잴 수 있습니다.

```sh
gh api repos/nowgnas/steward/actions/runs/<run-id>/jobs \
  --jq '.jobs[] | "\(.name)\t\((.completed_at|fromdateiso8601) - (.started_at|fromdateiso8601))s"'
```

### 변경 전(2026-12-23, 최근 실행 8건)

작업 4개(Ubuntu·macOS × Go 1.23.x·stable)가 PR과 main push마다 모두 돌았습니다.

| 작업 | 실행 시간(8건) | 평균 |
| --- | --- | ---: |
| test (ubuntu-latest, go stable) | 164–269초 | 231초 |
| test (ubuntu-latest, go 1.23.x) | 181–228초 | 208초 |
| test (macos-latest, go stable) | 69–88초 | 77초 |
| test (macos-latest, go 1.23.x) | 77–100초 | 87초 |

실행 하나의 청구 환산은 47–49분이었고, 그중 40분(약 82%)이 macOS 작업 2개(각 2분 올림 × 10)였습니다. macOS stable 작업에서는 `go test -race`가 50초로 가장 오래 걸렸습니다.

### 변경 후 예상

| 트리거 | 작업 | 청구 환산(예상) |
| --- | --- | ---: |
| PR | Linux stable 전체(약 3–5분) + macOS 테스트·e2e(1–2분 × 10) | 약 15–25분 |
| main push(로컬 병합·직접 push) | 위 두 작업 + Go 1.23.x 테스트·dist(약 4–5분) | 약 20–30분 |
| main push(GitHub PR 병합 커밋) | Linux stable 전체 + Go 1.23.x 테스트·dist | 약 10분 |

macOS 작업이 1분 안에 끝나는지가 가장 큰 변수입니다. 변경 전 macOS stable 작업은 69–88초였고, race를 빼도 checkout·setup-go·e2e 같은 고정 비용이 남아 2분으로 올림되면 PR 하나가 약 25분이 됩니다.
| 수동 실행 | 전체 4개 조합 | 약 49분(변경 전과 같음) |

실제 절감률은 이 변경을 적용한 뒤의 실행으로 재서 이 표 아래에 덧붙입니다.

### draft PR·macOS 라벨 적용 후 예상

위 표에서 PR의 macOS(10배)가 가장 컸고, 수정 라운드마다 push할 때 그 비용이 반복됐습니다. 이제 draft 동안에는 돌리지 않고, ready PR은 Linux만 돌립니다.

| 트리거 | 작업 | 청구 환산(예상) |
| --- | --- | ---: |
| draft PR의 push·라벨 | 없음(작업 건너뜀) | 0분 |
| ready PR(ready 전환·이후 push마다) | Linux stable 전체 | 약 3–5분 |
| ready PR + `ci:macos` 라벨 | 위 작업 + macOS 테스트·e2e(1–2분 × 10) | 약 15–25분 |
| main push(병합 커밋 포함) | Linux stable 전체 + macOS + Go 1.23.x 테스트·dist | 약 20–30분 |
| 수동 실행 | 전체 4개 조합 | 약 49분 |

GitHub PR 병합 커밋에서 macOS를 건너뛰던 조건을 없애 main push 한 번은 약 10분에서 20–30분으로 늘지만, PR의 ready 실행마다 붙던 macOS(약 10–20분)가 빠지므로 PR 하나당 합계는 줄어듭니다.
