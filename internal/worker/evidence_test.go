package worker

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worktree"
)

func TestCheckEvidence(t *testing.T) {
	code := worktree.FileChange{Path: "internal/app/app.go", Additions: 10, Deletions: 2}
	test := worktree.FileChange{Path: "internal/app/app_test.go", Additions: 5}
	doc := worktree.FileChange{Path: "README.md", Additions: 1, Deletions: 1}
	cases := []struct {
		name     string
		in       EvidenceInput
		findings []string
		recorded bool
		mismatch bool
	}{
		{"코드·테스트 변경, 검증 기록 있음 → 확인됨",
			EvidenceInput{Result: ResultDone, Evidence: "go test ./... ok", Changes: []worktree.FileChange{code, test}, RecordedCommands: []string{"go test"}},
			nil, true, false},
		{"기록의 명령이 근거의 명령과 다름 → 확인 못 함",
			EvidenceInput{Result: ResultDone, Evidence: "go test ./... ok", Changes: []worktree.FileChange{code, test}, RecordedCommands: []string{"make test"}},
			[]string{FindingEvidenceUnrecorded}, false, false},
		{"명령 없는 검증 개입 기록은 어떤 명령도 확인하지 않음",
			EvidenceInput{Result: ResultDone, Evidence: "go test ./... ok", Changes: []worktree.FileChange{code, test}, UnspecifiedRecord: true},
			[]string{FindingEvidenceUnrecorded}, false, false},
		{"근거의 검증이 기록에 없음 → 확인 못 함(불일치 아님)",
			EvidenceInput{Result: ResultDone, Evidence: "go test ./... ok", Changes: []worktree.FileChange{code, test}},
			[]string{FindingEvidenceUnrecorded}, false, false},
		{"코드 변경만 있고 테스트 변경 없음",
			EvidenceInput{Result: ResultDone, Evidence: "수동 확인", Changes: []worktree.FileChange{code, doc}},
			[]string{FindingNoTestChanges}, false, true},
		{"문서만 바꿈 → 테스트 변경을 요구하지 않음",
			EvidenceInput{Result: ResultPartial, Evidence: "링크 확인", Changes: []worktree.FileChange{doc}},
			nil, false, false},
		{"완료 보고지만 변경 없음",
			EvidenceInput{Result: ResultDone, Evidence: "확인함"},
			[]string{FindingDoneWithoutChanges}, false, true},
		{"부분 완료·변경 없음은 변경 없음 항목 아님",
			EvidenceInput{Result: ResultPartial, Evidence: "조사만 함"},
			nil, false, false},
		{"근거 비어 있음",
			EvidenceInput{Result: ResultDone, Evidence: " ", Changes: []worktree.FileChange{code, test}},
			[]string{FindingNoEvidence}, false, true},
		{"변경을 읽지 못함 → 확인 못 함",
			EvidenceInput{Result: ResultDone, Evidence: "make test 통과", ChangesErr: errors.New("worktree 없음")},
			[]string{FindingChangesUnknown, FindingEvidenceUnrecorded}, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := CheckEvidence(c.in)
			if !reflect.DeepEqual(got.Findings, c.findings) {
				t.Fatalf("findings = %v, want %v", got.Findings, c.findings)
			}
			if got.CommandsRecorded != c.recorded {
				t.Fatalf("commandsRecorded = %v", got.CommandsRecorded)
			}
			if EvidenceMismatch(got) != c.mismatch {
				t.Fatalf("mismatch = %v, want %v", EvidenceMismatch(got), c.mismatch)
			}
		})
	}

	got := CheckEvidence(EvidenceInput{Result: ResultDone, Evidence: "go test ok", Changes: []worktree.FileChange{code, test, doc, {Path: "logo.png", Binary: true}}})
	want := &state.EvidenceCheck{ChangesKnown: true, ChangedFiles: 4, TestFilesChanged: 1, Additions: 16, Deletions: 3,
		Commands: []string{"go test"}, Findings: []string{FindingEvidenceUnrecorded}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("통계 = %+v, want %+v", got, want)
	}
	// 근거의 명령 중 일부만 기록에 있으면 그 명령만 확인됨으로 남긴다.
	got = CheckEvidence(EvidenceInput{Result: ResultDone, Evidence: "go test ./... ok, make e2e ok", Changes: []worktree.FileChange{code, test},
		RecordedCommands: []string{"go vet", "go test"}, UnspecifiedRecord: true})
	if strings.Join(got.CommandsConfirmed, ",") != "go test" || got.CommandsRecorded || !got.VerificationUnspecified ||
		strings.Join(got.Findings, ",") != FindingEvidenceUnrecorded || strings.Join(ConfirmedCommands(got), ",") != "go test" {
		t.Fatalf("일부 확인 = %+v", got)
	}
	// 명령별 확인 전 기록(CommandsRecorded만 있음)은 모든 명령을 확인한 것으로 읽는다.
	if got := ConfirmedCommands(&state.EvidenceCheck{Commands: []string{"go test", "go vet"}, CommandsRecorded: true}); strings.Join(got, ",") != "go test,go vet" {
		t.Fatalf("이전 기록 = %v", got)
	}
	if ConfirmedCommands(nil) != nil || ConfirmedCommands(&state.EvidenceCheck{Commands: []string{"go test"}}) != nil {
		t.Fatal("확인 안 된 기록은 비어야 함")
	}
	if EvidenceMismatch(nil) {
		t.Fatal("대조 결과가 없으면 불일치가 아님")
	}
}

