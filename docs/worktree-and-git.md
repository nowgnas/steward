# worktree와 git 조회

워커용 worktree를 만들고 정리하는 `steward wt`와, 외부 프로그램을 끈 채로 git을 조회하는 `steward git`(내부 `internal/safegit`)을 다룹니다.

## wt

```sh
steward wt create fix-login              # ../<repo>-wt/fix-login 에 steward/fix-login 브랜치로 생성(터미널에서 직접 실행하면 브랜치 이름을 물음, --json이면 묻지 않음)
steward wt create fix-login --branch feature/login  # 브랜치 이름을 그대로 지정(묻지 않음)
steward wt list                          # 경로·브랜치·머지 여부·변경 유무·잠금·고아 표시
steward wt clean                         # dry-run(기본): 지울 목록과 사유만 출력
steward wt clean --apply                 # 조건을 모두 만족한 것만 삭제
steward wt clean --include-fresh --apply # 커밋 없이 끝난 작업(리포트만 만든 작업 등)의 worktree도 삭제
steward wt clean --keep-artifacts --apply  # ignored 보고서·로그를 상태 폴더 artifacts/<slug>/<시각>/에 복사한 뒤 삭제
steward wt clean --discard-ignored --apply # ignored 항목을 복사 없이 모두 삭제(검토를 마쳤을 때)
```

공통 옵션: `--repo <경로>`(기본 현재 폴더) 또는 `--project <id>`(등록된 프로젝트 루트), `--base <브랜치>`(기본 `origin/HEAD` → `main` → `master`), `--json`.

- slug는 소문자·숫자·하이픈만 쓰고, 하이픈으로 시작할 수 없으며 63자 이하입니다.
- 다른 worktree 안에서 실행해도 메인 저장소 기준 위치를 씁니다.
- **브랜치 이름(`wt create`):** `--branch <이름>`을 주면 `steward/` 접두어 없이 그 이름을 그대로 씁니다(`git check-ref-format --branch` 규칙, 하이픈 시작 금지 — 어기면 사용법 오류 2). `--branch`가 없고 stdin과 stderr가 모두 터미널이며 `--json`이 아니면 `브랜치 이름 [steward/<slug>]: `을 stderr에 묻고, Enter만 치면 기본값을 씁니다. 그 밖의 경우(파이프·스크립트·에이전트 호출, stderr 리다이렉트, `--json`)에는 묻지 않고 `steward/<slug>`를 씁니다. slug가 잘못됐으면 묻기 전에 사용법 오류로 끝납니다. `@`, `refs/`로 시작하는 이름도 거부합니다. `--branch`나 프롬프트로 직접 준 이름(기본값과 같은 `steward/<slug>`도 포함)의 브랜치가 `origin`에 이미 있으면(마지막으로 받은 원격 추적 ref 기준) 원격과 갈라지지 않게 만들지 않고 실행 오류 1로 끝납니다. `--json`의 `branch`는 실제 쓴 이름입니다. `steward/`로 시작하지 않는 브랜치의 worktree는 `wt clean`이 자동 정리하지 않으며(건너뜀), `status`의 "워커가 없는 worktree" 목록에도 나오지 않습니다.
- `wt create --base-from remote|local` > 설정 `worktreeBase` > 기본 `remote` 순서로 기준 모드를 선택합니다. 브랜치 이름은 `--base` > `origin/HEAD` > `main` > `master` 순서입니다.
- `remote`는 메인 저장소에서만 `git fetch --no-tags --no-recurse-submodules origin +refs/heads/<base>:refs/remotes/origin/<base>`를 실행합니다(30초 제한, 터미널 인증 질문 없음). 성공하면 `origin/<base>`의 SHA에서 생성합니다. 실패하면 마지막 `origin/<base>`, 그것도 없으면 로컬 `<base>`를 쓰고 실패 이유를 경고합니다. `origin` 자체가 없으면 경고 없이 로컬 우선, 없으면 기존 `origin/<base>` 기준입니다. 로컬 브랜치와 메인 체크아웃은 갱신하지 않습니다.
- `local`은 fetch 없이 로컬 `<base>` 우선, 없으면 기존 `origin/<base>`를 씁니다. 로컬이 마지막 원격 추적 ref보다 뒤처진 경고는 이 모드에서만 표시합니다.
- 생성 결과는 기준 ref(`baseRef`), 커밋 SHA(`baseCommit`), fetch 성공 여부(`fetched`)를 텍스트·JSON으로 출력하며, 상태 기록에도 `baseRef`를 남깁니다. 기존 상태 파일도 읽습니다.
- fetch는 메인 저장소 `.git/config`의 remote URL·credential helper를 사용합니다. 워커가 메인 `.git/config`에 쓸 수 없어야 한다는 전제이며, 이슈 #38의 3번 gitdir 검증과 관련됩니다.
- fetch 실패 시에는 워커가 쓸 수 있는 refs 아래의 기존 `refs/remotes/origin/<base>`를 기준으로 사용하므로, 로컬 `refs/heads/<base>`와 같은 수준의 변조 위험이 남습니다.
- `clean`은 아래를 **모두** 만족할 때만 삭제합니다.
  1. `steward/` 브랜치이고 메인 worktree가 아님
  2. 잠기지 않음(`git worktree lock`)
  3. 커밋하지 않은 변경이 없음(추적 안 된 파일 포함)
  4. 기본 브랜치(로컬 또는 `origin/<base>`)에 머지됨. 자동 `fetch`는 하지 않음
  5. 생성 후 커밋이 1개 이상 있었음. 막 만든 worktree는 기본 브랜치의 조상이라 머지된 것처럼 보이므로, 생성 시 기록한 base 커밋과 HEAD가 같으면 건너뜀(기록이 없으면 기본 브랜치 HEAD와 비교)
