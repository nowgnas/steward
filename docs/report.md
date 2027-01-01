# report (실사용 지표)

`steward report`는 상태 폴더에 남아 있는 이벤트 로그(`events.jsonl`과 한 세대 전 `events.jsonl.1`)를 작업 단위로 묶어 리드타임·실행 실패율·재작업·사람 개입·hook 차단·쿨다운을 요약합니다. 읽기만 하고 아무것도 쓰지 않습니다.

```sh
steward report                      # 최근 7일(기본)
steward report --since 24h          # 기간: 24h, 7d 같은 길이
steward report --from 2026-01-01T00:00:00Z --to 2026-02-01T00:00:00Z
steward report --from 2026-01-01T00:00:00Z   # --to를 빼면 현재 시각까지
steward report --json               # version 1: from, to, oldestEventAt, tasks, summary
```

## 기간과 작업

- 기간은 `[from, to)`입니다(`from` 포함, `to` 제외). 화면의 시각과 기간은 KST, JSON은 UTC RFC3339입니다.
- `worker_added` 하나가 작업 하나입니다. 같은 slug를 다시 써도 따로 셉니다. 기간 안에 활동이 있는 작업을 등록 순서로 보여 줍니다.
- 기간 앞의 보존 이벤트는 작업의 흐름(등록·상태 전이)을 잇는 데만 쓰고, 횟수는 기간 안 이벤트만 셉니다. 등록 이벤트가 이미 지워진 작업은 복원하지 못합니다.
- `worker_removed` 뒤의 이벤트는 다음 `worker_added` 전까지 어느 작업에도 붙이지 않습니다.

## 열과 지표

| 열 | 뜻 |
| --- | --- |
| `added` | 등록 시각 |
| `lead` | 첫 등록부터 첫 `done`까지(없으면 `-`). 완료 수와 리드타임 중앙값·최댓값은 기간 안의 첫 완료로 계산 |
| `runs` / `failed` | 실행 시작 수 / 실패한 실행 수 |
| `start failed` | 시작하지 못한 실행 수 |
| `results` | 워커가 보고한 작업 결과(`done`·`partial`·`blocked`·`missing`·`invalid`). 종료 코드 0이어도 결과 줄이 없으면 `missing`. 결과가 없는 예전 이벤트와 대화형 실행은 세지 않음 |
| `rework` | `review`·`reviewing`·`done`에서 `running`으로 돌아간 전이 수(`done` 뒤 복귀 포함) |
| `blocked` | `blocked`로 바뀐 수 |
| `reviews` | `review_saved` 이벤트 수(`review format --slug`) |
| `interventions` | 종류별 수동 개입 수(아래 `worker intervene`) |
| `run` | 기간 안에 끝난 실행의 기록된 실행 시간 합계. 실행 시간 필드가 없는 예전 기록은 `-` |
| `cleaned` | 남아 있는 마지막 정리 결과(`merged`·`fresh`·`prune`, 없으면 `-`) |

요약 줄:

- **Run failure rate:** 실패 수 / (시작된 실행 수 + 시작 실패 수). 분모가 0이면 0입니다. 프로세스 종료 코드 기준이고, 작업 결과는 따로 `Run results` 줄(JSON `runResults`)에 종류별로 셉니다. 기간 경계에 걸친 실행은 비율을 흐릴 수 있습니다.
- **Rework ratio:** 기간 안에 등록된 작업 중 기간 안에 재작업 전이가 한 번 이상 있는 작업의 비율입니다(분모는 기간 안에 `worker_added`가 있는 작업 수).
- **Hook denied:** hook 차단을 사유별·도구별로 셉니다. status의 최근 이벤트 목록에서는 뺍니다.
- **CLI cooldowns:** CLI별 쿨다운 수입니다.

## 보존 범위와 한계

- 이벤트 로그는 1MB마다 회전하고 한 세대만 남기므로, 지표는 남아 있는 기록 기준이며 완전한 감사 기록이 아닙니다. `oldestEventAt`은 가장 오래된 보존 이벤트 시각이고, 기간 시작이 그보다 앞서면 경고합니다.
- hook 차단 기록은 이벤트 잠금을 기다리지 않아 잠금 충돌이나 파일 오류로 빠질 수 있으므로 **hook 차단 수는 하한값**입니다. 설정 오류 때는 차단 이벤트를 기록하지 않습니다.
- hook 차단 이벤트에는 도구 이름과 사유 분류만 남습니다. Bash 차단의 `kind`에는 처음 막힌 명령의 종류만 남깁니다(고정 목록의 흔한 개발 명령 이름, 그 밖은 `other`·`path`·`indirect`·`syntax`, 변수 대입뿐이면 `assign`). 명령 원문·인자·경로는 남기지 않습니다.
- 실행 종료 이벤트에는 `durationSec`가 있습니다. `wt clean --apply`는 실제로 지운 worktree와 prune만 정리 이벤트로 남깁니다.

## 수동 개입 기록 (worker intervene)

워커가 하지 못해 사람이나 관리 세션이 대신 한 일을 남깁니다. 워커 기록이 있어야 합니다.

```sh
steward worker intervene fix-login --kind test --note "go test"
steward worker intervene fix-login --kind commit
```

- `--kind`(필수): `test`·`commit`·`fix`·`rerun`·`other`
- `--note`(선택): 짧은 설명. 제어 문자는 공백으로 바꾸고 120자(그 뒤 말줄임)까지만 남깁니다. **`--note`에 경로·비밀·명령 원문을 넣지 마세요.**
- `--kind test`로 대신 검증했으면 실행한 검증 명령 이름만 적습니다(예: `--note "go test"`). [worker run의 근거 대조](workers.md#worker-run)는 이렇게 메모에 적힌 명령만 확인됨으로 봅니다.
