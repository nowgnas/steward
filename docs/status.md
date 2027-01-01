# 상태 보기(status)·이벤트 로그·알림

`steward status` 대시보드, 그 바탕이 되는 이벤트 로그(`events.jsonl`), 선택적 Slack 알림을 다룹니다.

## status (단일 터미널 상태 뷰)

별도 앱 없이 터미널 하나에서 전체 상태를 봅니다. 상태 파일과 git만 읽고 상태 데이터는 바꾸지 않습니다(읽기용 잠금 파일만 만들 수 있습니다).

```sh
steward status                      # 한 번 출력
steward status --watch              # 실시간 대시보드(2초마다 갱신, Ctrl+C로 종료)
steward status -w --all             # Done 워커를 펼친 채 시작
steward status -w --interval 5s     # 갱신 주기 변경
steward status --compact            # 한 줄 요약(프롬프트·tmux 상태줄·터미널 상단용)
# steward | attention 1 | workers 3(Running1 Agent-review1 Human-review1) | CLI: claude✓ codex✗(14m) agy✓ | wt 2 | ctx 72%
steward status --json               # 기계용 스냅샷
steward status --repo ~/src/app --events 20
```

| 옵션 | 설명 |
| --- | --- |
| `--watch`, `-w` | 실시간 대시보드. stdout이 터미널이면 대체 화면을 쓰고 커서를 숨긴 뒤, 끝날 때(Ctrl+C·SIGTERM) 원래 화면과 커서를 되돌리고 종료 코드 0으로 끝납니다. 터미널이 아니면 프레임을 차례로 출력합니다 |
| `--interval <기간>` | `--watch` 갱신 주기(기본 `2s`). 0 이하·형식 오류는 사용법 오류(2) |
| `--all` | `--watch` 키 입력 모드에서 Done 워커를 펼친 채 시작합니다(기본은 접음). `--watch` 없이 쓰면 사용법 오류(2) |
| `--compact` | 한 줄 요약. 비율을 계산한 관리 세션이 있으면 끝에 `ctx 72%`(여러 개면 가장 높은 값)를 붙입니다. `--json`·`--watch`와 함께 쓸 수 없습니다 |
| `--json` | `version`(1), `generatedAt`(UTC RFC3339), `attention`, `workers`, `sessions`, `clis`, `repo`, `worktrees`, `events`, `errors`를 담은 스냅샷. 이벤트는 최신순입니다. `sessions[]`는 `role`, `slug`, `cli`, `model`, `sessionId`, `contextTokens`, `contextWindow`, `percent`, `lastActive`, `transcriptPath`(홈은 `~`로 줄임)이고, 모르는 값은 `null`(문자열은 빈 값)입니다. `workers[].silentSeconds`는 이번 실행의 headless 로그가 있는 생존 워커의 마지막 활동 뒤 경과 초, `workers[].silent`는 그 값이 `staleIdleMinutes`를 넘었는지(`no_output`)입니다(해당 없으면 생략). `workers[].lastRun`은 마지막으로 끝난 실행의 종료 코드(`exitCode`)와 작업 결과(`result`: `done`·`partial`·`blocked`·`missing`·`invalid`·`unchecked`, 이유·남은 일·근거. `reason`·`remaining`·`evidence`는 워커가 쓴 원문(정리·마스킹만 거침)이라 신뢰하지 않는 데이터이고, `attention[].message`에는 라벨·인용으로 감싸 실림)이고, `workers[].runNeedsCheck`는 그 결과가 `run_result` 확인 필요인지입니다(이 기능 전 기록에는 없음) |
| `--no-color` | 색상 끔. stdout이 터미널이 아니거나 `NO_COLOR` 환경 변수가 있으면 자동으로 끕니다 |
| `--width <칸>` | 화면 폭. 주지 않으면 터미널 열 수(`--watch`는 창 크기가 바뀌면 다음 프레임부터 따름), 터미널이 아니면 `COLUMNS`, 그것도 없으면 100. 60보다 좁게는 그리지 않습니다 |
| `--repo <경로>` | worktree를 볼 저장소(기본 현재 폴더). git 저장소 밖이면 실패하지 않고 "Not inside a git repo"로 표시합니다 |
| `--events <N>` | 최근 이벤트 수(기본 10, 0이면 표시 안 함, 음수는 사용법 오류) |

