# 작업 유형 × CLI 배정표

`steward` 세션이 워커를 띄울 때 어떤 CLI·모델을 쓸지 정하는 기준입니다.
Phase 1은 아래 표대로 **정적으로** 추천합니다. 사용량·한도에 따른 자동 분산은 Phase 2에서 다룹니다.

## 배정표

표는 `steward route --table --markdown` 출력과 같아야 합니다(`internal/route` 테스트가 확인합니다).
배정을 바꿀 때는 `internal/route/route.go`를 고친 뒤 아래 표를 그 출력으로 바꿉니다.

<!-- route-table:begin -->
| 작업 (`--task`) | 설명 | 조건 | 기본 CLI | 기본 모델 | 폴백 순서 |
| --- | --- | --- | --- | --- | --- |
| `fix` 단순 수정 | 작은 버그 수정·설정 변경 | - | `codex` | `gpt-6-sol` | `claude` (`claude-opus-5-5`) |
| `impl` 구현 | 기능 구현·리팩토링 | - | `claude` | `claude-opus-5-5` | `codex` (`gpt-6-sol`) |
| `review` 리뷰 | 구현과 다른 계열의 동급 이상 모델 | 구현 claude 또는 미지정 | `codex` | `gpt-6-sol` | `agy` (`agy-run`) |
| `review` 리뷰 | 구현과 다른 계열의 동급 이상 모델 | 구현 codex (`--impl codex`) | `claude` | `claude-opus-5-5` | `agy` (`agy-run`) |
| `review` 리뷰 | 구현과 다른 계열의 동급 이상 모델 | 구현 agy (`--impl agy`) | `claude` | `claude-opus-5-5` | `codex` (`gpt-6-sol`) |
| `read` 대용량 읽기·조사 | 큰 코드베이스·문서 읽기와 조사 | - | `agy` | `agy-run` | `claude` (`claude-opus-5-5`) → `codex` (`gpt-6-sol`) |
<!-- route-table:end -->

## 원칙

- **리뷰는 구현과 다른 계열**에 맡깁니다. 구현이 폴백(Codex)으로 끝났다면 `steward route --task review --impl codex`로 물어봅니다. `--impl`은 `review`에서만 쓰며, 다른 작업에 주면 사용법 오류(종료 코드 2)입니다.
- 모델 기본값은 현재 설정(`claude-opus-5-5`, `gpt-6-sol`)을 따릅니다. 상위 티어 모델은 sangwon이 요청할 때만 씁니다.
- 기본 CLI가 한도에 걸렸거나 실패하면 폴백 순서대로 바꿉니다. Phase 1에서는 사람이(또는 `steward` 세션이) 직접 고릅니다.

## 사용 예

```sh
steward route --task impl
steward route --task review --impl codex --json
steward route --table
```
