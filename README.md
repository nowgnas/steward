# steward

에이전트 작업을 **관리만 하는 비서(Chief of Staff) 세션** 하나로 모아, 요청 접수·스펙 정리·모델 배정·워커 관리·보고 취합을 맡기는 개인용 도구입니다.
Go 표준 라이브러리만 쓰는 단일 바이너리 `steward`와 Claude Code 스킬(`skills/steward/SKILL.md`)로 구성됩니다.

## 구조

```mermaid
flowchart TD
    me([sangwon]) --> slack[Slack 봇 / 터미널]
    slack --> cos[steward 세션<br/>접수 · 의도 확인 · 스펙 · 배정 · 보고 취합]
    cos --> a[워커 A<br/>worktree]
    cos --> b[워커 B<br/>worktree]
    cos -.-> c[워커 C~D<br/>동시 2~4개 상한]
    a --> pr[PR + merge commit]
    b --> pr
```

| 구성 | 역할 |
| --- | --- |
| `steward` 세션 | 요청 접수, 복잡한 요청의 의도 확인, 스펙 정리, CLI 배정, 워커 관리, 보고 취합. 코드는 고치지 않음 |
| 워커 세션 | 작업마다 git worktree로 격리해 구현·테스트·PR 생성 |
| `forge` | 작업 단계·게이트·상태·증거·vault 게시. `steward`는 호출만 함 |
| `herdr` | 세션·worktree 현황 보기 |

## 기능 (Phase 1)

| 명령 | 하는 일 |
| --- | --- |
| `steward hook pre-tool-use` | Claude Code `PreToolUse` hook. 관리 세션의 쓰기 도구·쓰기성 Bash를 차단(허용 목록 방식, fail-closed) |
| `steward route` | 작업 유형(`fix`·`impl`·`review`·`read`)별 CLI·모델·폴백 추천. 배정표는 [`routing.md`](routing.md) |
| `steward wt` | 워커용 worktree 생성·목록·안전한 정리 |

## 설치

Go 1.23 이상이 필요합니다(`go.mod`는 `go 1.23`). macOS(arm64·amd64)와 Linux(amd64·arm64)를 지원합니다.

```sh
git clone https://github.com/nowgnas/steward.git
cd steward
./scripts/install.sh          # 또는 make install
```

- 기본 설치 위치는 `~/.local/bin/steward`입니다. `STEWARD_INSTALL_DIR`로 바꿀 수 있습니다.
- 설치 위치가 PATH에 없으면 스크립트가 추가할 줄을 안내합니다.
- macOS에 Go가 없다면 `brew install go`로 설치합니다.

## 경로와 설정

경로는 환경 변수와 기본 규칙으로 정해지며 macOS·Linux가 같습니다.

| 항목 | 결정 순서 |
| --- | --- |
| 설정 파일 | `STEWARD_CONFIG` → `$XDG_CONFIG_HOME/steward/config.json` → `~/.config/steward/config.json` |
| 상태 폴더 | `STEWARD_STATE_DIR` → 설정 `stateDir` → `$XDG_STATE_HOME/steward` → `~/.local/state/steward` |

설정 파일은 없어도 됩니다. 있으면 아래 키만 쓸 수 있고, 모르는 키나 형식 오류가 있으면 오류로 처리합니다(hook은 차단).

```json
{
  "stateDir": "~/.local/state/steward",
  "worktreeDir": "~/work/steward-wt",
  "maxWorkers": 3,
  "allowedTools": ["mcp__notes__search"],
  "allowedWritePaths": ["~/notes/steward"],
  "allowedBashPrefixes": ["make test"]
}
```

| 키 | 기본값 | 설명 |
| --- | --- | --- |
| `stateDir` | 위 규칙 | 상태 폴더. hook이 쓰기를 허용하는 기본 경로 |
| `worktreeDir` | `../<repo>-wt` | worktree 상위 폴더 |
| `maxWorkers` | `3` | 동시 워커 상한(1 이상, 권장 2~4) |
| `allowedTools` | 없음 | hook이 추가로 허용할 도구 이름 |
| `allowedWritePaths` | 없음 | hook이 추가로 쓰기를 허용할 폴더 |
| `allowedBashPrefixes` | 없음 | hook이 추가로 허용할 Bash 명령 접두어(단어 단위) |

경로 값은 절대 경로나 `~/`로 시작해야 합니다. 상태 파일에는 브랜치·경로·커밋 SHA 같은 메타데이터만 기록하고 코드 본문은 저장하지 않습니다.

## 사용법

종료 코드는 성공 0, 실행 오류 1, 사용법 오류 2입니다. 사람용 출력은 한국어이고, `--json`을 주면 기계용 JSON을 출력합니다.

### route

```sh
steward route --task impl
# 작업: impl (구현)
# 추천: claude (claude-opus-5-5)
# 폴백: 1. codex (gpt-6-sol)

steward route --task impl --json
# {"task":"impl","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6-sol"}]}

steward route --task review --impl codex   # 구현이 codex였으면 리뷰는 claude
steward route --table                      # 전체 배정표
steward route --table --markdown           # routing.md와 같은 표
```

