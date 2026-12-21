# steward

에이전트 작업을 **관리만 하는 비서(Chief of Staff) 세션** 하나로 모아, 요청 접수·스펙 정리·모델 배정·워커 관리·보고 취합을 맡기는 개인용 스킬입니다.

> 상태: 설계 단계입니다. 구현 코드는 아직 없으며, 구현 언어를 정한 뒤 Phase 1을 PR로 진행합니다.

## 무엇을 하나

- 사람은 `steward` 세션 하나에만 요청하고, 실제 코드 작업은 워커 세션이 합니다.
- `steward` 세션은 hook으로 코드·문서 쓰기를 막아, 직접 구현하지 않고 관리와 보고에만 집중합니다.
- 기존 도구를 새로 만들지 않고 그대로 씁니다.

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
| `steward` 세션 | 요청 접수, 복잡한 요청의 의도 확인, 스펙 정리, 난이도·사용량에 따른 CLI 배정, 워커 관리, 보고 취합 |
| 워커 세션 | 작업마다 git worktree로 격리해 구현·테스트·PR 생성. 끝나면 정리 |
| `forge` | 작업 하나의 단계·게이트·작업 상태·증거·vault 게시. `steward`는 forge 명령을 호출만 함 |
| `herdr` | 세션·worktree 현황 보기 |
| Slack 봇 | 밖에서 지시하고 결과를 받는 창구 |
| Obsidian vault | 작업 기록·지식 보관 (`forge vault publish`) |

동시 프로젝트가 3개 이상 돌아갈 때만 리드 계층을 추가합니다.

## 계획

| 단계 | 내용 |
| --- | --- |
| Phase 1 (1~2일) | `steward` 스킬, write 차단 hook, 난이도 × CLI 배정표(`routing.md`), 머지된 worktree 정리 스크립트 |
| Phase 2 (약 1주) | 한도·리셋 기록 기반 Claude·Codex·Gemini 자동 분산과 폴백, 동급 이상 모델 리뷰 게이트 자동화, 완료·승인 필요 시 `herdr`·Slack 알림 |
| Phase 3 (필요할 때) | 멀티 프로젝트 리드 계층, 작업 큐와 GitHub Issues 동기화, 전용 인박스 화면 필요 여부 재판단 |

## 원칙

- 외부 의존성을 추가하지 않습니다.
- 회사 코드·비밀값은 맥 로컬 밖으로 옮기지 않습니다.
- 변경은 PR과 merge commit으로만 반영합니다.
