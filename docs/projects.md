# project (여러 프로젝트를 관리하는 관리 세션)

관리 세션 하나로 여러 저장소의 작업을 지시하면, 관리 세션을 연 폴더(CWD) 밖의 저장소를 읽거나 관리 문서를 쓸 때 막히는 일이 있습니다. 막는 계층은 둘입니다.

| 계층 | 읽기 | 쓰기 |
| --- | --- | --- |
| steward hook(`pre-tool-use`) | `Read`·`Grep`·`Glob` 등 읽기 도구는 경로와 관계없이 허용 | 메모 폴더(`notes/`)와 `allowedWritePaths` 아래만 허용 |
| CLI(claude) 작업 폴더 | 실행 위치와 `--add-dir` 폴더 밖은 claude가 승인을 묻거나 막음 | 같음 |

steward hook은 읽기를 막지 않으므로, CWD 밖 읽기 실패와 `notes/` 쓰기의 반복 승인은 CLI 작업 폴더 쪽에서 올 가능성이 큽니다. steward 쪽 판정은 테스트로 확인했고, claude의 실제 승인·차단 동작은 확인하지 못해 미검증입니다. 그래서 CWD는 기본 프로젝트와 상대 경로 해석에만 쓰고, 접근 범위는 사용자가 등록한 프로젝트로 정합니다.

```json
{
  "projects": [
    {"id": "app", "path": "~/src/app"},
    {"id": "infra", "path": "~/work/infra", "taskWritePaths": ["docs/generated"]}
  ]
}
```

