# CI (GitHub Actions)

워크플로는 `.github/workflows/ci.yml` 하나입니다. 비공개 저장소라 실행 시간이 계정의 월간 무료 시간에서 차감되고, macOS 러너는 Linux의 10배로 차감됩니다(작업마다 분 단위로 올림). 그래서 같은 검사를 여러 번 돌리지 않도록 트리거마다 범위를 나눕니다.

## 트리거별 검사 범위

| 작업 | PR | main push | 수동 실행 | 내용 |
| --- | :---: | :---: | :---: | --- |
| `linux (go stable, race)` | ✓ | ✓ | | gofmt, 외부 모듈 없음, `go vet`, `go test -race`, `make e2e` |
| `macos (go stable)` | ✓ | ✓ (GitHub PR 병합 커밋 제외) | | `go test`(race 없음), `make e2e` |
| `linux (go 1.23.x) + dist` | | ✓ | | go.mod 최소 Go로 `go test`, `make dist`(4개 대상 크로스컴파일) |
| `full (os, go)` | | | ✓ | 예전과 같은 Ubuntu·macOS × Go 1.23.x·stable 4개 조합, 모두 race, Ubuntu에서 `make dist` |

- **문서만 바꾼 변경:** `README.md`, `docs/**`, `bench/README.md`만 바꾼 PR·push는 워크플로를 돌리지 않습니다. 테스트가 읽는 `routing.md`, `skills/**`는 여기에 넣지 않습니다.
- **같은 PR의 이전 실행:** 새 커밋을 올리면 대기 중이거나 진행 중인 이전 실행을 취소합니다(`concurrency`, 그룹은 PR 번호). main push와 수동 실행은 실행마다 그룹을 `run_id`로 따로 두어 서로 취소하지 않습니다. 같은 그룹이면 `cancel-in-progress: false`여도 대기 중인 이전 실행은 새 실행이 취소하기 때문입니다.
- **시간 제한:** 테스트가 멈춰도 기본 제한(6시간)까지 차감되지 않게 작업마다 `timeout-minutes`를 둡니다(전체 조합 20분, 나머지 15분).
- **GitHub PR 병합 커밋:** 메시지가 `Merge pull request #`로 시작하는 main push는 PR에서 macOS를 이미 돌렸다고 보고 macOS 작업을 건너뜁니다. 로컬에서 병합해 push한 커밋(`Merge branch …`)이나 squash·rebase 병합은 메시지가 달라 macOS를 돌립니다.
  - **트레이드오프:** 필수 상태 검사가 없어서, PR의 macOS 검사가 실패·취소됐거나 끝나기 전에(또는 결제·한도 문제로 시작되지 않은 채) 병합하면 그 코드는 main에서도 macOS로 검사되지 않습니다. PR 검사 뒤 main이 크게 바뀐 상태에서 병합한 경우도 같습니다. 이럴 때는 병합 뒤 수동 실행으로 전체 조합을 돌리세요.
- **race 범위:** race 검사는 Linux 작업에서만 합니다. macOS 작업은 OS별 동작(경로·터미널·프로세스)을 확인하는 데 집중합니다. macOS에서도 race까지 보려면 수동 실행을 씁니다.
- **최소 Go 버전:** main push에서 한 번 확인합니다. PR에서 최소 버전에 없는 표준 라이브러리 기능을 쓰면 병합 뒤 main에서 실패할 수 있습니다.
- **빌드 캐시:** `go.sum`이 없어 `setup-go`의 기본 캐시 키를 만들 수 없으므로 `cache-dependency-path: go.mod`로 Go 빌드 캐시를 씁니다.
- **e2e-live:** 실제 claude를 부르는 `make e2e-live`는 CI에서 돌리지 않습니다.

수동 실행: Actions 탭의 `ci` 워크플로에서 Run workflow를 누르거나 `gh workflow run ci --ref <브랜치>`.

### 필수 상태 검사(branch protection)

지금은 비공개 저장소의 무료 플랜이라 branch protection·ruleset을 쓸 수 없고 필수 상태 검사도 없습니다. 그래서 작업 이름을 바꾸거나 문서 전용 변경에서 워크플로를 건너뛰어도 PR이 대기 상태로 남지 않습니다. 나중에 필수 상태 검사를 켜면 다음을 지켜야 합니다.

- 필수 검사는 `linux (go stable, race)`와 `macos (go stable)`로 지정합니다.
- `paths-ignore`로 건너뛴 PR은 필수 검사가 "Expected"로 남아 병합할 수 없습니다. 그때는 `paths-ignore`를 빼고 작업 안에서 변경 경로를 보고 단계를 건너뛰는 방식으로 바꿉니다.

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
