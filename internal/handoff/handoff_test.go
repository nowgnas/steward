package handoff

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

var now = time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC) // 12:00 KST

func kinds(r Report) map[string][]string {
	out := map[string][]string{}
	for _, f := range r.Findings {
		out[f.Kind] = append(out[f.Kind], f.Item)
	}
	return out
}

// 이슈 #58의 사례: 단위 테스트만 하기로 바뀌었는데 STG DB 접속정보 요청·VDI 검증 계획이 남아 있음.
const skinMigration = `# 관리 세션 인계 (갱신: 2026-12-23 11:30 KST, 작성: 1a2b3c4d)
## 진행 중 요청
- [R1] skin-migration 검증 — slug: skin-migration, 저장소: shop, 상태: 워커 진행, 다음: VDI에서 STG 검증, 근거: D1
## 결정 사항
- [D1] STG DB로 통합 검증 — 이유: 실제 데이터 확인 (2026-12-20)
- [D2] 단위 테스트만 수행 — 이유: STG 접근 불가 (2026-12-22) 대체: D1
## 사용자에게 물을 것 / 승인 대기
- [Q1] STG DB 접속정보 요청 (요청일 2026-12-20) 근거: D1
## 미검증
- STG 스키마 차이 — 근거: D2
## 새 세션의 첫 할 일
- R1 계속
`

func TestCheckSupersededDecision(t *testing.T) {
	workers := []state.Worker{{Slug: "skin-migration", Status: "running"}}
	r := Check(skinMigration, now, workers, nil)
	k := kinds(r)
	if strings.Join(k[KindSupersededRef], ",") != "R1,Q1" {
		t.Fatalf("대체된 결정 참조 = %v (%+v)", k, r.Findings)
	}
	if r.Conflicts() != 2 || r.Writer != "1a2b3c4d" || r.UpdatedAt == nil {
		t.Fatalf("report = %+v", r)
	}
	for _, f := range r.Findings {
		if strings.Contains(f.Message, "STG") || strings.Contains(f.Message, "VDI") {
			t.Fatalf("메모 본문을 출력하면 안 됨: %q", f.Message)
		}
	}

	// 최신 결정으로 고치면 충돌이 없다.
	fixed := strings.NewReplacer("다음: VDI에서 STG 검증, 근거: D1", "다음: 단위 테스트 실행, 근거: D2",
		"- [Q1] STG DB 접속정보 요청 (요청일 2026-12-20) 근거: D1\n", "").Replace(skinMigration)
	if r := Check(fixed, now, workers, nil); r.Conflicts() != 0 || len(r.Findings) != 0 {
		t.Fatalf("고친 뒤 = %+v", r.Findings)
	}
}

// 범위 축소·보류·재개: 보류(D2)가 재개(D3)로 대체되면 D3을 따르는 요청은 괜찮고, 보류를 따르는 할 일은 충돌이다.
func TestCheckPauseResumeChain(t *testing.T) {
	text := `# 관리 세션 인계 (갱신: 2026-12-23 11:00 KST)
## 진행 중 요청
- [R1] 결제 리팩터 — slug: pay, 상태: 워커 진행, 다음: API만 바꾸기, 근거: D3
## 결정 사항
- [D1] 결제 전체 리팩터 (2026-12-18)
- [D2] 보류 — 이유: 릴리스 동결 (2026-12-19) 대체: D1
- [D3] 재개하되 API만(범위 축소) — 이유: 동결 해제 (2026-12-22) 대체: D2
## 새 세션의 첫 할 일
- 보류 유지 확인(근거: D2)
- 전체 범위 검증 (근거: D1)
`
	r := Check(text, now, []state.Worker{{Slug: "pay", Status: "running"}}, nil)
	k := kinds(r)
	if strings.Join(k[KindSupersededRef], ",") != "line 9,line 10" || len(k) != 1 {
		t.Fatalf("findings = %+v", r.Findings)
	}
	if !strings.Contains(r.Findings[1].Message, "D1, which D3 replaced") {
		t.Fatalf("대체 사슬의 최신 결정을 가리켜야 함: %q", r.Findings[1].Message)
	}
}

func TestCheckWarnings(t *testing.T) {
	text := `# 관리 세션 인계 (갱신: 2026-12-21 09:00 KST)
## 진행 중 요청
- [R1] a — slug: gone, 다음: x
- [R2] b — slug: shipped, 다음: y
- [R3] c — slug: dup, 다음: z
- [R3] d — slug: dup, 다음: w, 근거: D9
## 결정 사항
- [D1] 새 방식 (2026-12-22) 대체: D0
## 사용자에게 물을 것 / 승인 대기
- [Q1] 배포 승인 (요청일 2026-12-10)
- [Q2] 문서 위치 (요청일 2026-12-21)
`
	workers := []state.Worker{{Slug: "shipped", Status: "done"}, {Slug: "dup", Status: "running"}}
	r := Check(text, now, workers, nil)
	k := kinds(r)
	want := map[string]string{
		KindStale:            "",
		KindMissingWorker:    "R1",
		KindDoneWorker:       "R2",
		KindDuplicateSlug:    "R3",
		KindDuplicateID:      "R3",
		KindUnknownDecision:  "R3",
		KindSupersedeMissing: "D1",
		KindOldQuestion:      "Q1",
	}
	for kind, item := range want {
		if strings.Join(k[kind], ",") != item {
			t.Errorf("%s = %v, want %q", kind, k[kind], item)
		}
	}
	if len(k) != len(want) || r.Conflicts() != 1 {
		t.Fatalf("findings = %+v", r.Findings)
	}
}

