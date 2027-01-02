# steward

에이전트 작업을 **관리만 하는 비서(Chief of Staff) 세션** 하나로 모아, 요청 접수·스펙 정리·모델 배정·워커 관리·보고 취합을 맡기는 개인용 도구입니다.
Go 표준 라이브러리만 쓰는 단일 바이너리 `steward`와 Claude Code 스킬 `cos`(`skills/cos/SKILL.md`)로 구성됩니다.

- 관리 세션은 작업을 직접 하지 않습니다. 설계·구현·문서 작성·조사·일반 작업까지 모든 작업을 git worktree마다 격리된 워커 세션(claude·codex·cursor 등)에 맡기고, 관리 세션은 지시·판단·리뷰·머지 판단만 합니다([작업 위임 원칙](docs/delegation.md)). hook이 쓰기 도구와 쓰기성 Bash를 막습니다.
- 워커 상태·CLI 쿨다운·리뷰 게이트·세션 컨텍스트 사용량은 `steward status` 한 화면에서 봅니다(별도 앱 없음).
- 구현과 다른 계열·동급 이상의 모델이 리뷰했는지 리뷰 게이트로 확인하고, 재지시·불수용 신호를 회고(`steward retro`)로 모아 스킬·코드 개선안을 만듭니다.

## 구조

```mermaid
flowchart TD
    me([사용자]) --> slack[Slack 봇 / 터미널]
    slack --> cos[steward 세션<br/>접수 · 의도 확인 · 스펙 · 배정 · 보고 취합]
    cos --> a[워커 A<br/>worktree]
    cos --> b[워커 B<br/>worktree]
    cos -.-> c[워커 C~D<br/>동시 2~4개 상한]
    a --> pr[PR + merge commit]
    b --> pr
```

| 구성 | 역할 |
| --- | --- |
| `steward` 세션(관리 세션) | 요청 접수, 복잡한 요청의 의도 확인, 지시문 정리, CLI 배정, 워커 관리, 결과 판단·리뷰 취합, 보고. 설계·구현·문서·조사 등 작업은 직접 하지 않음 |
| 워커 세션 | 작업마다 git worktree로 격리해 설계·구현·테스트·문서 작성·조사·일반 작업, PR 생성 |
| `steward status` | 확인 필요 항목·워커·세션 컨텍스트 사용량·CLI 쿨다운·worktree·최근 이벤트를 한 화면에 표시 |

## 기능

명령과 플래그의 기준은 `steward help`입니다. 자세한 동작은 각 줄의 문서에 있습니다.

