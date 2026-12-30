# 회고(retro): 재지시·불수용·오작업 신호 분석과 개선안 PR

`steward retro`는 상태 폴더의 이벤트 로그(`events.jsonl`, 회전된 `events.jsonl.1` 포함)에서 **재지시(redo)·불수용(reject)·오작업(wrong)** 신호를 모아 분류하고, 반복 패턴을 스킬·하네스 코드·설정의 원인 후보에 매핑합니다. 기본은 읽기 전용 리포트이고, 명시 플래그(`--create-pr --repo`)를 줄 때만 허용된 개인 저장소에 개선안 **Draft PR**을 만듭니다. 머지는 사람이 합니다.

이슈 #96의 1차 MVP 범위입니다. 자동 코드 패치, 벤치마크 전후 비교는 포함하지 않습니다. 대화 로그는 `--include-transcripts`를 줄 때만 보조 신호(`transcript` 등급)로 개수만 셉니다([대화 로그 보조 분류](#대화-로그-보조-분류---include-transcripts)).

## 신호 기록: `steward worker feedback`

사용자가 작업을 다시 지시하거나, 결과를 받아들이지 않거나, 잘못 작업했다고 지적하면 관리 세션이 기록합니다.

```sh
steward worker feedback fix-login --kind redo --category spec
steward worker feedback fix-login --kind wrong --category verify --json
steward worker feedback fix-login --kind reject --repo ~/src/app   # worker remove 뒤
```

| 플래그 | 값 |
| --- | --- |
| `--kind` | `redo`(재지시), `reject`(불수용), `wrong`(오작업). 필수 |
| `--category` | `spec`(요구·지시 이해), `verify`(검증), `scope`(범위), `style`(스타일), `other`(기타). 선택 |
| `--repo` | 워커 기록이 지워진 뒤 대상 저장소 경로. 심볼릭 링크를 푼 git toplevel의 `origin`을 씀. 워커 기록이 남아 있는데 그 저장소와 다른 저장소를 가리키면 종료 코드 2로 거부 |
| `--json` | 기계용 출력(`version` 포함) |

- 자유 텍스트 플래그는 없습니다. 대화 원문·경로·비밀값이 이벤트에 들어가지 않게 합니다.
- 저장소는 워커 기록의 저장소에서 찾아 `origin`을 `host/owner/repo`로 정규화해 이벤트 `repo` 필드에 남깁니다(로컬 경로는 남기지 않음). 원격이 없으면 비워 둡니다.
- 이 이벤트가 유일한 기록이므로, 기록에 실패하면 경고로 넘기지 않고 종료 코드 1로 실패합니다.

## 분석: `steward retro`

```sh
steward retro                                   # 최근 7일, 한국어 리포트
steward retro --since 14d --json                # version 1, incompletePeriod 포함
steward retro --from 2026-12-01 --to 2026-12-15 # 날짜는 KST 0시, [from, to)
steward retro --output ~/retro-2026-12.md       # 로컬 파일로 저장(권한 600, 기존 파일도 600으로 바꿈)
steward retro --dry-run --repo ~/src/steward    # PR 미리보기(원격에 닿지 않음)
steward retro --include-transcripts             # 대화 로그 보조 분류 절을 덧붙임(로컬 세션 기록을 읽음)
steward retro --create-pr --repo ~/src/steward  # 정책 통과 + minCount 이상이면 Draft PR
```

- 기간은 `steward report`와 같은 `[from, to)`입니다. `--since`는 Go 기간이나 `<N>d`, `--from`·`--to`는 `YYYY-MM-DD`(KST) 또는 RFC3339를 받습니다.
- 기간 시작이 가장 오래된 보존 이벤트보다 앞서면(로그 회전) 리포트에 경고를 내고 `--json`의 `incompletePeriod`가 `true`입니다.
- `--min-count`는 1 이상이어야 하고, 설정 `retro.minCount`(기본 3)보다 **높일 때만** 효과가 있습니다. `--dry-run`·`--create-pr`의 기준은 `max(retro.minCount, --min-count)`라서 설정의 프라이버시 하한을 실행 플래그로 낮출 수 없습니다.