func TestVerificationCommands(t *testing.T) {
	cases := map[string]string{
		"go test ./... ok, go vet clean":          "go test,go vet",
		"Ran `make test` and make e2e":            "make test,make e2e",
		"pytest -q 통과; npm run test; yarn lint":   "pytest,npm test,yarn lint",
		"./gradlew clean test, mvn -q verify":     "mvn verify,gradle test",
		"cargo test && dotnet test":               "cargo test,dotnet test",
		"GO TEST 대문자":                             "go test",
		"수동으로 화면 확인":                              "",
		"made tests for the testing module":       "",
		"go test ./a; go test ./b (two packages)": "go test",
	}
	for in, want := range cases {
		if got := strings.Join(VerificationCommands(in), ","); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestIsTestPath(t *testing.T) {
	tests := []string{
		"a/b_test.go", "test_api.py", "pkg/api_test.py", "src/App.test.tsx", "src/app.spec.js",
		"src/test/java/FooTest.java", "FooTests.cs", "FooIT.java", "spec/models/user_spec.rb",
		"e2e/run.sh", "internal/x/testdata/in.json", "__tests__/a.js", "WidgetSpec.scala",
	}
	for _, p := range tests {
		if !IsTestPath(p) {
			t.Errorf("%q는 테스트 파일이어야 함", p)
		}
	}
	notTests := []string{"main.go", "contest.go", "latest.py", "Test.java", "testing/helper.go", "attest/x.go", "README.md"}
	for _, p := range notTests {
		if IsTestPath(p) {
			t.Errorf("%q는 테스트 파일이 아니어야 함", p)
		}
	}
	for p, want := range map[string]bool{"main.go": true, "a_test.go": false, "README.md": false, "go.mod": false, "web/App.tsx": true} {
		if IsCodePath(p) != want {
			t.Errorf("IsCodePath(%q) = %v", p, !want)
		}
	}
}

func TestShouldCheckEvidence(t *testing.T) {
	for r, want := range map[string]bool{ResultDone: true, ResultPartial: true, ResultBlocked: false,
		ResultMissing: false, ResultInvalid: false, ResultUnchecked: false, "": false} {
		if ShouldCheckEvidence(r) != want {
			t.Errorf("%q: %v", r, !want)
		}
	}
}