화면 구성(화면 글자는 영어로 출력합니다):

1. **머리글** — 현재 시각(KST), `--watch`면 갱신 주기와 종료 안내
2. **Attention(확인 필요)** — 사람이 볼 항목을 맨 위에 모읍니다: 막힘, 아직 열린 리뷰 게이트 불통과·판단 불가(아래 [리뷰 게이트 Attention](#리뷰-게이트-attention)), 기록된 PID의 프로세스가 없음(worker run 비정상 종료), 유휴 초과(활성 상태인데 `staleIdleMinutes` 넘게 갱신 없음, PID가 살아 있으면 제외), 출력 없음(`no_output`: PID는 살아 있지만 `worker start` headless 로그 `logs/<slug>.log`의 마지막 출력과 워커에 기록된 세션 id의 세션 기록 중 최근 활동이 `staleIdleMinutes` 넘게 없음. 멈춤 의심. 실행 중 상태 변경·세션 id 기록으로 바뀌는 워커 갱신 시각은 활동으로 보지 않음. 로그의 마지막 `worker start` 줄 뒤에 `종료 코드` 줄이 있거나 시작 줄이 워커 기록 생성보다 먼저면 같은 slug 이전 실행의 로그로 보고 판단하지 않음), 마지막 실행 결과 확인 필요(`run_result`: 헤드리스 실행이 완료 보고 없이 끝남. 결과 줄 없음·형식 오류·부분 완료·막힘 보고·완료 보고지만 비0 종료·근거 대조 불일치([worker run의 근거 대조](workers.md#worker-run)). 대화형 실행, 완료·막힘 상태 워커, 다시 실행 중인 워커, 실행 뒤 `worker update --status`로 사람이 상태를 정한 워커, 이 기능 전 기록(`lastRun` 없음)은 올리지 않음), 사람 리뷰 대기(`review`. 에이전트 리뷰 `reviewing`은 에이전트가 일하는 중이라 올리지 않음. 아래 줄에 `risk high (score 10): hook 2, CI/infra 1`처럼 변경 위험도와 이유를 붙이고 `--json`에는 `attention[].risk`(`low`·`medium`·`high`·`unknown`)·`riskReason`으로 넣음. worktree 기록은 `review risk`와 같은 기준으로 고르고, 변경은 동시에 4개 worktree까지만 읽고, 워커당 3초(차례가 온 뒤부터) 안에 변경을 읽지 못하거나 worktree 기록이 없거나 gitdir 구조 확인에 실패하면 `risk unknown`이고 status는 실패하지 않음. `--watch`는 결과를 15초 재사용), 인계 메모 충돌(`handoff`: 대체된 결정을 따르는 항목·겹친 slug·여러 작성자. [인계 메모 충돌 검사](manager-session.md#인계-메모-충돌-검사)), 관리 세션 컨텍스트 사용률이 `contextAttentionPercent` 이상(`context_high`, 다음 할 일 "인계 메모를 갱신하고 새 관리 세션을 여세요". 워커는 올리지 않음), 상태 파일 읽기 오류. 항목마다 아래 줄에 `→ 다음 할 일`(실행할 명령)을 붙입니다. 예: 판단 불가면 등급표에 없는 구현 모델 이름, 사람 리뷰 대기면 저장된 리뷰 결과 메모(`notes/<slug>-review.md`)
3. **Workers(워커)** — slug, 상태, CLI(모델), 경과 시간, PID와 생존 여부(신호 0으로 확인), worktree 경로(홈은 `~`로 줄임). 브랜치는 `steward/<slug>`가 아닌 워커가 있을 때만 열로 보여 줍니다. 상태 폴더 `notes/`에 `<slug>.md`·`<slug>-*.md` 메모가 있으면 표 아래에 보여 줍니다(`--json`의 `workers[].notes`, `notesDir`)
4. **Sessions(세션 컨텍스트)** — 관리 세션과 완료되지 않은 워커의 컨텍스트 사용량. 열은 role(`manager`·`worker`), slug(관리 세션은 작업 폴더 이름), CLI, context, last active입니다. 아래 [세션 컨텍스트](#세션-컨텍스트-sessions) 참고
5. **CLI usage · cooldown** — claude·codex·agy·cursor의 모델(설정 `models` 반영), 가능/쿨다운, 남은 시간, 해제 시각(KST)
6. **Git worktrees** — 현재 저장소의 `steward/` worktree, 정리 가능 여부(`wt clean` dry-run과 같은 판단), 경로, 사유
7. **Recent events(최근 이벤트)** — `events.jsonl`의 최근 N건(KST 시각, 종류, slug, 요약)

### 리뷰 게이트 Attention

Attention은 지금 조치할 일만 보여 줍니다. slug별 마지막 `review check` 판정이 불통과·판단 불가이면 아래처럼 판단하고, 판정 자체(이벤트 이력)는 그대로 둡니다. 닫힌 판정도 통과로 바뀌지 않습니다.

| 판정 뒤 상황 | Attention | `status --json` `reviewGates[].closed` |
| --- | --- | --- |
| 같은 slug에 통과 판정 | 빠짐 | (목록에 없음) |
| 워커 기록이 있고 done이 아님(활성 작업) | 올림(시간이 지나도 유지) | `""` |
| 판정 뒤 `worker update --status done --force`로 done이 됐고 지금도 done(열린 게이트가 있으면 `--force` 없는 done은 거부, [worker의 done 전환](workers.md#worker-상태-추적)) | 빠짐 | `worker_done` |
| `worker remove`로 기록을 지움 | 빠짐 | `worker_removed` |
| 지운 뒤 같은 slug로 새 워커를 만듦 | 빠짐(이전 작업의 판정을 새 작업에 붙이지 않음) | `superseded` |
| 사람이 `steward review dismiss --slug <slug> --reason <사유>`로 재리뷰하지 않기로 정함 | 빠짐 | `dismissed`(사유는 `reason`) |
| 워커 기록도 정리 이벤트도 없음(등록 없이 `review check`만 쓴 경우·예전 데이터) | 판정 뒤 24시간 동안만 올림 | `""`, 지나면 `expired` |

판정과 그 뒤 정리 이벤트는 이벤트 로그가 돌아가도 `review-gates.json`에 남아 위 판단에 그대로 쓰입니다(아래 [이벤트 로그](#이벤트-로그-eventsjsonl)). 이 기능 전에 이미 지워진 판정은 되살리지 않습니다. 단, 다시 열릴 수 없게 닫힌 판정(`dismissed`·`worker_removed`·`superseded`)은 닫힌 지(`closedAt`) 90일이 지나면 그 뒤 로그가 돌아갈 때 `review-gates.json`에서 지워져 `status --json`의 `reviewGates`에서 빠지고, 그 slug에 `review dismiss`를 하면 "이미 닫혀 있습니다" 대신 "닫을 리뷰 게이트 불통과·판단 불가 판정이 없습니다"로 실패합니다(종료 코드는 같이 1). 열린 판정과, 워커를 done에서 되돌리거나 같은 slug로 워커를 등록하면 다시 열리는 `worker_done`·`expired`는 기간과 상관없이 지우지 않습니다.

이벤트 로그나 `review-gates.json`을 읽지 못하거나(손상·모르는 버전) 손상돼 옮긴 `review-gates.json.corrupt-<시각>`이 남아 있으면 빠진 판정이 있을 수 있어, `review_gate` 항목이 없어도 열린 게이트가 없다는 뜻이 아닙니다. 이때 Attention에 `review gate unknown`(`review_gate_unknown`, slug 없음)을 올리고 `--json`에 `reviewGatesUnknown: true`를 넣습니다(원인은 `errors`). 옮긴 파일은 내용을 확인한 뒤 지우면 표시가 사라집니다. `review dismiss`도 이때는 판정을 찾지 않고 실행 오류(1)로 멈춥니다.

- done 전환은 상태가 실제로 바뀐 `worker_updated` 이벤트로 봅니다. 이미 done인 워커를 같은 상태로 갱신(메모 등)해 갱신 시각만 바뀐 것은 done 전환이 아닙니다.
- 판정 뒤 같은 slug에 새 불통과·판단 불가가 나오면 그 판정을 새로 봅니다(그 전의 dismiss·done은 적용하지 않음). done 뒤에 다시 한 `review check`가 불통과면 다시 올립니다.
- 워커 기록 생성 시각만으로는 slug 재사용으로 보지 않습니다(워커 등록 전에 `review check`를 했을 수 있어 활성 경고를 숨기게 되므로). 재사용은 판정 뒤 `worker remove` 이벤트와 그 뒤에 만든 기록으로만 봅니다.
- 24시간 안에 닫힌 판정은 Attention 아래에 `Review gates closed without passing: <slug> (failed, worker done) · …` 한 줄로 보입니다. Attention 수(`status --compact`의 `attention N`, `--json`, `--watch`)에는 들지 않습니다.
- `worker update --status done`과 `worker remove`는 워커 기록만 바꿉니다. worktree와 미커밋 변경은 그대로 남습니다(`wt clean`이 따로 판단).

### `--watch` 키 (스크롤·Done 접기·IDE로 열기)

stdout과 stdin이 모두 터미널이면 키 입력을 받습니다. 화면보다 긴 대시보드는 터미널 높이만큼 잘라 보여 주고, 아래나 위에 더 있으면 마지막 행에 `↑ 3 · ↓ 12 more lines · …` 안내를 붙입니다. 이 모드에서는 터미널의 자동 줄바꿈을 꺼서 대시보드 한 줄이 화면 한 행이 됩니다(폭보다 긴 줄은 화면 끝에서 잘림).

| 키 | 동작 |
| --- | --- |
| `j`·`↓` / `k`·`↑` | 한 줄 아래 / 위 |
| `space`·`PgDn` / `b`·`PgUp` | 한 화면 아래 / 위 |
| `g`·`Home` / `G`·`End` | 처음 / 끝 |
| `d` | Done 워커 펼치기 / 접기. 기본은 `Done N collapsed · press d to expand` 한 줄로 접고, 활성 워커(Running·Reviewing·Review·Blocked·Waiting)는 항상 보여 줍니다 |
| `o` | worktree를 IDE로 열기 메뉴(아래) |
| `q`·Ctrl+C | 종료 |

`o`를 누르면 대시보드에 등록된 워커의 worktree 목록이 나옵니다. `j`·`↓` / `k`·`↑`로 고르고 `Enter`를 누른 뒤, 이어서 나오는 IntelliJ IDEA·Rider·Cursor 중 하나를 같은 키로 고르면 그 워커에 기록된 worktree 폴더를 엽니다. `Esc`나 `q`는 메뉴만 닫고 대시보드로 돌아갑니다(Ctrl+C는 메뉴에서도 종료). 결과(`Opened job in Cursor (…)` 또는 실패 이유)는 대시보드 맨 위 한 줄에 보이고 다음 키를 누르면 사라집니다. 열 대상이 하나도 없으면 메뉴 대신 `No worker worktrees to open.`을 보여 줍니다.

- **목록:** 한 줄에 워커 이름, 상태, 저장소 이름(워커 기록의 저장소 루트 폴더 이름), worktree 경로를 보여 줍니다. 진행 중인 워커가 먼저, 같은 묶음 안에서는 최근 갱신 순입니다. 워커 기록을 쓰므로 `--repo`나 현재 폴더와 상관없이(Git 저장소 밖에서 띄워도) 여러 저장소의 워커를 한 메뉴에서 고를 수 있습니다.
- **완료 워커:** Done 워커도 worktree 폴더가 남아 있으면 목록에 나오고 열 수 있습니다(대시보드에서 Done을 접어 두었어도).
- **같은 worktree:** 구현·리뷰 워커처럼 같은 폴더를 쓰는 워커는 한 줄로 묶어 `impl + impl-review`, `running·reviewing`처럼 보여 줍니다.
- **열 수 없는 항목:** worktree가 기록되지 않았거나(`no worktree recorded`) 폴더가 없어진(`worktree folder is gone`) 워커도 이유와 함께 목록에 보입니다. 고르면 `Cannot open <slug>: <이유>`가 안내 줄 위에 보이고 메뉴에 머뭅니다(화면이 낮아 자리가 없으면 다음 키를 누를 때까지 안내 줄 대신 보임). 폭이 좁으면 이유를 남기고 경로를 먼저 줄이며, 그래도 모자라면 저장소 칸, 그다음 상태 칸을 뺍니다.
- **워커가 없는 worktree:** 현재 저장소(`--repo` 또는 현재 폴더)의 Git worktrees 표에 있는 `steward/` worktree 중 워커에 등록되지 않은 것은 상태 `no worker`로 목록 끝에 붙습니다. 이전처럼 `wt create`만 한 worktree도 열 수 있습니다.

- **실행 방식:** PATH에서 명령을 차례로 찾아 `<명령> <worktree 경로>`로 실행합니다. IntelliJ IDEA는 `idea`·`idea.sh`·`intellij-idea-ultimate`·`intellij-idea-community`, Rider는 `rider`·`rider.sh`, Cursor는 `cursor`입니다. JetBrains Toolbox의 Shell scripts, IDE의 Tools > Create Command-line Launcher, Cursor의 `Install 'cursor' command`로 만든 명령이 여기에 해당합니다.
- **macOS:** 명령이 없으면 `open -a`로 앱을 엽니다(IntelliJ IDEA는 `IntelliJ IDEA`·`IntelliJ IDEA Ultimate`·`IntelliJ IDEA CE` 순, `Rider`, `Cursor`). Linux는 명령이 PATH에 있어야 합니다.
- **다음 후보로 넘어가는 경우:** 실행 파일을 띄우지 못했을 때(깨진 shim, 권한 오류)와 `open -a`가 앱을 찾지 못했을 때(`Unable to find application`)뿐입니다. 앱이 실행된 뒤 실패하면 다른 앱을 열지 않고 그 이유를 보여 줍니다.
- 앱은 터미널과 떼어(새 세션, stdin·stdout은 `/dev/null`) 띄우므로 대시보드를 끝내도 계속 떠 있습니다. stderr는 만들자마자 지운 임시 파일로 받아, 1.5초 안에 실패로 끝나면 그 마지막 줄을 안내 줄에 보여 줍니다(지운 파일이라 남지 않고, 계속 떠 있는 앱의 stderr 출력은 그 앱이 끝날 때 사라집니다). 앱 창이 실제로 열렸는지는 확인하지 않습니다.
- 안내 줄은 화면 폭에 맞춰 줄바꿈하고, 안내가 생기면 스크롤을 맨 위로 돌려 보이게 합니다. 메뉴는 화면 높이·폭에 맞춰 항목을 잘라 보여 주고(긴 경로는 앞쪽을 줄임), `space`·`PgDn` / `b`·`PgUp`은 한 화면씩, `g`·`G`는 처음·끝으로 움직입니다.

- 스크롤 위치는 갱신(`--interval`)·`d` 뒤에도 유지하고, 대시보드가 짧아지면 볼 수 있는 끝으로 맞춥니다. 창 크기가 바뀌면(SIGWINCH) 바로 다시 그립니다.
- 키 입력 동안 터미널 입력을 한 글자 모드(줄 단위 입력·메아리 끔)로 바꾸고, 끝날 때(`q`·Ctrl+C·SIGTERM·패닉) 입력 모드·자동 줄바꿈·커서·원래 화면을 되돌립니다. Ctrl+C는 계속 신호로 처리합니다.
- stdin이 터미널이 아니거나(파이프) stdout이 터미널이 아니면 키를 받지 않고 지금처럼 프레임 전체를 그립니다. 한 번 출력(`status`)과 `--json`·`--compact`는 Done을 접지 않습니다.

글자는 자르지 않습니다. 표의 마지막 열과 다음 할 일 줄이 화면 폭을 넘으면 공백이나 `/` 뒤에서 끊어 그 열 위치에 맞춰 다음 줄로 이어 씁니다.

상태 파일 하나가 손상돼도 화면은 멈추지 않고 Attention에 `state error`로 표시합니다(파일은 옮기지 않음).

tmux 상태줄 예시:

```sh
set -g status-right '#(steward status --compact --no-color)'
set -g status-interval 10
```

### 세션 컨텍스트 (Sessions)

```
■ Sessions (3) ──────────────────────────────────────────
  role     slug       CLI     context                         last active
  manager  steward    claude  [████████░░] 85% (170k/200k)    2m ago
  worker   fix-login  claude  [██████░░░░] 62% (124k/200k)    5m ago
  worker   ui         cursor  unknown                         -
```

hook 없이 연 관리 세션([session-touch](claude-code-hook.md#hook-없는-관리-세션-등록session-touch)으로 등록)은 role 칸에 `manager (no hook)`으로 보입니다.

- **관리 세션**: `steward hook pre-tool-use`가 도구 호출마다 입력의 `session_id`·`transcript_path`·`cwd`를 상태 폴더의 `sessions.json`에 남깁니다. `transcript_path`가 claude 세션 기록 루트(`sessionLogRoots.claude`) 아래일 때만 남기고, 같은 세션은 60초 안에 다시 쓰지 않으며, 잠금을 못 잡으면 기다리지 않고 건너뜁니다. 기록 실패는 hook 판정과 종료 코드에 영향을 주지 않고, hook은 기록 내용을 읽지 않습니다. `status`는 `lastSeen`이 30분 안인 관리 세션만 최근 순으로 보여 줍니다.
- **hook 없는 관리 세션**: `steward hook session-touch`(PostToolUse)는 같은 검증(세션 id 형식, 기록 루트 아래 transcript, 절대 경로 cwd)을 거쳐 `"enforced": false`로 남깁니다. 같은 세션이 `pre-tool-use`로도 기록되면 한 줄로만 보이고, 마지막 enforced 기록이 2분(`SessionTouchInterval`의 두 배) 안이면 session-touch는 그 기록을 덮지 않습니다. 그보다 오래된 enforced 기록에 session-touch가 오면(예: `steward-open`으로 연 세션을 hook 없이 `claude --resume`으로 이어 연 경우) hook 없는 세션으로 바꿉니다. 진행 중인 워커의 세션(워커 기록의 `session`과 같은 id, worktree 안의 cwd)은 등록하지 않습니다. `enforced` 필드가 없는 예전 기록은 enforced로 읽습니다. 컨텍스트 사용률·색·`context_high`는 hook 세션과 같게 적용하고, 표의 role은 `manager (no hook)`, `--compact`는 사용률 뒤 `no-hook`(예: `ctx 85% no-hook`), `--json`은 세션의 `enforced`(관리 세션 `true`/`false`, 워커 `null`)로 구분합니다.
- **워커 세션**: 완료가 아닌 워커마다 worktree 경로로 기록을 찾습니다. 워커 기록에 `session`이 있으면 그 id의 기록을 먼저 찾습니다. `worker start`가 띄운 claude·codex 워커는 `session`이 자동으로 기록되므로([worker start](workers.md#worker-start-관리-세션의-워커-띄우기)의 세션 id) 추정 없이 그 세션의 기록을 읽습니다. id가 없거나 그 기록을 못 찾으면 아래처럼 worktree 기준으로 추정합니다.
  - claude: `<claude 루트>/<worktree 경로의 영문·숫자 밖 글자를 -로 바꾼 이름>/` 아래 `<session>.jsonl`, 없으면 가장 최근 `.jsonl`(예전 서브에이전트 파일 `agent-*.jsonl`은 제외)
  - codex: `<codex 루트>/YYYY/MM/DD/rollout-*.jsonl` 중 최근 7일 폴더에서 파일 이름이 `-<session>.jsonl`로 끝나거나 첫 줄 `session_meta.id`가 `session`인 파일, 없으면 첫 줄 `session_meta.cwd`가 worktree인 가장 최근 파일
  - agy·cursor: `unknown`
- **읽는 값**: 기록 끝 256KB만 읽어 claude는 마지막 assistant 줄의 `usage`(`input_tokens + cache_read_input_tokens + cache_creation_input_tokens`)와 모델, codex는 마지막 `token_count`의 `last_token_usage.input_tokens`와 `model_context_window`를 씁니다. 깨진 줄은 건너뜁니다. 메시지 본문은 화면·`--json`·상태 폴더 어디에도 옮기지 않습니다(숫자·모델 이름·시각·`~`로 줄인 경로만).
- **창 크기**: 이름 끝 `[1m]`(워커 기록의 모델 포함)이면 1,000,000 → 설정 `contextWindows`(모델 이름 정확 일치) → codex는 기록의 `model_context_window` → claude 기본 표(200,000 토큰으로 확인된 `claude-opus-4-6`·`claude-opus-4-5`·`claude-opus-4-1`·`claude-opus-4`·`claude-sonnet-4-6`·`claude-sonnet-4-5`·`claude-sonnet-4`·`claude-haiku-4-5`·`claude-3-7-sonnet`·`claude-3-5-sonnet`·`claude-3-5-haiku`·`claude-3-opus`·`claude-3-haiku`, 날짜 접미사 포함) 순입니다. 토큰 수로 창 크기를 추정하지 않습니다(1M 창 세션은 모델 이름에 `[1m]`을 붙이거나 `contextWindows`로 지정). 표에 없는 모델은 추정하지 않고 토큰 수만 보여 주므로(`124k`), 비율이 필요하면 `contextWindows`에 넣습니다.
- **색**: `contextWarnPercent`(기본 60%) 이상 노랑, `contextAttentionPercent`(기본 80%) 이상 빨강. 관리 세션이 `contextAttentionPercent` 이상이면 Attention `context_high`도 올립니다. 기록을 못 찾으면 `unknown`입니다.
- **`--watch`**: 기록 파일의 크기와 수정 시각이 지난 프레임과 같으면 다시 읽지 않습니다.
- **보안**: 기록 파일은 `sessionLogRoots` 루트 아래(심볼릭 링크를 푼 실제 경로 기준)일 때만 엽니다. `sessions.json`의 경로가 루트 밖을 가리키면 `unknown`으로 표시합니다.

## 이벤트 로그 (events.jsonl)

steward 명령이 상태 폴더의 `events.jsonl`에 한 줄씩 자동으로 남깁니다(`flock` 잠금, 쓰기 배타·읽기 공유, 권한 600).

```json
{"version":1,"at":"2026-12-21T05:00:00Z","type":"worker_updated","slug":"fix-login","cli":"claude","status":"review","detail":"에이전트 리뷰 → 사람 리뷰"}
```

| 종류 | 기록하는 곳 |
| --- | --- |
| `worker_added`, `worker_updated`, `worker_removed` | `worker add`·`update`·`remove` |
| `worker_run_started`, `worker_run_completed`, `worker_run_failed` | `worker run` 시작·종료(프로세스 종료 코드 0이면 completed, 그 밖은 failed. `detail`에 종료 코드와 헤드리스 실행의 작업 결과: `exit code 0 · result missing`). completed는 작업 완료가 아닙니다 |
| `cli_limited`, `cli_recovered` | `route report`, `worker run`의 한도 감지·쿨다운 해제 |
| `review_recorded`, `review_passed`, `review_failed`, `review_unknown` | `review record`·`check` |
| `user_feedback` | `worker feedback`(`kind`: redo·reject·wrong, `detail`: `category <값>`) |
| `notify_sent`, `notify_failed` | Slack 알림 결과 |

- 메타데이터(slug·CLI·상태·짧은 요약)만 씁니다. 소스 코드, 워커 출력(한도 감지 줄 포함), 토큰, 로컬 경로는 넣지 않습니다.
- 워커 관련 이벤트에는 워커 저장소 `origin`을 정규화한 `repo`(`host/owner/repo`, 예: `github.com/owner/repo`)를 붙입니다(github.com이면 owner·repo를 소문자로). 원격이 없으면 비우고, 로컬 경로로 대신하지 않습니다. 선택 필드라 이전 로그와 호환됩니다. `steward retro`가 저장소별 집계에 씁니다.
- 이벤트 기록에 실패해도 경고만 내고 명령 결과는 바꾸지 않습니다.
- 읽을 때 해석할 수 없는 줄은 건너뜁니다. 1MB를 넘으면 `events.jsonl.1`로 돌리고(한 세대만 남김) 새로 씁니다.
- 돌릴 때 지워지는 세대에서 리뷰 게이트 판정에 필요한 이벤트(slug별 마지막 불통과·판단 불가 판정과 그 뒤의 `review_dismissed`·`worker_removed`·done 전환 `worker_updated`)만 상태 폴더 `review-gates.json`(같은 잠금, 원자적 쓰기, 권한 600)으로 옮깁니다. 그래서 판정 뒤 로그가 여러 번 돌아가도 리뷰 게이트와 `review dismiss`는 같은 결과를 냅니다(최근 이벤트·`report`·`retro`는 이 파일을 읽지 않음). 통과한 slug는 옮기지 않고, dismiss된 판정은 판정과 dismiss만, 이벤트는 판정에 쓰는 필드만 남깁니다. 다시 열릴 수 없게 닫힌 판정(`dismissed`·`worker_removed`·`superseded`)만 닫힌 지 90일이 지나면 회전 때 지우고, 열린 판정과 `worker_done`·`expired`는 남깁니다. 회전은 `workers.json`을 잠금 없이 읽으므로(동시에 바뀌는 중이면 직전 기록) 워커 상태에 기대는 닫힘은 지우지 않으며, `workers.json`은 remove 전부터 있던 같은 slug 기록이 남았는지와 `superseded` 시각에만 씁니다(읽지 못하면 그 회전에서는 `dismissed`만 지움). 그래서 파일은 열린 판정, `worker_done`·`expired` 판정(워커를 remove하면 `worker_removed`가 되어 90일 뒤 지워짐), 최근 90일 안에 닫힌 판정 수만큼 커집니다. 이 파일을 옮기지 못하면(모르는 버전 등) 로그를 돌리지 않고 이벤트 기록이 실패합니다. 손상된 파일은 그 기록을 실패시키며 `review-gates.json.corrupt-<시각>`으로 옮기고, 다음 회전부터 새로 쌓습니다(옮긴 파일이 남아 있는 동안은 위 `review gate unknown`).

## Slack 알림 (선택)

워커가 **완료(done)·사람 리뷰(review)·막힘(blocked)으로 바뀔 때**(`worker update`) Slack `chat.postMessage`로 알립니다. 에이전트 리뷰(`reviewing`)는 사람이 할 일이 없으므로 알리지 않습니다. 기본은 꺼짐입니다.

```json
{
  "notify": {
    "enabled": true,
    "slackTokenEnv": "STEWARD_SLACK_TOKEN",
    "slackChannel": "#steward",
    "allowedRepos": ["github.com/me/*", "~/personal/**"]
  }
}
```

| 키 | 설명 |
| --- | --- |
| `enabled` | `true`일 때만 보냅니다(기본 `false`) |
| `slackTokenEnv` | 봇 토큰이 든 **환경 변수 이름**. 토큰 값은 설정 파일에 적지 않습니다(이름 형식이 아니면 설정 오류) |
| `slackChannel` | 보낼 채널 |
| `allowedRepos` | 외부로 보내도 되는 저장소. remote 패턴(`github.com/owner/*`, `https://…`, `git@…:owner/repo.git`은 `host/owner/repo`로 바꿔 비교)이나 경로 패턴(`/`·`~/`로 시작, `*` glob, `/**`는 하위 전체) |

- **비공개 저장소 차단:** `enabled`가 `true`여도 워커 저장소(경로 또는 `origin` URL)가 `allowedRepos`에 명시적으로 맞을 때만 보냅니다. 목록이 비었거나 맞지 않으면 외부로 보내지 않고 로컬 `events.jsonl`에만 남습니다.
- **본문:** slug와 상태만 보냅니다(예: `[steward] fix-login: 사람 리뷰 대기`). 코드·경로·브랜치는 넣지 않습니다.
- **중복 방지:** slug + 상태 + 전이 시각으로 키를 만들어 상태 폴더 `notified.json`에 남기고, 같은 키는 다시 보내지 않습니다.
- **토큰:** 환경 변수에서 읽기만 하고 파일·로그·오류 메시지에 쓰지 않습니다. 변수가 비어 있으면 변수 이름만 경고합니다.
- **실패:** 전송 실패(5초 시간 제한)는 경고와 `notify_failed` 이벤트만 남기고 명령은 성공합니다.