### 분류

| 출처 | 분류 | 신뢰도 | 규칙 |
| --- | --- | --- | --- |
| `user_feedback` | `redo`·`reject`·`wrong` | `explicit` | `steward worker feedback`으로 남긴 기록(카테고리 보존) |
| `worker_updated` | `redo` | `inferred` | 사람 리뷰·에이전트 리뷰·완료 → 진행으로 돌아간 전이(`steward report`의 재작업과 같음) |
| `worker_intervened` | `wrong` | `inferred` | `--kind fix` 또는 `--kind rerun` 개입 |
| `review_saved` | `wrong` | `inferred` | 리뷰 결과에 must fix가 1건 이상. 작업이 다시 시작(→ `running`)되기 전에 같은 결과를 다시 저장한 것은 한 번만 셉니다 |
| `hook_denied` | 운영 지표 | `operational` | slug 없는 전역 이벤트라 작업별 분류와 따로 셈 |

신호로 세지 않는 것: `cli_limited`, 시작 실패, `review_failed`(모델 등급·계열 검사), `review_dismissed`, `review record --new`로 slug를 다시 쓴 직전의 재작업 전이(그 사이 다른 상태 변경이 끼어도, 기간 뒤에 기록돼도 다음 검토·완료 상태 전이면 뺌), 워커 기록의 `LastRun.EvidenceCheck`(현재 상태를 덮어쓰는 필드). 결과 줄이 없거나 깨진 실행(`result missing`·`invalid`)은 신호가 아니라 원인 매핑의 근거로만 씁니다. "must fix 뒤 재작업" 짝짓기는 같은 `(repo, slug)`에서 must fix 리뷰 뒤의 재작업만 보고, must fix 0건 리뷰가 저장되면 앞선 must fix는 만료돼 그 뒤 재작업과 짝짓지 않습니다.

자동 이벤트에서 읽은 `inferred`는 관측 후보일 뿐 원인이 확정된 것이 아닙니다.

### 원인 후보

근거가 2건 이상 모일 때만 후보로 묶고, 후보마다 관측 근거·변경 대상 파일·개선 제안 체크리스트·**반증 조건**을 적습니다. 근거가 모자라거나 `style`·`other`·미지정 카테고리인 신호는 `unattributed`(귀속 불가)로 남깁니다.

| 후보 | 근거 | 변경 대상 |
| --- | --- | --- |
| `task-spec` 작업지시문 부족 | `spec`·`scope` 피드백, must fix 뒤 반복 재작업 | `skills/cos/SKILL.md`, `internal/worker/task_check.go` |
| `verify` 검증 기준 부족 | `verify` 피드백, 반복 fix·rerun 개입 | `skills/cos/SKILL.md`, `internal/config/config.go`, `internal/worker/start.go` |
| `result-line` 결과 줄 안내·파싱 | 결과 줄 누락·깨짐 반복 | `internal/worker/result.go` |
| `hook-boundary` 쓰기 경계 마찰 | hook 거부 5건 이상 | `skills/cos/SKILL.md`, `internal/hook/hook.go` |
| `unattributed` 귀속 불가 | 위에 묶이지 않은 신호 | 없음 |

### 대화 로그 보조 분류 (`--include-transcripts`)

`--include-transcripts`를 주면 로컬 세션 기록(Claude Code transcript·Codex rollout)의 **사용자 발화**를 결정론적 키워드 패턴으로 재지시(redo)·불수용(reject)·오작업(wrong)과 카테고리(`spec`·`verify`·`scope`·`style`·`other`)로 분류해 `transcript` 등급 보조 신호로 덧붙입니다. 리포트·`--json`·`--output`·`--dry-run`·`--create-pr` 모두에 쓸 수 있고, 주지 않으면 세션 기록을 열지 않습니다.

```sh
steward retro --include-transcripts --json
steward retro --dry-run --repo ~/src/steward --include-transcripts
```

