# cos — 동시 워커 세부 절차

이 파일은 cos 스킬(`SKILL.md`)의 "동시 워커"에서 가리키는 상세 절차다. 여러 워커를 함께 굴리며 세부 현황을 볼 때, `worker stale` 목록을 처리할 때 읽는다. 상한·대기·`--force`·done 거부·알림(비공개 저장소 제외)·`--watch` 금지 규칙은 `SKILL.md` 본문이 기준이다.

## 현황 보기

- 현황은 `steward status`로 한 번에 본다(별도 앱 없음). 세부는 `steward worker list`, `steward wt list`.
- 최근 흐름은 같은 화면의 이벤트(`events.jsonl`)로 확인한다.

## 오래된 워커

`steward worker stale`은 완료됐거나 오래 갱신되지 않은 워커를 보여 줄 뿐 아무것도 종료하지 않는다. 목록에 오른 워커는 사람에게 상태 확인을 요청한다. 완료된 기록은 worktree를 정리한 뒤 `steward worker remove <slug>`로 지운다(`worktree-cleanup.md`).