- **등록:** 사용자가 설정 파일의 `projects`에 적습니다. 관리 세션은 설정 폴더에 쓸 수 없고 등록 명령도 없으므로 스스로 범위를 넓히지 못합니다. `steward repos`의 최근 저장소 목록은 고를 후보일 뿐 등록이 아닙니다. 등록이 없으면 지금까지와 같습니다.
- **관리 세션 열기:** `steward-open [repo]`가 `steward project launch-args --cwd <repo>`의 결과를 `claude --settings <hook 설정> --add-dir <메모 폴더> --add-dir <프로젝트 루트>... --add-dir <allowedWritePaths 폴더>...`로 붙입니다. `allowedWritePaths`는 hook이 이미 쓰기를 허용한 폴더라 함께 더합니다(등록이 하나라도 있을 때만). 실행 위치 아래의 폴더는 이미 작업 폴더라 빼고, 지금 없는 루트·폴더나 만들지 못한 관리 문서 폴더는 경고 한 줄을 남기고 그것만 뺍니다. 설정을 바꾼 뒤에는 관리 세션을 다시 열어야 적용됩니다.
- **읽기:** 등록된 프로젝트는 어디서 연 관리 세션이든 절대 경로로 읽습니다. 사본을 `notes/`로 옮기지 않아도 됩니다. 미등록 경로는 claude가 승인을 묻습니다(승인 범위 밖에서만 승인 요청).
- **관리 문서:** 프로젝트별 산출물은 `notes/_projects/<id>/`(launch-args가 루트가 있는 프로젝트만 만듦)에 둡니다. 워커 slug 폴더(`notes/<slug>/`)와 겹치지 않게 `_projects` 아래에 둡니다. 프로젝트 안의 Git 추적 문서와 구현 코드는 지금처럼 `wt create`로 만든 worktree의 워커가 고칩니다(hook이 관리 세션의 직접 수정을 막음). 프로젝트 안 특정 폴더에 관리 세션이 직접 써야 하면 사용자가 `allowedWritePaths`로 따로 열 수 있지만(위처럼 작업 폴더에도 더해짐), 그 폴더가 git 저장소 작업 트리 안이면 설정을 읽을 때마다 stderr에 경고가 나옵니다(쓰기는 막지 않음). 저장소 안 작업은 워커에 맡기는 것이 원칙입니다([작업 위임 원칙](delegation.md), [쓰기 경로](claude-code-hook.md#쓰기-경로)).
- **넓히지 않는 것:** hook의 쓰기 허용, `allowedWritePaths`·`workerWritableDirs`의 기존 범위(`allowedWritePaths`는 CLI 작업 폴더에 더할 뿐 범위는 그대로)는 바뀌지 않습니다. 워커는 아래 작업 리소스를 요청한 작업에만 더 받습니다. 등록한 루트는 관리 세션 claude의 작업 폴더가 되므로, 그 안의 민감 파일은 claude의 `permissions.deny` 같은 CLI 설정으로 따로 막아야 합니다(steward는 읽기를 막지 않음).
- **상대 경로:** hook과 `project doctor`는 상대 경로를 관리 세션의 실행 위치(입력의 `cwd`) 기준으로 풉니다. 다른 프로젝트의 파일은 절대 경로로 다룹니다.

```sh
steward project list [--json]     # 등록된 프로젝트, 루트가 있는지·git인지, 관리 문서 폴더
steward project doctor --read ~/src/app/docs/spec.md --write ~/.local/state/steward/notes/_projects/app/plan.md
steward project doctor --cwd /abs/dir --read <경로> --json
```

## 워커 작업과 프로젝트

- **프로젝트 묶기:** `steward wt create <slug> --project <id>`는 등록된 프로젝트 루트에 worktree를 만들고 기록에 프로젝트 id를 남깁니다(`--repo`와 함께 쓰지 않음). `--repo`나 실행 위치로 만든 경우에도 저장소 루트가 등록된 루트와 같으면 그 id를 남깁니다. `worker add`는 worktree의 프로젝트를 워커 기록(`project`)으로 옮기고, `worker start --dry-run`이 보여 줍니다. `wt list`·`wt clean`도 `--project`로 저장소를 고를 수 있습니다.
- **작업 리소스:** `steward worker add <slug> --cli <claude|codex> [--read <경로>]... [--write <폴더>]...`로 이 작업에만 worktree 밖 경로를 줍니다. 받는 범위는 사용자가 승인한 곳뿐입니다.
  - 읽기: 등록된 프로젝트 루트 아래의 있는 파일·폴더
  - 쓰기: 등록된 프로젝트의 `taskWritePaths` 아래의 있는 폴더. 이 작업 저장소 안은 받지 않습니다(그 저장소 변경은 worktree에서). 여러 저장소를 고치는 일은 저장소마다 worktree와 워커를 따로 둡니다
  - 공통: 절대 경로나 `~/` 경로(`..` 없음), 심볼릭 링크를 푼 실제 경로로 판단. 이 작업의 worktree 안, 공백·쉼표·괄호·glob 문자(`*?[]{}`)·역슬래시가 든 경로는 거부(claude 규칙에 그대로 들어가 범위를 넓힐 수 있음). `taskWritePaths` 폴더 자체가 링크를 거쳐 다른 곳을 가리키면 그 승인은 쓰지 않음
- **붙이는 방법:** 실행할 때(`worker start`의 headless·terminal 탭, `worker run`) 워커 기록의 리소스를 지금 설정으로 다시 확인해 붙입니다. 어느 기록인지는 slug로 고릅니다(`worker start`가 넘기고, 탭 명령은 `worker run --slug <slug>`). 직접 `worker run`을 `--slug` 없이 부르면 그 worktree의 진행 중 기록이 하나일 때만 붙이고, 여럿이면 붙이지 않고 경고합니다. 쓰기는 `--add-dir`(claude는 명령 끝, codex는 `exec` 뒤), claude 읽기는 `--allowedTools`에 `Read(//<경로>/**)` 규칙으로 더합니다(명령에 `--allowedTools`가 없으면 끝에 붙임). codex는 샌드박스가 읽기를 막지 않는 것으로 보고 읽기를 따로 열지 않습니다(claude 규칙·codex 읽기 모두 실제 CLI로는 미검증). 기록의 CLI와 실행 CLI가 다르면 붙이지 않습니다. cursor·agy는 범위를 좁혀 여는 방법을 확인하지 못해 받지 않습니다.
- **승인을 거두면:** 설정에서 등록이나 `taskWritePaths`를 빼면 다음 실행부터 그 리소스를 붙이지 않고 경고 한 줄을 남깁니다(넓히는 쪽으로 실패하지 않음). 작업 리소스는 전역 설정(`workerWritableDirs`)으로 올리지 않습니다.

아래 예시의 `--write`는 위 설정처럼 `infra`에 `taskWritePaths`로 `docs/generated`를 승인하고, 그 폴더(`~/work/infra/docs/generated`)가 이미 있어야 받습니다. 승인이 없거나 폴더가 없으면 `worker add`가 거부합니다.

```sh
steward wt create report-sync --project app
steward worker add report-sync --cli claude --read ~/work/infra/docs --write ~/work/infra/docs/generated
steward worker start report-sync --prompt-file report-sync/task.md --dry-run   # 프로젝트·작업 리소스 줄 확인
```

## project doctor

`project doctor`는 아무것도 만들거나 고치지 않습니다. `--read`·`--write`로 준 경로마다(준 순서대로) 결과를 하나로 나눕니다. `--read=~/x`, `--cwd=~/x`처럼 셸이 풀지 않은 `~/`도 홈 기준으로 풉니다(`~user`는 받지 않음).

| 결과(`outcome`) | 뜻 |
| --- | --- |
| `ok` | steward hook이 허용하고 CLI 작업 폴더 안 |
| `steward_policy` | steward hook이 막음(프로젝트 안 직접 수정, 쓰기 허용 폴더 밖, `.git` 경로) |
| `cli_access` | hook은 허용하지만 CLI 작업 폴더 밖(미등록 경로이거나 등록 뒤 관리 세션을 다시 열지 않음) |
| `path_error` | 읽을 파일이 없음·읽기 권한 없음, 쓰기 대상이 폴더이거나 상위가 파일·쓰기 권한 없음, `..`·`~user` 경로, 상대 경로인데 실행 위치를 모름 |

- CLI 칸(`cli`, `workDirs`)은 지금 설정으로 `steward-open`이 연 관리 세션을 가정한 추정입니다. 실행 중인 세션의 실제 작업 폴더와 claude의 동작은 확인하지 않으며, `--json`의 `cliVerified`는 늘 `false`입니다.
- 등록된 루트가 없거나 폴더가 아니면 막는 항목입니다. 루트에 `.git`이 없으면 경고만 합니다. 막는 항목이 하나라도 있으면 종료 코드 5입니다.
- `scope`는 경로가 속한 곳(`project:<id>`, `notes`, `allowedWritePaths`, `cwd`, 빈 값=미등록)입니다. 권한은 doctor를 실행한 사용자 기준(access(2))입니다. 심볼릭 링크는 푼 실제 경로로 판단하므로 프로젝트 안의 링크가 밖을 가리키면 미등록입니다.