- **등급 분리:** `transcript`는 `explicit`·`inferred`와 따로 셉니다. 신호 합계(`summary.total`), `minCount` 비교, 원인 후보 매핑에 넣지 않습니다. 대화 로그만으로 PR 생성 기준을 넘기지 않습니다. 결과는 `--json`의 `summary.transcript`(`confidence: "transcript"`)와 리포트의 "대화 로그 보조 분류 (transcript)" 절에 나옵니다.
- **읽는 위치:** 설정 `sessionLogRoots`(키 `claude`·`codex`), 없으면 `~/.claude/projects`·`~/.codex/sessions` 아래 `*.jsonl` 일반 파일만 읽습니다. 심볼릭 링크(파일·폴더)는 따라가지 않고 실제 경로가 루트 밖이면 건너뜁니다. 파일은 `O_NOFOLLOW`·`O_NONBLOCK`으로 열고 열린 파일이 탐색 때 본 일반 파일과 같을 때만 읽으므로, 그 사이 링크·FIFO·다른 파일로 바뀌어도 열지 않습니다. 수정 시각이 기간 시작보다 앞선 파일은 열지 않고, 발화 타임스탬프가 `[from, to)` 안인 것만 셉니다. 4 MiB를 넘는 줄은 모으지 않고 버립니다.
- **세는 발화:** 사람이 입력한 user 발화만 셉니다. assistant 응답, 도구 결과(`tool_result`), 메타·사이드체인(서브에이전트 지시)·압축 요약, CLI가 넣은 메시지(`<command-name>`·`<system-reminder>`·환경 컨텍스트 등)는 무시합니다. Codex는 같은 발화가 `event_msg`(`user_message`)와 `response_item` 두 줄로 남을 수 있어 발화 단위로 중복을 뺍니다: `event_msg` 발화는 모두 세고, `response_item` 발화는 공백을 정리한 내용이 같고 타임스탬프가 5초 안인 `event_msg`와 짝이 없을 때만 셉니다. 짝은 같은 내용끼리 시간 순으로 1:1로 맞추므로(`response_item`마다 아직 짝이 없는 5초 안 `event_msg` 중 가장 이른 것) 사용자가 같은 말을 여러 번 하면 말한 횟수대로 세고, `response_item`만 남긴 예전 형식이 한 세션에 섞여도 그 발화를 셉니다. 짝은 기간 앞뒤 5초 안 발화와도 맞추되(그 밖 발화는 보관하지 않음) 세는 것은 기간 안 발화뿐입니다(기간 경계에 걸친 한 발화는 `event_msg` 타임스탬프 기준). 한 발화에서 같은 종류는 키워드가 여럿 걸려도 1건입니다. 비대화형 워커 세션(Codex `session_meta`의 `source`가 `exec`이거나 `originator`가 `codex_exec`, Claude Code `entrypoint`가 `sdk-cli`)은 사람이 쓴 대화가 아니므로 스캔·귀속·제외 어디에도 세지 않습니다.
- **Fail-closed 저장소 필터링:** 세션의 작업 폴더(`cwd`)를 심볼릭 링크를 푼 git toplevel의 `origin`으로 정규화해(설정 URL·fetch URL·push URL이 모두 같아야 함) `retro.allowedRepos`와 정확히 같을 때만 셉니다. `cwd`가 없거나 상대 경로·없는 폴더·git 저장소가 아님·`origin` 없음·github.com이 아님·허용 목록 밖·한 세션의 `cwd`가 서로 다른 저장소이거나 16개를 넘음 중 하나라도 해당하면 그 세션은 통째로 빼고 제외 수로만 셉니다. 귀속 판정은 세션 파일 전체에 기록된 `cwd` 기준입니다. Claude Code는 기간 밖 레코드·메타 레코드의 `cwd`도 판정에 넣으므로, 기간 밖에서 다른 저장소로 옮긴 세션은 기간 안 발화까지 통째로 뺍니다(fail-closed). `allowedRepos`가 비면 세션 파일을 열지 않고 빈 집계입니다. `retro.enabled`와 관계없이 이 필터는 항상 적용됩니다. 저장소 확인용 git은 `safegit` 전역 옵션으로 실행해 저장소 설정의 훅·외부 프로그램을 실행하지 않고 원격에 닿지 않습니다.
- **외부 산출물:** `--dry-run`·`--create-pr`의 문서·PR 본문·미리보기(JSON 포함)에는 `--repo` 대상 저장소로 귀속된 종류별·카테고리별 개수만 넣습니다. 활동량을 드러내는 세션 수·발화 수, 다른 저장소의 개수, 스캔·제외 세션 수, 저장소별 표(`byRepo`), 저장소 식별자는 넣지 않습니다. 대상 저장소의 transcript 합계가 유효 `minCount` 미만이면 개수도 싣지 않고 "minCount 미만으로 생략"만 표시합니다(JSON은 `"omitted": true`). 로컬 리포트에는 스캔·귀속·제외 세션 수와 허용 저장소별 표가 나옵니다(로컬 전용).
- **시간 제한:** 스캔(저장소 확인 포함)은 5분 안에 끝나야 합니다. 넘으면 부분 집계를 쓰지 않고 종료 코드 1로 실패합니다. 오류 문구는 원인(시간 제한 초과·취소·그 밖의 실패)만 알리고 로컬 경로는 싣지 않습니다.

