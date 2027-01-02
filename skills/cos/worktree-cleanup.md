# cos — worktree 정리 절차

이 파일은 cos 스킬(`SKILL.md`)의 7단계(보고)와 "동시 워커"에서 가리키는 상세 절차다. 머지된 worktree나 커밋 없이 끝난 작업의 worktree를 정리할 때, 완료된 워커 기록을 지울 때 읽는다. 정리 전에 위험도(`steward review risk <slug>`)와 사용량 비교용 세션 기록 경로를 챙기는 것, 스스로 `--discard-ignored`를 고르지 않는 것은 `SKILL.md` 본문이 기준이다.

## 머지된 worktree

머지된 worktree는 `steward wt clean`(dry-run)으로 확인한 뒤 `--apply`로 정리한다. ignored 산출물(보고서·로그 등)이나 비밀 후보 때문에 건너뛰면 보존할지 사용자에게 묻고, 보존이면 `--keep-artifacts`, 사용자가 버려도 된다고 하면 `--discard-ignored`를 붙인다.

## 커밋 없이 끝나는 작업

커밋 없이 끝나는 작업(리포트·조사만 하는 작업)은 산출물을 `notes/`로 옮기고 워커를 완료로 바꾼 뒤 `steward wt clean --include-fresh`로 확인하고 `--apply`로 정리한다.

## 워커 기록 정리

완료된 기록은 worktree를 정리한 뒤 `steward worker remove <slug>`로 지운다. 오래된 워커 점검(`worker stale`)은 `concurrent-workers.md`를 본다.