- `--include-fresh`는 5번 조건만 풉니다. 생성 기록으로 "커밋 없음"을 확인한 worktree만 대상이고, 기록이 없어 추정한 경우·판단 보류는 그래도 건너뜁니다. 완료가 아닌 워커 기록(진행·에이전트 리뷰·사람 리뷰·막힘·대기)이 쓰는 worktree도 건너뛰므로 막 만들어 곧 워커가 쓸 worktree는 지워지지 않습니다. 나머지 조건(변경 없음·잠금 없음 등)은 그대로입니다.
- 삭제는 `git worktree remove`(`--force` 없음)와 `git branch -d`(`-D` 아님)만 씁니다.
- 폴더가 사라진 `steward/` 고아 worktree는 `git worktree prune` 대상으로 표시하고 `--apply`에서 prune합니다. `git worktree prune`은 저장소 전체에 적용되므로 `steward/`가 아닌 고아가 있으면 prune하지 않습니다.
- 메인 worktree의 HEAD에 머지되지 않은 브랜치는 `git branch -d`가 거부하므로 dry-run에서도 건너뜀으로 표시합니다.
- **ignored 파일(`.gitignore` 대상):** `git worktree remove`가 함께 지우므로, 정리 전에 항목을 나열하고(폴더 전체가 ignored면 폴더 하나로) 세 가지로 나눕니다. 파일 내용은 읽거나 출력하지 않고 이름·크기만 봅니다. `--json`의 `items[].ignored`(`path`, `kind`)와 `wt list --json`의 `ignoredEntries`에도 나옵니다.
  - `disposable`(다시 만들 수 있음): `node_modules`·`.gradle`·`__pycache__`·`.venv`·`.cache`·`.idea`·`bin` 등 의존성·캐시 폴더와 `*.pyc`·`*.class`·`*.o`·`*.test`·`.DS_Store` 등. 설정 `wtCleanDisposable`로 더할 수 있습니다. 그대로 지우고 사유에 나열합니다.
  - `sensitive`(비밀 후보): `.env`·`.env.*`·`*.env`·`*.pem`·`*.key`·`*.p12`·`id_rsa*`·`*credential*`·`*secret*`·`.npmrc`·`.netrc`·`*.tfstate` 등 이름으로 판단합니다(산출물 폴더 안도 이름만 훑음). 복사하지 않고, `--discard-ignored`일 때만 지웁니다.
  - `artifact`(보존이 필요할 수 있음): 그 밖의 모든 것(예: `e2e/reports/`, `build/`, `coverage.out`). 기본으로는 **그 worktree를 건너뛰고** 사유에 항목과 다음 할 일을 적습니다.
  - `--keep-artifacts`: 산출물을 상태 폴더 `artifacts/<slug>/<UTC 시각>/` 아래 같은 상대 경로로 복사(파일 0600·폴더 0700, 이미 있는 폴더는 덮어쓰지 않고 `-2`처럼 새 이름)한 뒤 지웁니다. 심볼릭 링크는 따라가지 않고 링크로 다시 만들고, 비밀 후보는 복사하지 않습니다(비밀 후보가 있으면 `--discard-ignored`도 함께 줘야 지움). 특수 파일(FIFO 등)·읽을 수 없는 항목·한도(5000개, 256 MiB) 초과면 복사하지 않고 건너뜁니다. 복사 중 실패하면 만든 복사본을 지우고 worktree도 지우지 않습니다. 결과의 `kept`(텍스트는 `보존:` 줄)에 복사 위치를 적습니다.
  - `--discard-ignored`: 산출물·비밀 후보를 복사 없이 지웁니다(이전 동작). ignored 목록을 읽지 못한 worktree도 이때만 지웁니다.
  - 권한이 없어 열 수 없는 폴더가 있는 worktree는 옵션과 관계없이 지우지 않고 `cannot open directories <경로>` 사유로 남깁니다. git status는 그런 폴더를 경고만 하고 목록에서 빼므로 안에 무엇이 있는지 확인할 수 없고, `git worktree remove`도 비우지 못해 실패하기 때문입니다. steward가 권한을 대신 바꾸지 않으니 내용을 확인한 뒤 `chmod u+rx`로 그 경로와 상위 폴더의 권한을 되돌리고 다시 실행하세요(폴더가 읽기만 되고 들어갈 수 없으면 git은 그 폴더가 아니라 안의 자식 폴더를 지목합니다).
  - `--apply`는 지우기 직전에 ignored 항목을 다시 보고 같은 기준으로 판단합니다. 판단 뒤 새 산출물이 생겼으면 지우지 않습니다. `--keep-artifacts`는 복사한 뒤에도 한 번 더 보고, 복사하는 동안 항목·파일 수·크기가 바뀌었으면 복사본을 지우고 worktree도 남깁니다. 복사는 남은 한도만큼만 읽어, 판단 뒤 커진 파일이 한도를 넘으면 그 자리에서 멈춥니다.
  - 한계: 비밀 후보는 이름으로만, 그리고 산출물 폴더 안까지만 찾습니다. `node_modules/`처럼 다시 만들 수 있는 폴더 전체가 ignored면 그 안은 훑지 않으므로(비용), 그 안의 `.env` 같은 파일은 폴더와 함께 지워집니다(복사하지는 않음).
  - 미커밋 변경·잠금·완료가 아닌 워커 기록이 있는 worktree는 이 옵션들과 관계없이 건너뛰고 복사도 하지 않습니다.