## 설정

```json
{
  "retro": {
    "enabled": true,
    "allowedRepos": ["github.com/nowgnas/steward"],
    "minCount": 3
  }
}
```

| 키 | 설명 |
| --- | --- |
| `enabled` | `true`일 때만 PR을 만듭니다(기본 `false`) |
| `allowedRepos` | PR을 만들어도 되는 저장소의 정규화 식별자 `github.com/owner/repo`. 정확히 일치해야 합니다(owner·repo는 대소문자를 가리지 않고 소문자로 저장·비교). github.com이 아닌 host, glob(`*`·`?`·`[`), 로컬 경로(`/`·`~`·`.`로 시작), 스킴이 있는 URL·`git@…` 형식은 설정 오류입니다 |
| `minCount` | PR을 만드는 최소 신호(explicit+inferred) 수(기본 3). 소량 집계로 개별 작업을 유추하지 않게 합니다. `transcript` 보조 신호는 넣지 않습니다 |

## 안전장치

- **Fail-closed 정책:** `retro.enabled`가 `true`이고 `retro.allowedRepos`가 비어 있지 않아야 합니다. `--repo`는 심볼릭 링크를 푼 실제 git toplevel의 `origin`을 정규화해 `allowedRepos`와 정확히 비교합니다(경로 일치·glob 없음, `notify.allowedRepos`의 규칙과 다름). github.com의 owner·repo는 소문자로 정규화해 비교합니다(`git@github.com:Me/Proj.git`은 `github.com/me/proj`). `origin`이 github.com 저장소가 아니면 막습니다. 하나라도 어긋나면 종료 코드 5입니다.
- **github.com 고정:** `gh`는 사용자 환경의 `GH_HOST`와 관계없이 `GH_HOST=github.com`으로 실행합니다.
- **push 대상 고정:** `remote.origin.url`(여러 개면 전부), `git remote get-url --push --all origin`(`remote.origin.pushurl`·`url.*.pushInsteadOf` 반영), `git ls-remote --get-url origin`(`url.*.insteadOf` 반영)을 모두 정규화해 하나로 같고 `allowedRepos`와 같아야 합니다. 원격 URL은 `https://`·`http://`·`ssh://`나 scp 형식(`git@host:owner/repo`)만 받습니다. 스킴 없는 `github.com/owner/repo`는 git에서 상대 로컬 경로라 원격으로 보지 않습니다. push 직전에 한 번 더 확인합니다.
- **관리 세션 hook:** 관리 세션에서는 `steward retro --create-pr`(`--create-pr=true` 포함)를 막고, `--output`은 대상이 `notes/`나 `allowedWritePaths` 안일 때만 허용합니다(`allowedBashPrefixes`로도 넓힐 수 없음). 읽기 전용 `steward retro`·`--json`·`--dry-run`은 그대로 됩니다. PR 생성은 사람이 직접 실행하거나 아래 주기 실행으로 합니다.
- **저장소 귀속:** PR 집계에는 이벤트 `repo`가 대상 저장소와 정확히 같은 신호만 넣습니다. `repo`가 비었거나(이 기능 전 이벤트, 원격 없는 저장소, `hook_denied`처럼 전역 이벤트) 다른 저장소인 신호는 무조건 빼고, PR 본문에는 뺀 건수도 적지 않습니다. 그래서 PR의 운영 지표(hook 거부)는 보통 0입니다.
- **최소 건수:** 귀속 신호가 `minCount` 미만이면 PR을 만들지 않고 종료 코드 0으로 끝냅니다.
- **멱등성:** 같은 날짜 브랜치의 열린 PR(`gh pr list --head retro/YYYY-MM-DD --limit 100`으로 최대 100건을 받아 fork PR을 뺀 뒤 판단하므로, 같은 이름의 fork PR이 100건을 넘게 앞서면 자기 PR을 놓칠 수 있음)이나 다른 날짜의 열린 retro PR(열린 PR 최대 100건에서 `retro/` 접두어)이 있거나(fork에서 온 PR(`isCrossRepository`)은 이름이 같아도 보지 않음), 기본 브랜치에 같은 날짜 문서가 이미 있으면 아무것도 만들지 않고 0으로 끝냅니다.
- **PR 생성 실패 복구:** push 뒤 `gh pr create`가 실패하면 종료 코드 1이고 브랜치는 원격에 남습니다. 같은 명령을 다시 실행하면, 원격 `retro/YYYY-MM-DD` 브랜치가 기본 브랜치 계보 위의 커밋 1개이고(부모가 1개이며 현재 기본 브랜치의 조상, `git rev-list --count <기본>..<브랜치>`가 1 — 그 사이 기본 브랜치가 전진해도 됨) 바꾼 파일이 일반 파일(`git ls-tree` 모드 `100644`)인 `docs/retro/YYYY-MM-DD.md` 하나뿐이며 그 내용이 이번 개선안과 같을 때 **다시 push하지 않고** 그 브랜치로 `gh pr create --draft`만 다시 시도합니다(상태 `recovered`). 브랜치 내용이 그렇지 않으면(다른 계보·부모 없는 orphan·머지 커밋·심볼릭 링크나 실행 파일·내용 다름) 손대지 않고 건너뜁니다(`skipped_branch`). 건너뛴 브랜치는 직접 확인하고 지운 뒤 다시 실행해야 새 브랜치를 만듭니다.
- **격리된 작업:** 대상 저장소의 작업 트리는 건드리지 않습니다. `origin`의 기본 브랜치를 받아 임시 폴더에 detached worktree를 만들고 `docs/retro/YYYY-MM-DD.md` 1개만 씁니다. `docs`·`docs/retro`·대상 파일을 한 단계씩 `Lstat`으로 보고 심볼릭 링크(또는 폴더가 아닌 것)가 있으면 중단합니다. 쓰기 전·후·스테이지 후·커밋 후마다 `git status --porcelain`이 예상과 정확히 같은지 확인하고, push 직전에 `git diff-tree --no-commit-id --name-only -r HEAD`로 최종 커밋이 바꾼 파일이 그 문서 1건뿐인지(부모가 기본 브랜치 계보인지, 일반 파일인지) 확인합니다. 하나라도 다르면 중단합니다. push 직전에 `origin`을 다시 확인하고, `git push origin HEAD:refs/heads/retro/YYYY-MM-DD`(강제 push 없음) → `gh pr create --draft --repo <owner/repo>` 순서로 올린 뒤 임시 worktree를 지웁니다.
- **저장소 설정의 프로그램 차단:** 모든 git 호출은 `steward git`과 같은 `safegit` 전역 옵션(`core.hooksPath=/dev/null`, `core.fsmonitor=false`, `diff.external=`, `gpg.program=` 등과 filter·diff 드라이버 비우기)에 `commit.gpgSign=false`·`push.gpgSign=false`를 더해 실행하고, 전송은 `GIT_ALLOW_PROTOCOL=https:http:ssh`로 제한합니다. 워커가 바꿀 수 있는 저장소 설정의 훅·서명·외부 프로그램이 실행되지 않습니다.
- **머지 없음:** 코드 어디에도 PR 머지 호출이 없습니다(테스트로 확인). GitHub 이슈도 만들지 않습니다.
- **오류 원문 비노출:** git·gh의 stderr는 버리고 "git push 실패(종료 코드 1)" 같은 요약만 보입니다. 인증은 `gh`·git 자체 설정만 쓰고 토큰을 파일·로그에 남기지 않습니다.