| 명령 | 하는 일 | 문서 |
| --- | --- | --- |
| `steward hook pre-tool-use` | Claude Code `PreToolUse` hook. 관리 세션의 쓰기 도구·쓰기성 Bash와 `Task`/`Agent` 서브에이전트를 차단(허용 목록 방식, fail-closed. 서브에이전트는 설정 `allowedTools`에 `"Agent"`를 넣으면 허용). 차단은 `hook_denied` 이벤트로 남음 | [hook](docs/claude-code-hook.md) |
| `steward hook session-touch`, `steward hook codex-session` | 판정 없이 hook 없는 Claude Code 관리 세션·Codex 관리 세션을 `status`의 Sessions에 등록 | [hook](docs/claude-code-hook.md#hook-없는-관리-세션-등록session-touch) |
| `steward git` | 저장소 설정의 외부 프로그램(fsmonitor·외부 diff·textconv·filter·merge 드라이버·gpg·pager·훅·원격 helper)을 끈 채로 git 조회(safegit) | [git](docs/worktree-and-git.md#git-관리-세션의-git-조회) |
| `steward route`, `steward route report` | 작업 유형(`fix`·`impl`·`design`·`review`·`read`·`docs`·`general`)별 CLI·모델·폴백 추천, `--live`로 쿨다운 CLI 건너뛰기, 한도·리셋 기록 | [routing.md](routing.md) |
| `steward wt create\|list\|clean` | 워커용 worktree 생성·목록·안전한 정리(머지·미커밋·ignored 산출물 확인) | [wt](docs/worktree-and-git.md#wt) |
| `steward worker add\|update\|list\|stale\|remove` | 워커 상태(대기·진행·에이전트 리뷰·사람 리뷰·막힘·완료) 기록과 동시 워커 상한 | [worker](docs/workers.md#worker-상태-추적) |
| `steward worker start` | 워커 기록의 CLI·모델·worktree와 `notes/` 아래 지시문 파일로 워커를 띄움(헤드리스 또는 터미널 새 탭) | [worker start](docs/workers.md#worker-start-관리-세션의-워커-띄우기) |
| `steward worker run` | 기록된 worktree에서만 워커 CLI를 실행하고 한도·모델 오류 감지, 결과 줄(`STEWARD_RESULT`)과 근거 대조 기록 | [worker run](docs/workers.md#worker-run) |
| `steward worker doctor` | 워커가 쓸 실행 환경(실행 파일·쓰기 경로·네트워크·포트·명령 허용)을 미리 진단 | [worker doctor](docs/workers.md#worker-doctor-실행-환경-사전-진단) |
| `steward worker intervene`, `steward worker feedback` | 사람이 대신 한 일(개입)과 재지시·불수용·오작업 지적(피드백)을 이벤트로 기록 | [report](docs/report.md#수동-개입-기록-worker-intervene), [retro](docs/retro.md) |
| `steward review record\|check\|dismiss` | 리뷰 게이트: 리뷰 모델이 모든 구현 모델과 다른 계열·동급 이상인지 등급표로 확인 | [리뷰 게이트](docs/review.md) |
| `steward review format`, `steward review risk` | 리뷰 결과를 "꼭 고칠 것·개선할 것"으로 정리, 변경 위험도(낮음·보통·높음) 표시 | [리뷰 게이트](docs/review.md#review-format과-review-risk) |
| `steward status` | 단일 터미널 대시보드(`--watch`), 한 줄 요약(`--compact`), 기계용 스냅샷(`--json`) | [status](docs/status.md) |
| `steward report` | 이벤트 로그로 리드타임·실행 실패율·재작업·개입·hook 차단 집계 | [report](docs/report.md) |
| `steward retro` | 재지시·불수용·오작업 신호 분류와 원인 후보. `--include-transcripts`로 대화 로그 보조 분류, `--dry-run`·`--create-pr`로 개선안 Draft PR, `--patch`로 대상 파일 자동 패치 Draft PR | [retro](docs/retro.md) |
| `steward handoff check`, `steward task check`, `steward harness check` | 인계 메모 충돌, 워커 지시문 누락, 지시·설정이 없는 명령·플래그·키를 가리키는지 점검 | [관리 세션](docs/manager-session.md) |
| `steward repos`, `steward project list\|doctor\|launch-args` | 최근 작업한 저장소 후보, 여러 프로젝트를 관리하는 관리 세션의 접근 범위·차단 계층 진단 | [repos](docs/workers.md#repos-최근-작업한-저장소), [project](docs/projects.md) |
| `steward terminal list\|launcher`, `steward-open` | 관리 세션·대시보드·워커를 새 터미널 탭으로 열기(zsh 도우미 `steward-open`, 설정 `terminal`) | [터미널 설정](docs/configuration.md#터미널-설정) |
| `steward-bench list\|check\|run\|summary\|compare` | 평가 벤치마크: 단일 세션(A)·steward(B)·교차 리뷰(C) 비교, 저장된 결과의 전후 비교(`compare`) | [bench](bench/README.md) |
| 이벤트 로그·Slack 알림 | 워커·한도·리뷰 게이트 이벤트를 `events.jsonl`에 메타데이터만 기록. 선택적 Slack 알림(기본 꺼짐) | [이벤트 로그](docs/status.md#이벤트-로그-eventsjsonl) |

## 요구 사항

- macOS(arm64·amd64) 또는 Linux(amd64·arm64)
- Go 1.23 이상(`go.mod`의 `go 1.23`). macOS는 `brew install go`로 설치할 수 있습니다.
- `git`
- 관리 세션용 [Claude Code](https://claude.com/claude-code)(`claude`)
- 워커 CLI 하나 이상: `claude`, `codex`, `agy`, Cursor CLI(`cursor-agent`). 쓰는 CLI에 로그인돼 있어야 합니다.
- 선택: `steward-open`에 `zsh`, `steward retro --create-pr`에 `gh`, Slack 알림에 봇 토큰

## 설치

```sh
git clone https://github.com/nowgnas/steward.git
cd steward
./scripts/install.sh --dry-run   # 설치 대상 경로만 출력(빌드·쓰기 없음)
./scripts/install.sh             # 또는 make install
```

- `~/.local/bin/steward`와 `~/.local/bin/steward-open`을 설치합니다(`STEWARD_INSTALL_DIR`로 변경, 같은 이름의 파일은 덮어씀). 설치 위치가 PATH에 없으면 추가할 줄을 안내합니다.
- 스킬 `skills/cos/`의 모든 파일(본문 `SKILL.md`와 본문이 가리키는 상황별 절차 파일)을 `~/.claude/skills/cos/`에 설치합니다(`STEWARD_SKILL_DIR`로 변경). 내용이 다른 기존 파일은 `<파일>.bak.<시각>`으로 백업한 뒤 덮어씁니다.
- 스킬과 `steward-open`의 원본은 이 저장소입니다. 설치된 사본을 고치지 말고 저장소를 고쳐 다시 설치합니다.
- 사용자별 규칙(보고 언어 등)은 설정 폴더(기본 `~/.config/steward/`)의 `cos.local.md`에 적습니다. 있으면 설치하는 `SKILL.md` 끝에 `## 로컬 규칙`으로 덧붙습니다. 고친 뒤에는 다시 설치합니다.

## 빠른 시작

1. **관리 세션 전용 hook 설정을 만듭니다.** hook은 관리 세션에만 걸어야 하므로 저장소의 `.claude/settings.json`이 아니라 별도 파일에 둡니다(`steward-open`이 이 경로를 씁니다).

   `~/.config/steward/claude-settings.json`

   ```json
   {
     "hooks": {
       "PreToolUse": [
         { "matcher": "*", "hooks": [{ "type": "command", "command": "steward hook pre-tool-use || exit 2", "timeout": 10 }] }
       ]
     }
   }
   ```

   `|| exit 2`를 빼지 마세요. `steward`를 찾지 못해도 도구가 그대로 실행되지 않고 차단되게 합니다. 자세한 내용은 [Claude Code hook 연결](docs/claude-code-hook.md)에 있습니다.

2. **관리 세션을 엽니다.** 설정 파일(`~/.config/steward/config.json`)은 없어도 기본값으로 동작합니다.

   ```sh
   steward-open ~/src/app          # 새 터미널 탭에 관리 세션(cos)과 status --watch(기본 macOS Terminal.app)
   # 또는 직접
   claude --settings ~/.config/steward/claude-settings.json
   ```

   기본 터미널 프리셋(Terminal.app·Ghostty)은 macOS 전용이라 Linux에서는 `steward-open`이 오류로 끝납니다. Linux에서는 위의 `claude --settings ...`로 직접 실행하거나, 설정 `terminal`에 명령 템플릿을 적은 뒤 `steward-open`을 쓰세요([터미널 설정](docs/configuration.md#터미널-설정)).

3. **관리 세션에 일을 맡깁니다.** 관리 세션(cos 스킬)이 아래 흐름을 스스로 실행합니다. 사람이 직접 실행해도 같습니다.

   ```sh
   steward route --task impl                       # 작업 유형별 CLI·모델 추천
   steward wt create fix-login --repo ~/src/app    # worktree와 steward/fix-login 브랜치
   steward worker add fix-login --cli codex        # 워커 기록(모델을 비우면 route 추천 모델)
   # 관리 세션이 ~/.local/state/steward/notes/fix-login/task.md에 지시문 작성
   steward task check fix-login                    # 지시문 누락 점검(경고만)
   steward worker start fix-login --prompt-file fix-login/task.md --dry-run
   steward worker start fix-login --prompt-file fix-login/task.md
   ```

4. **상태를 보고 리뷰·정리합니다.**

   ```sh
   steward status --watch                          # 다른 터미널에서 대시보드
   steward review record --slug fix-login --cli codex --model gpt-6.1-sol
   steward review check --slug fix-login --cli claude --model opus     # 다른 계열·동급 이상이면 통과(0)
   steward review risk fix-login                   # 변경 위험도와 근거
   steward worker update fix-login --status done
   steward wt clean --repo ~/src/app               # dry-run: 지울 목록과 사유
   steward wt clean --repo ~/src/app --apply       # 머지됐고 변경 없는 worktree만 삭제
   ```

## 사용 예

```sh
# 상태
steward status                        # 한 번 출력
steward status --compact              # 한 줄 요약(tmux 상태줄 등)
steward status --json                 # 기계용 스냅샷

# 배정과 쿨다운
steward route --task review --impl codex
steward route report --cli claude --status limited --reset 2027-06-30T14:10:00+09:00   # 날짜는 자리표시자: CLI가 알려 준 앞으로의 리셋 시각으로 바꿀 것(지난 시각이면 기본 30분)
steward route --task impl --live      # 쿨다운 중인 CLI를 건너뜀

# 워커 환경 진단·직접 실행
steward worker doctor fix-login --net github.com --cmd "go test ./..."
steward worker run --cli claude --dir ~/work/app-wt/fix-login -- claude -p "스펙대로 구현"

# 외부 프로그램을 끈 git 조회
steward git -C ~/work/app-wt/fix-login log --oneline -10

# 지표와 회고
steward report --since 7d
steward worker feedback fix-login --kind redo --category spec
steward retro --since 14d                                   # 리포트(읽기 전용)
steward retro --include-transcripts                         # 대화 로그 보조 분류 포함
steward retro --dry-run --repo ~/src/steward                # 개선안 PR 미리보기
steward retro --patch --dry-run --repo ~/src/steward        # 자동 패치 계획 미리보기

# 벤치마크 전후 비교(install.sh는 steward-bench를 설치하지 않으므로 소스 저장소에서 빌드, 저장된 결과만 읽음)
make bench-build                      # bin/steward-bench
bin/steward-bench compare --before before-C.jsonl --after after-C.jsonl --config C
```

사람용 출력 언어는 명령마다 다릅니다. 대부분은 한국어지만 `status` 화면 문구는 영어입니다([status](docs/status.md)). `--json`을 주면 기계용 JSON을 출력합니다. 대부분의 `--json` 출력(`status`·`worker`·`review`·`report`·`route --live`·`route report` 등)에는 스키마 `version` 필드가 있지만, `--live` 없는 `route --task ... --json`과 `wt create|list|clean --json`에는 아직 없습니다.

## 종료 코드

| 코드 | 뜻 |
| --- | --- |
| 0 | 성공(hook은 차단할 때도 0, JSON 결정으로 알림) |
| 1 | 실행 오류 |
| 2 | 사용법 오류 |
| 3 | 사용 가능한 CLI 없음(`route --live`) |
| 4 | 판단 불가(`review check`: 등급표에 없는 모델) |
| 5 | 검사 불통과·정책 차단(`review check`, `handoff check` 충돌, `worker doctor`·`project doctor` 막는 항목, `retro --create-pr` 정책 차단) |

명령별 세부 규칙은 [공통 규약](docs/conventions.md#종료-코드)에 있습니다.

## 문서

| 문서 | 내용 |
| --- | --- |
| [docs/configuration.md](docs/configuration.md) | 경로 결정 규칙, 설정 파일의 모든 키(저장소 안 `allowedWritePaths` 경고 포함), 터미널 설정 |
| [docs/claude-code-hook.md](docs/claude-code-hook.md) | 관리 세션 hook 연결과 판정 규칙(서브에이전트 차단 포함), session-touch·Codex 세션 등록 |
| [docs/delegation.md](docs/delegation.md) | 작업 위임 원칙: 관리 세션과 워커의 나눔, 작업 유형별 `--task`, 직접 해도 되는 예외 |
| [docs/manager-session.md](docs/manager-session.md) | 관리 세션(cos)의 완료 보고·인계 메모, `handoff check`·`task check`·`harness check` |
| [docs/workers.md](docs/workers.md) | 워커 상태 추적, `worker start`·`doctor`·`run`, Cursor 워커, `repos` |
| [docs/review.md](docs/review.md) | 리뷰 게이트(`review record`·`check`·`dismiss`), 등급표, `review format`·`risk` |
| [docs/status.md](docs/status.md) | `status` 화면·옵션·키, 리뷰 게이트 Attention, 세션 컨텍스트, 이벤트 로그, Slack 알림 |
| [docs/worktree-and-git.md](docs/worktree-and-git.md) | `wt create`·`list`·`clean`, 외부 프로그램을 끈 `steward git` |
| [docs/projects.md](docs/projects.md) | 여러 프로젝트를 관리하는 관리 세션, 워커 작업 리소스, `project doctor` |
| [docs/report.md](docs/report.md) | `report` 지표와 보존 범위, `worker intervene` |
| [docs/retro.md](docs/retro.md) | `retro` 신호 분류, 대화 로그 보조 분류, 개선안·자동 패치 PR, 안전장치 |
| [docs/development.md](docs/development.md) | 빌드·검사, hook 성능, e2e 시나리오, 평가 벤치마크, 로드맵 |
| [docs/ci.md](docs/ci.md) | CI 트리거별 검사 범위와 사용량 기준 |
| [docs/conventions.md](docs/conventions.md) | 공통 규약(범위·기술 스택·CLI·경로·보안·협업 규칙) |
| [routing.md](routing.md) | 작업 유형(설계·구현·수정·리뷰·조사·문서·일반 작업) × CLI 배정표, 쿨다운과 `--live` |
| [bench/README.md](bench/README.md) | 평가 벤치마크 과제·실행·채점·전후 비교 |
| [skills/cos/SKILL.md](skills/cos/SKILL.md) | 관리 세션 스킬 원본(필수 규칙). 상황별 절차: [handoff.md](skills/cos/handoff.md)(인계 메모), [failure-recovery.md](skills/cos/failure-recovery.md)(실패 복구), [worktree-cleanup.md](skills/cos/worktree-cleanup.md)(worktree 정리), [worker-launch.md](skills/cos/worker-launch.md)(워커 실행 세부), [multi-repo.md](skills/cos/multi-repo.md)(여러 저장소), [concurrent-workers.md](skills/cos/concurrent-workers.md)(동시 워커), 토큰 절감 규칙 [token-usage.md](skills/cos/token-usage.md) |

## 레포 구조

```
cmd/steward/        서브커맨드 분기
internal/config/    설정 로딩, 경로 결정
internal/state/     상태 파일 읽기·쓰기(flock + 원자적 쓰기)
internal/hook/      PreToolUse 판정
internal/safegit/   외부 프로그램을 끈 git 조회(steward git, worktree 변경 확인)
internal/route/     작업 유형별 CLI·모델 배정표
internal/status/    단일 터미널 상태 뷰(수집·렌더링·watch)
internal/notify/    선택적 Slack 알림(허용 저장소·중복 방지)
internal/worktree/  worktree 생성·목록·정리
internal/harness/   하네스 지시 점검(harness check: 없는 명령·플래그·설정 키)
internal/project/   등록된 프로젝트의 관리 세션 작업 폴더(launch-args)와 접근 계층 진단(project doctor)
internal/retro/     재지시·불수용·오작업 신호 분류·원인 매핑·정책 검사·개선안 PR(steward retro)
internal/repoid/    원격 URL을 정규화 식별자(host/owner/repo)로 바꾸기
e2e/                장애 주입(make e2e)·정책 우회(make e2e-live) 시나리오
cmd/steward-bench/  평가 벤치마크 러너(steward 본체와 따로 빌드)
internal/bench/     벤치마크 과제·작업 폴더·채점·요약·전후 비교
bench/              벤치마크 데이터(예제 저장소·과제·구성, 별도 모듈)
skills/cos/         Chief of Staff 스킬(설치 이름 cos, 필수 규칙 SKILL.md + 상황별 절차 파일·token-usage.md)
routing.md          배정표(사람이 읽는 기준)
scripts/install.sh  macOS·Linux 설치(steward + steward-open + cos 스킬, --dry-run 지원)
scripts/steward-open  관리 세션·대시보드·워커를 새 터미널 탭으로 여는 zsh 도우미(설정 terminal)
docs/               설정·기능별 사용법·CI·공통 규약 문서
```

## 원칙

- 외부 의존성을 추가하지 않습니다(`go.mod`에 `require` 없음).
- 비공개 코드·비밀값은 로컬 밖으로 옮기지 않습니다.
- 변경은 PR과 merge commit으로만 반영합니다.

레포 구조·CLI·경로·종료 코드·협업 규칙 등 공통 규약은 [docs/conventions.md](docs/conventions.md)에 있습니다. 라이선스는 [MIT](LICENSE)입니다.
