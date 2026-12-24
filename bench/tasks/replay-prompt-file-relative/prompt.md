`steward worker start <slug> --prompt-file <경로>`가 상대 경로를 현재 작업 폴더 기준으로 풀어, 도움말대로 notes 폴더 아래 경로를 넘기면 실패합니다.

```
$ cd ~/steward
$ steward worker start job --prompt-file job/task.md --dry-run
steward: 지시문 파일을 찾을 수 없습니다(job/task.md): lstat /Users/me/steward/job: no such file or directory
```

절대 경로로만 동작하는데, 관리 세션은 보통 저장소 폴더에서 일하므로 안내를 따르면 매번 실패합니다. 원인은 `internal/worker/start.go`의 `ReadPrompt`가 `filepath.Abs`(cwd 기준)로 푼 뒤 notes 폴더 안인지 검사하는 것입니다.

고쳐 주세요.

- 상대 경로는 notes 폴더 기준으로 풉니다: `<slug>/task.md`와 `notes/<slug>/task.md`(앞의 `notes/` 하나는 뗌) 모두 `<stateDir>/notes/<slug>/task.md`입니다. 절대 경로와 `~` 경로는 지금처럼 둡니다.
- 풀린 뒤의 검사(notes 밖 거부, 심볼릭 링크 해제, 열기 전후 같은 파일 확인)는 그대로 둡니다. `..`로 notes 밖을 가리키면 거부합니다.
- 상대 경로에서 파일이 없거나 notes 밖이면 오류에 실제로 찾은 경로와 "상대 경로는 notes 폴더 기준" 안내를 넣습니다.
- 도움말, cos 스킬, README, `steward-open worker`의 같은 옵션 설명도 맞추고, 임의의 cwd에서 세 가지 경로가 같은 파일을 읽는지 테스트를 더해 주세요.