## 프라이버시 원칙

- 개선안 문서와 PR 본문에는 **집계 수·비율·카테고리·원인 후보·개선 제안·반증 조건**만 넣습니다. slug, 로컬·절대 경로, 이벤트 `detail` 원문, 대화 원문, 저장소 식별자는 넣지 않습니다(테스트에서 정규식으로 확인).
- **대화 로그(`--include-transcripts`):** 결과에는 카테고리와 개수만 남깁니다. 발화 원문, 세션 기록 파일 경로, 세션의 작업 폴더(`cwd`) 경로, 세션 ID, 브랜치·작업 slug는 어떤 출력(로컬 리포트 포함)에도 넣지 않습니다. 발화는 한 줄씩 읽어 비밀값(PEM 블록, URL 자격 증명, `Bearer` 토큰, GitHub·OpenAI·Slack·Google·AWS 키 형식, `password=`·`token:` 같은 키=값)을 `[REDACTED]`로 지운 뒤 분류하고 바로 버립니다. 마스킹한 결과도 저장·출력하지 않습니다.
- hook 거부 사유는 hook이 기록하는 코드(`invalid_input`·`unknown_tool`·`write_tool`·`bash_unknown`)만 그대로 쓰고, 목록에 없는 값은 모양과 관계없이 `other`로 묶습니다.
- 로컬 리포트(기본 출력·`--output`·`--json`)에는 작업별 신호(slug)와 저장소별 개수가 들어갑니다. 로컬 전용이므로 외부에 붙이지 않습니다. `--output` 파일은 같은 폴더의 600 임시 파일에 쓴 뒤 바꿔 넣으므로, 이미 있던 파일이 644였어도 600이 됩니다.