// 예전 형식(번호 없음)은 오류 없이 읽고, 머리글이 없으면 알린다.
func TestCheckLegacyFormat(t *testing.T) {
	legacy := `# 관리 세션 인계 (갱신: 2026-12-23 10:00 KST)
## 진행 중 요청
- 로그인 수정 — slug: fix-login, 저장소: app, 상태: 리뷰, 다음: 리뷰 결과 확인
## 결정 사항
- codex로 리뷰 — 이유: 계열 분리 (2026-12-22)
`
	if r := Check(legacy, now, []state.Worker{{Slug: "fix-login", Status: "review"}}, nil); len(r.Findings) != 0 {
		t.Fatalf("예전 형식 = %+v", r.Findings)
	}
	if r := Check("메모\n- 할 일\n", now, nil, nil); len(r.Findings) != 1 || r.Findings[0].Kind != KindNoHeader {
		t.Fatalf("머리글 없음 = %+v", r.Findings)
	}
}

func TestCheckMultipleWriters(t *testing.T) {
	text := "# 관리 세션 인계 (갱신: 2026-12-23 11:50 KST)\n"
	managers := []state.Session{
		{ID: "aaaaaaaa-1111", Role: "manager", LastSeen: now.Add(-5 * time.Minute)},
		{ID: "bbbbbbbb-2222", Role: "manager", LastSeen: now.Add(-10 * time.Minute)},
		{ID: "cccccccc-3333", Role: "manager", LastSeen: now.Add(-2 * time.Hour)},
	}
	r := Check(text, now, nil, managers)
	if len(r.Findings) != 1 || r.Findings[0].Kind != KindMultipleWriters || !strings.Contains(r.Findings[0].Message, "aaaaaaaa, bbbbbbbb") {
		t.Fatalf("findings = %+v", r.Findings)
	}
	if r := Check(text, now, nil, managers[:1]); len(r.Findings) != 0 {
		t.Fatalf("관리 세션 하나 = %+v", r.Findings)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	r, err := Load(dir, now, nil, nil)
	if err != nil || r.Exists || len(r.Findings) != 0 {
		t.Fatalf("없는 메모 = %+v %v", r, err)
	}
	p := Path(dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(skinMigration), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err = Load(dir, now, nil, nil)
	if err != nil || !r.Exists || r.Conflicts() != 2 || r.Path != p {
		t.Fatalf("메모 = %+v %v", r, err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), p); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, now, nil, nil); err == nil {
		t.Fatal("심볼릭 링크 메모는 읽지 않아야 함")
	}
}

// 근거:에 적은 결정만 따르는 결정으로 본다. 본문에서 이전 결정을 언급하거나 D로 시작하는 다른 표기가 있어도 지적하지 않는다.
func TestCheckOnlyBasisCounts(t *testing.T) {
	text := `# 관리 세션 인계 (갱신: 2026-12-23 11:00 KST)
## 진행 중 요청
- [R1] D1 대신 D2로 진행 — slug: mig, 다음: 단위 테스트, 근거: D2
- [R2] D3 등급 모델로 리뷰 — slug: rev, 다음: 리뷰
## 결정 사항
- [D1] STG 검증 (2026-12-20)
- [D2] 단위 테스트만 (2026-12-22) 대체: D1
## 사용자에게 물을 것 / 승인 대기
- [Q1] 2026-11-01 배포분도 포함할지 (요청일 2026-12-22)
`
	r := Check(text, now, []state.Worker{{Slug: "mig", Status: "running"}, {Slug: "rev", Status: "running"}}, nil)
	if len(r.Findings) != 0 {
		t.Fatalf("findings = %+v", r.Findings)
	}
}

func TestCheckUnreadableLine(t *testing.T) {
	text := "# 관리 세션 인계 (갱신: 2026-12-23 11:00 KST)\n## 진행 중 요청\n- [R1] a — slug: x\n- " + strings.Repeat("x", 2<<20) + "\n- [R2] b, 근거: D9\n"
	r := Check(text, now, nil, nil)
	k := kinds(r)
	if len(k[KindUnreadable]) != 1 || len(k[KindUnknownDecision]) != 0 || !strings.Contains(r.Findings[0].Message, "after line 3") {
		t.Fatalf("findings = %+v", r.Findings)
	}
}

func TestCheckWriterInactive(t *testing.T) {
	text := "# 관리 세션 인계 (갱신: 2026-12-23 11:50 KST, 작성: aaaaaaaa)\n"
	active := []state.Session{{ID: "bbbbbbbb-2222", Role: "manager", LastSeen: now.Add(-time.Minute)}}
	r := Check(text, now, nil, active)
	if len(r.Findings) != 1 || r.Findings[0].Kind != KindWriterInactive || !strings.Contains(r.Findings[0].Message, "aaaaaaaa") {
		t.Fatalf("findings = %+v", r.Findings)
	}
	active = append(active, state.Session{ID: "aaaaaaaa-1111", Role: "manager", LastSeen: now.Add(-50 * time.Minute)})
	if r := Check(text, now, nil, active); len(r.Findings) != 1 || r.Findings[0].Kind != KindWriterInactive {
		t.Fatalf("30분 넘게 활동 없는 작성자 = %+v", r.Findings)
	}
	if r := Check(text, now, nil, []state.Session{{ID: "aaaaaaaa-1111", Role: "manager", LastSeen: now}}); len(r.Findings) != 0 {
		t.Fatalf("작성자가 활동 중 = %+v", r.Findings)
	}
	if r := Check(text, now, nil, nil); len(r.Findings) != 0 {
		t.Fatalf("세션 기록 없음 = %+v", r.Findings)
	}
}