### wt

```sh
steward wt create fix-login              # ../<repo>-wt/fix-login 에 steward/fix-login 브랜치로 생성
steward wt list                          # 경로·브랜치·머지 여부·변경 유무·잠금·고아 표시
steward wt clean                         # dry-run(기본): 지울 목록과 사유만 출력
steward wt clean --apply                 # 조건을 모두 만족한 것만 삭제
```

공통 옵션: `--repo <경로>`(기본 현재 폴더), `--base <브랜치>`(기본 `origin/HEAD` → `main` → `master`), `--json`.

- slug는 소문자·숫자·하이픈만 쓰고, 하이픈으로 시작할 수 없으며 63자 이하입니다.
- 다른 worktree 안에서 실행해도 메인 저장소 기준 위치를 씁니다.
- `clean`은 아래를 **모두** 만족할 때만 삭제합니다.
  1. `steward/` 브랜치이고 메인 worktree가 아님
  2. 잠기지 않음(`git worktree lock`)
  3. 커밋하지 않은 변경이 없음(추적 안 된 파일 포함)
  4. 기본 브랜치(로컬 또는 `origin/<base>`)에 머지됨. 자동 `fetch`는 하지 않음
  5. 생성 후 커밋이 1개 이상 있었음. 막 만든 worktree는 기본 브랜치의 조상이라 머지된 것처럼 보이므로, 생성 시 기록한 base 커밋과 HEAD가 같으면 건너뜀(기록이 없으면 기본 브랜치 HEAD와 비교)
- 삭제는 `git worktree remove`(`--force` 없음)와 `git branch -d`(`-D` 아님)만 씁니다.
- 폴더가 사라진 고아 worktree는 `git worktree prune` 대상으로 표시하고 `--apply`에서 prune합니다.

### hook

```sh
echo '{"tool_name":"Edit","tool_input":{"file_path":"/tmp/x.go"}}' | steward hook pre-tool-use
```

## Claude Code hook 연결

hook은 **관리 세션에만** 걸어야 합니다. 저장소의 `.claude/settings.json`에 넣으면 worktree의 워커 세션까지 막힙니다.
전용 설정 파일을 만들고 관리 세션만 `claude --settings <파일>`로 띄웁니다. 자세한 방법과 판정 규칙은 [`docs/claude-code-hook.md`](docs/claude-code-hook.md)를 보세요.

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "*", "hooks": [{ "type": "command", "command": "steward hook pre-tool-use" }] }
    ]
  }
}
```

```sh
claude --settings ~/.config/steward/claude-settings.json
```

스킬은 `skills/steward/SKILL.md`를 Claude Code 스킬 폴더(예: `~/.claude/skills/steward/`)에 두어 사용합니다.

## 개발

```sh
make build       # bin/steward
make test        # go test -race ./...
make vet         # go vet ./...
make fmt         # gofmt -w .
make fmt-check   # gofmt -l . 결과가 비어 있는지 확인
make dist        # bin/steward-{darwin-arm64,darwin-amd64,linux-amd64,linux-arm64}
make clean       # bin 삭제
```

- 외부 모듈을 쓰지 않습니다(`go.mod`에 `require` 없음).
- `internal/worktree` 테스트는 `t.TempDir()`에 실제 git 저장소를 만들어 돌리므로 `git`이 필요합니다.
- 배정표를 바꾸면 `internal/route/route.go`를 고치고 `steward route --table --markdown` 출력으로 `routing.md`의 표를 바꿉니다. 둘이 다르면 테스트가 실패합니다.

hook 성능은 벤치마크로 확인합니다(목표: 바이너리 1회 실행 5ms 미만).

```sh
go test -run '^$' -bench . -benchtime=200x ./internal/hook/
```

`BenchmarkHookProcess`는 바이너리를 빌드해 프로세스 시작까지 포함한 시간의 중앙값(`median-ms`)을 보고합니다.

## 레포 구조

```
cmd/steward/        서브커맨드 분기
internal/config/    설정 로딩, 경로 결정
internal/state/     상태 파일 읽기·쓰기(flock + 원자적 쓰기)
internal/hook/      PreToolUse 판정
internal/route/     작업 유형별 CLI·모델 배정표
internal/worktree/  worktree 생성·목록·정리
skills/steward/     Chief of Staff 스킬
routing.md          배정표(사람이 읽는 기준)
scripts/install.sh  macOS·Linux 설치
docs/               설정 문서
```

## 원칙

- 외부 의존성을 추가하지 않습니다.
- 회사 코드·비밀값은 맥 로컬 밖으로 옮기지 않습니다.
- 변경은 PR과 merge commit으로만 반영합니다.

## 계획

| 단계 | 내용 |
| --- | --- |
| Phase 1 | `steward` 스킬, write 차단 hook, 정적 배정표(`routing.md`), worktree 생성·정리 |
| Phase 2 | 한도·리셋 기록 기반 자동 분산과 폴백, 리뷰 게이트 자동화, `herdr`·Slack 알림 |
| Phase 3 | 멀티 프로젝트 리드 계층, 작업 큐와 GitHub Issues 동기화 |