## 종료 코드

| 코드 | 경우 |
| --- | --- |
| 0 | 리포트·`--output`·`--dry-run`(정책이 막혀도), PR 생성, `minCount` 미달·중복으로 건너뜀 |
| 1 | 실행 오류(상태 파일·git·gh·파일 쓰기, `--repo`가 git 저장소가 아님) |
| 2 | 사용법 오류(모르는 플래그, 잘못된 기간, `--create-pr`에 `--repo` 없음 등) |
| 5 | 정책 차단(`retro.enabled` 꺼짐, `allowedRepos` 비었거나 불일치, `origin` 없음·github.com 아님) |

## 주기 실행 예시

steward는 스케줄러를 설치하지 않습니다. 필요하면 아래처럼 직접 등록합니다. 먼저 `--dry-run`으로 결과를 확인한 뒤 `--create-pr`로 바꾸는 것을 권합니다. `gh`가 로그인되어 있어야 합니다.

crontab(매주 월요일 09:00 KST, 시스템 시각대가 KST라고 가정):

```cron
0 9 * * 1  steward retro --since 7d --create-pr --repo "$HOME/src/steward" >> "$HOME/.local/state/steward/retro-cron.log" 2>&1
```

systemd user timer(`~/.config/systemd/user/steward-retro.service`·`.timer`):

```ini
# steward-retro.service
[Unit]
Description=steward retro 개선안 Draft PR

[Service]
Type=oneshot
ExecStart=%h/.local/bin/steward retro --since 7d --create-pr --repo %h/src/steward
```

```ini
# steward-retro.timer
[Unit]
Description=steward retro 주간 실행

[Timer]
OnCalendar=Mon *-*-* 09:00:00 Asia/Seoul
Persistent=true

[Install]
WantedBy=timers.target
```

```sh
systemctl --user daemon-reload
systemctl --user enable --now steward-retro.timer
```

저장소 경로·실행 파일 위치는 각자 환경에 맞게 바꿉니다.
