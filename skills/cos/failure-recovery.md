# cos — 실패 복구 절차

이 파일은 cos 스킬(`SKILL.md`)의 4단계(CLI 선택)·"실패할 때"에서 가리키는 상세 절차다. CLI가 한도·모델 오류로 막혔을 때, Cursor 워커로 돌릴 때, `wt create`가 기준 뒤처짐을 경고할 때 읽는다. route 종료 코드 3(모두 쿨다운), 모델을 바꾸는 범위(상위 티어 금지), Cursor `auto` 금지, 결과 `missing`·`invalid` 처리, 워커 무응답, 같은 이유로 2번 실패하면 "막힘", hook 우회 금지는 `SKILL.md` 본문이 기준이다.

## CLI 한도·모델 오류

- 헤드리스 워커는 `steward worker start`(내부적으로 `worker run` 경로)로 띄우면 한도 오류를 자동으로 기록한다(5단계).
- 대화형 워커가 한도 오류(사용량 한도·429 등)로 멈추면 `steward route report --cli <cli> --status limited [--reset <RFC3339>]`로 기록하고, 한도가 풀린 것을 확인하면 `--status ok`로 해제한다.
- "모델 오류: 지정한 모델을 이 계정에서 쓸 수 없습니다"는 한도가 아니다(쿨다운 기록 없음). route 폴백 안의 다른 모델로 `steward worker update <slug> --model <다른 모델>`로 바꾼 뒤 다시 띄운다.

## Cursor 워커

추천 CLI가 모두 쿨다운이거나, 사람이 특정 모델(예: Gemini·Grok·GPT 최신)을 원하면 `--cli cursor --model <cursor-agent --list-models의 id>`로 기록한다. 모델을 비우면 `claude-opus-5-5-high`다. 리뷰 계열은 CLI가 아니라 모델로 정해지므로 `review record`·`review check`에 Cursor 모델 id를 그대로 넘긴다(`-high`·`-fast` 같은 접미사는 자동으로 무시된다).

## worktree 기준이 뒤처졌을 때

`steward wt create`가 "기준이 origin보다 뒤처짐" 경고를 내면 사람에게 알리고, 최신 기준이 필요한 작업이면 기본 브랜치 갱신을 요청한다.