- squash·rebase 머지는 브랜치 커밋이 기본 브랜치에 없어 항상 미머지로 보입니다(지우지 않는 쪽).


## git (관리 세션의 git 조회)

```sh
steward git status --short
steward git diff --stat
steward git -C ~/work/app-wt/fix-login log --oneline -10
steward git show --stat HEAD
```

워커는 worktree와 공통 git 디렉터리의 설정(`.git/config`, `config.worktree`, `info/attributes`)을 바꿀 수 있습니다. 평범한 `git status`·`git diff`·`git log`도 그 설정에 따라 외부 프로그램을 실행할 수 있습니다. hook은 평범한 조회를 허용하고 위험한 작업만 승인 대상으로 남기므로, 외부 프로그램을 끈 채로 보고 싶을 때 `steward git`을 씁니다.

- **받는 형태:** `steward git [-C <경로>]... <하위 명령> [인자...]`. 하위 명령은 `status`, `diff`, `log`, `show`, `ls-files`, `rev-parse`입니다. 하위 명령 앞에는 `-C`만 받습니다(`-c`, `--git-dir`, `--work-tree`, `--exec-path`, `--no-pager` 등은 사용법 오류).
- **끄는 것:**
  - 명령줄 `-c`(저장소·전역 설정보다 우선): `core.fsmonitor=false`, `core.hooksPath=/dev/null`, `diff.external=`, `log.showSignature=false`, `format.pretty=medium`, `log.diffMerges=separate`(저장소 설정이 `remerge`면 `-m`·`--diff-merges=on`이 merge 드라이버를 실행), `gpg.program=`·`gpg.{openpgp,x509,ssh}.program=`, `status.submoduleSummary=false`, `diff.submodule=short`, `submodule.recurse=false`
  - 이름을 저장소 설정이 정하는 드라이버: 실행 직전에 `git config --get-regexp`로 `filter.<이름>.*`·`diff.<이름>.*`·`merge.<이름>.*`를 읽어 `clean`·`smudge`·`process`·`textconv`·`command`·`driver`를 빈 값으로 덮습니다(빈 프로그램은 git이 실행하지 않거나 오류로 멈춤). 이름에 `=`·줄바꿈이 있으면 덮을 수 없어 실행하지 않습니다.
  - 하위 명령 바로 뒤 옵션: `diff`는 `--no-ext-diff --no-textconv --ignore-submodules=all`, `log`·`show`는 `--no-ext-diff --no-textconv --no-show-signature`, `status`는 `--ignore-submodules=all`
  - 전역 옵션·환경: `--no-pager`, `--no-optional-locks`(인덱스를 쓰지 않아 `post-index-change` 훅도 없음), `GIT_ALLOW_PROTOCOL=`(빈 값, 모든 원격 전송 거부)·`GIT_NO_LAZY_FETCH=1`(부분 클론의 빠진 객체를 원격·`ext::` 명령으로 가져오지 않음). `GIT_DIR`·`GIT_EXTERNAL_DIFF`·`GIT_PAGER`·`GIT_SSH_COMMAND` 등은 뺍니다.
