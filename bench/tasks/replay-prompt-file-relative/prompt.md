`steward worker start <slug> --prompt-file <경로>`가 상대 경로를 현재 작업 폴더 기준으로 풀어, 도움말대로 notes 폴더 아래 경로를 넘기면 실패합니다.

```
$ cd ~/steward
$ steward worker start job --prompt-file job/task.md --dry-run
steward: 지시문 파일을 찾을 수 없습니다(job/task.md): lstat /Users/me/steward/job: no such file or directory
```

절대 경로로만 동작하는데, 관리 세션은 보통 저장소 폴더에서 일하므로 안내를 따르면 매번 실패합니다. 원인은 `internal/worker/start.go`의 `ReadPrompt`가 `filepath.Abs`(cwd 기준)로 푼 뒤 notes 폴더 안인지 검사하는 것입니다.

고쳐 주세요.

- 상대 경로는 notes 폴더 기준으로 풉니다: `<slug>/task.md`와 `notes/<slug>/task.md`(앞의 `notes/` 하나는 뗌) 모두 `<stateDir>/notes/<slug>/task.md`입니다. 절대 경로는 지금처럼 둡니다.
  - 상대 경로는 `/`로도 `~/`로도 시작하지 않는 경로입니다.
  - `~/`로 시작하는 경로는 `ReadPrompt`가 직접 홈 폴더(`HOME`) 기준으로 풉니다. 따옴표로 감싸 셸이 펼치지 않은 `"~/…"`도 받기 위해서입니다. 상대 경로가 아니므로 notes 기준으로 풀지 않습니다.
  - 상대 경로는 먼저 정리(`filepath.Clean`)한 뒤 앞의 `notes/`를 하나만 뗍니다. 그래서 `./notes/job/task.md`, `notes//job/task.md`, `notes/./job/task.md`, `unused/../notes/job/task.md`는 모두 `job/task.md`입니다. `notes/notes/job/task.md`는 notes 아래의 `notes/job/task.md`이고, `notes/../x`는 notes 아래의 `x`입니다.
  - notes 폴더가 심볼릭 링크여도 상대 경로와 실제 절대 경로를 모두 받습니다.
- 풀린 뒤의 검사(notes 밖 거부, 심볼릭 링크 해제, 열기 전후 같은 파일 확인)는 그대로 둡니다. `..`로 notes 밖을 가리키면 거부합니다.
  - notes 폴더 자체(`.`, `notes`, `notes/`, notes 폴더의 절대 경로)도 notes 밖으로 보고 거부합니다.
  - 상대 경로가 notes 밖을 가리키면 파일이 있는지 보기 전에 거부합니다. `../missing`처럼 notes 밖의 없는 파일도 "파일 없음"이 아니라 notes 밖 오류입니다.
  - 오류 종류는 지금처럼 구분합니다: notes 밖은 `ErrPromptOutsideNotes`, 내용 문제(빈 파일, UTF-8 아님 등)는 `ErrBadPrompt`, 파일 없음은 `errors.Is(err, os.ErrNotExist)`가 참입니다. `ReadPrompt(notesDir, path)`의 시그니처와 반환값(지시문, 심볼릭 링크를 푼 실제 경로, 오류)은 바꾸지 않습니다.
- 상대 경로에서 파일이 없거나 notes 밖이면 오류에 실제로 찾은 경로와 "상대 경로는 notes 폴더 기준" 안내를 넣습니다.
  - 형식은 `… (찾은 경로: <경로>; 상대 경로는 notes 폴더 기준)`입니다. `<경로>`는 받은 notes 폴더 경로(심볼릭 링크를 풀지 않은 값)에 정리한 상대 경로를 붙인 절대 경로입니다. 예: `notes/job/missing.md` → `찾은 경로: <stateDir>/notes/job/missing.md`, `../outside.md` → `찾은 경로: <stateDir>/outside.md`.
  - notes 밖 오류에서는 그 경로가 오류 문구에 한 번만 나옵니다(기존 문구가 같은 경로를 이미 넣으면 겹치지 않게 합니다).
  - 절대 경로·`~/` 경로의 오류와, 상대 경로라도 내용 문제(빈 파일, UTF-8 아님) 오류에는 이 안내(`찾은 경로:`)를 붙이지 않습니다.
- 세 가지 형태(절대 경로, `<slug>/task.md`, `notes/<slug>/task.md`)로 같은 파일을 주면 `worker start --dry-run` 출력이 똑같아야 합니다(`지시문:` 줄은 실제 경로).
- 도움말, cos 스킬, README, `steward-open worker`의 같은 옵션 설명도 맞추고, 임의의 cwd에서 세 가지 경로가 같은 파일을 읽는지 테스트를 더해 주세요.