- **거부하는 인자(사용법 오류 2):** 위 옵션을 되돌리는 `--ext-diff`·`--textconv`·`--show-signature`(약어 포함), 서브모듈 안으로 들어가는 `--submodule`·`--ignore-submodules`·`--recurse-submodules`, 파일에 쓰는 `--output`, `status -v`(textconv를 실행하는데 끄는 옵션이 없음. 내용은 `steward git diff`로), 서명 자리표시자(`%G…`)가 든 `--format`·`--pretty`, 기본 이름(`oneline` 등)이 아니고 `%`도 없는 형식(저장소 설정의 `pretty.<이름>` 별칭), `--end-of-options`, 도움말 `--help`·`-h`·`--help-all`(약어 포함. `git help`가 되어 저장소 설정의 `help.format`·`man.<도구>.cmd`를 실행), merge를 다시 해 merge 드라이버를 실행하는 `--remerge-diff`·`--diff-merges=remerge`(`r`). `--diff-merges`는 `--diff-merges=<형식>`으로 쓰고 `off`·`none`·`on`·`m`·`first-parent`·`1`·`separate`·`combined`·`c`·`dense-combined`·`cc`만 받습니다. `--` 뒤는 경로라 검사하지 않습니다.
- **종료 코드:** git의 값을 그대로 돌려줍니다(`diff --exit-code`의 1 등). 사용법 오류는 2, 설정을 읽지 못하는 등 실행 전 오류는 1입니다. stdin은 넘기지 않습니다.
- **git 실행 파일:** PATH의 `git`을 쓰되, 상태 폴더·`worktreeDir`·`allowedWritePaths`·`-C` 대상 아래에 있으면 쓰지 않습니다.
- `steward wt list`·`wt clean`·`steward status`가 worktree 변경 여부를 볼 때 쓰는 `git status`도 같은 방법으로 외부 프로그램을 끄고, 서브모듈은 보지 않습니다(`--ignore-submodules=all`). 서브모듈을 보면 git이 서브모듈마다 자식 `git status`를 띄우고, 그 자식은 서브모듈 자신의 설정에 있는 filter를 실행할 수 있기 때문입니다. 서브모듈 상태는 서브모듈 안에서 git을 실행하지 않고 HEAD와 index의 gitlink(둘의 합집합)와 파일만 읽어 판단합니다: 체크아웃되지 않은(빈) 서브모듈은 넘어가고, 체크아웃된 서브모듈이 있거나 gitlink의 추가·삭제(`git rm --cached` 포함)·변경·충돌이 스테이징돼 있으면 작업 트리가 깨끗한지 확인할 수 없으므로 `wt clean`은 건너뛰고 사유를 남깁니다(`git worktree remove`도 체크아웃된 서브모듈이 있으면 `--force` 없이는 거부합니다). `wt list`는 이런 worktree를 "변경 있음"으로 표시합니다.
- **남은 한계:** 드라이버 이름은 실행 직전에 읽으므로, 읽은 뒤 실행 전에 워커가 새 드라이버를 추가하는 경쟁은 막지 못합니다. 평범한 `git` 조회는 이 래퍼를 거치지 않습니다.

