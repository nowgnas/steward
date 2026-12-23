package review

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseMarkdown(t *testing.T) {
	in := `## 검토 의견 (Claude)

**판단:** 머지 가능.

### 꼭 고칠 것
1. **경계 검사 누락.** notes가 링크면
   저장소 전체가 쓰기 루트가 됩니다.
2. 잠금 순서

### 개선할 것:
- 이름 정리
* 테스트 추가

설명 문단입니다.

### 참고
- 이건 무시
`
	f, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.MustFix) != 2 || f.MustFix[0] != "**경계 검사 누락.** notes가 링크면\n저장소 전체가 쓰기 루트가 됩니다." {
		t.Fatalf("꼭 고칠 것 = %q", f.MustFix)
	}
	if len(f.Improve) != 3 || f.Improve[2] != "설명 문단입니다." {
		t.Fatalf("개선할 것 = %q", f.Improve)
	}
}

func TestParseNoneAndJSON(t *testing.T) {
	f, err := Parse([]byte("## 꼭 고칠 것\n- 없음\n\n## 개선할 것\n- 없음.\n"))
	if err != nil || len(f.MustFix) != 0 || len(f.Improve) != 0 {
		t.Fatalf("없음은 빈 묶음: %+v %v", f, err)
	}
	f, err = Parse([]byte(` {"mustFix": ["a", " "], "improve": []}`))
	if err != nil || len(f.MustFix) != 1 || len(f.Improve) != 0 {
		t.Fatalf("JSON: %+v %v", f, err)
	}
	if _, err := Parse([]byte(`{"mustFix": [], "other": 1}`)); err == nil {
		t.Fatal("모르는 JSON 키는 오류")
	}
	if _, err := Parse([]byte("# 리뷰\n- 아무거나\n")); !errors.Is(err, ErrNoSections) {
		t.Fatalf("표제어 없음: %v", err)
	}
}

func TestMarkdownOutput(t *testing.T) {
	got := Markdown(Findings{MustFix: []string{"첫째\n둘째 줄", "셋째"}})
	want := "## 꼭 고칠 것\n\n1. 첫째\n   둘째 줄\n2. 셋째\n\n## 개선할 것\n\n- 없음\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	// 출력을 다시 읽으면 같은 결과(멱등).
	f, err := Parse([]byte(got))
	if err != nil || Markdown(f) != got {
		t.Fatalf("다시 정리하면 같아야 함: %+v %v", f, err)
	}
}

func TestParseCodeBlockKeepsSection(t *testing.T) {
	in := "## 꼭 고칠 것\n" +
		"1. 설정 예시가 틀렸습니다.\n" +
		"   ```sh\n" +
		"   # 주석은 표제어가 아님\n" +
		"   - 목록도 아님\n" +
		"\n" +
		"   steward route\n" +
		"   ```\n" +
		"2. 두 번째 지적\n" +
		"## 개선할 것\n" +
		"- 없음\n"
	f, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.MustFix) != 2 || f.MustFix[1] != "두 번째 지적" {
		t.Fatalf("코드 블록 뒤 항목이 빠지면 안 됨: %q", f.MustFix)
	}
	want := "설정 예시가 틀렸습니다.\n```sh\n# 주석은 표제어가 아님\n- 목록도 아님\n\nsteward route\n```"
	if f.MustFix[0] != want {
		t.Fatalf("코드 블록 내용 = %q", f.MustFix[0])
	}
	out := Markdown(f)
	if g, err := Parse([]byte(out)); err != nil || Markdown(g) != out {
		t.Fatalf("다시 정리하면 같아야 함:\n%s", out)
	}
}

func TestParseAcceptsOwnJSONOutput(t *testing.T) {
	f, err := Parse([]byte(`{"version":1,"mustFix":["a"],"improve":[]}`))
	if err != nil || len(f.MustFix) != 1 {
		t.Fatalf("version 포함 JSON: %+v %v", f, err)
	}
	if _, err := Parse([]byte(`{"version":2,"mustFix":[],"improve":[]}`)); err == nil {
		t.Fatal("모르는 version은 오류")
	}
}

// review format --slug --json 출력의 risk·riskError는 버리고 읽되, 그 밖의 모르는 필드는 계속 거부한다.
func TestParseIgnoresRiskFieldsOnly(t *testing.T) {
	for _, in := range []string{
		`{"version":1,"mustFix":["a"],"improve":["b"],"risk":{"level":"high","score":5,"reasons":[]}}`,
		`{"version":1,"mustFix":["a"],"improve":["b"],"riskError":"x의 worktree 기록이 없습니다"}`,
	} {
		f, err := Parse([]byte(in))
		if err != nil || !slices.Equal(f.MustFix, []string{"a"}) || !slices.Equal(f.Improve, []string{"b"}) {
			t.Fatalf("%s: %+v %v", in, f, err)
		}
	}
	if _, err := Parse([]byte(`{"mustFix":[],"improve":[],"riskLevel":"high"}`)); err == nil {
		t.Fatal("risk·riskError 외 모르는 필드는 오류여야 함")
	}
}

func TestParseNestedListStaysInItem(t *testing.T) {
	in := "## 꼭 고칠 것\n- 문제 설명\n  - 재현 조건\n  - 기대 결과\n- 다음 지적\n## 개선할 것\n"
	f, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.MustFix) != 2 || f.MustFix[0] != "문제 설명\n- 재현 조건\n- 기대 결과" {
		t.Fatalf("하위 목록은 부모 항목에: %q", f.MustFix)
	}
	// JSON → Markdown → 다시 읽기에서 항목 수가 그대로여야 한다.
	j, _ := Parse([]byte(`{"mustFix":["문제 설명\n- 재현 조건"],"improve":[]}`))
	out := Markdown(j)
	g, err := Parse([]byte(out))
	if err != nil || len(g.MustFix) != 1 || Markdown(g) != out {
		t.Fatalf("다시 읽으면 같아야 함: %q\n%s", g.MustFix, out)
	}
}

func TestParseMultiParagraphItemRoundTrip(t *testing.T) {
	j, err := Parse([]byte(`{"mustFix":["문제 설명\n\n재현 조건"],"improve":["a"]}`))
	if err != nil {
		t.Fatal(err)
	}
	out := Markdown(j)
	g, err := Parse([]byte(out))
	if err != nil || len(g.MustFix) != 1 || g.MustFix[0] != "문제 설명\n\n재현 조건" || Markdown(g) != out {
		t.Fatalf("여러 문단 항목은 하나로 남아야 함: %q\n%s", g.MustFix, out)
	}
	// 빈 줄 뒤 들여쓰지 않은 문단은 새 항목이다.
	f, _ := Parse([]byte("## 개선할 것\n- 하나\n\n둘\n"))
	if len(f.Improve) != 2 {
		t.Fatalf("들여쓰지 않은 문단은 새 항목: %q", f.Improve)
	}
}

func TestParseRejectsTrailingJSON(t *testing.T) {
	for _, in := range []string{
		`{"mustFix":[],"improve":[]} {"mustFix":["수정 필요"],"improve":[]}`,
		`{"mustFix":[],"improve":[]} garbage`,
	} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s는 오류여야 함", in)
		}
	}
	if _, err := Parse([]byte("{\"mustFix\":[],\"improve\":[]}\n\n")); err != nil {
		t.Fatalf("뒤 공백은 허용: %v", err)
	}
}

func TestParseItemStartingWithFence(t *testing.T) {
	j, err := Parse([]byte("{\"mustFix\":[\"```go\\nx := 1\\n```\",\"둘째\"],\"improve\":[\"개선\"]}"))
	if err != nil {
		t.Fatal(err)
	}
	out := Markdown(j)
	g, err := Parse([]byte(out))
	if err != nil || len(g.MustFix) != 2 || len(g.Improve) != 1 || Markdown(g) != out {
		t.Fatalf("코드 블록으로 시작하는 항목도 다시 읽으면 같아야 함: %+v\n%s", g, out)
	}
}

// TestMarkdownRoundTripCombinations는 까다로운 줄(하위 목록, 빈 줄, 코드 블록, # 줄, 번호 줄,
// 들여쓰기)을 조합한 항목이 Markdown → Parse → Markdown에서 개수와 내용이 그대로인지 확인한다.
func TestMarkdownRoundTripCombinations(t *testing.T) {
	frags := []string{
		"설명", "- 하위", "1. 번호", "", "```sh\n# 주석\n- 목록\n\n```", "# 샵으로 시작", "    깊은 들여쓰기", "~~~\n코드\n~~~", "```py\ndef f():\n    return 1\n```",
	}
	n := 0
	for _, a := range frags {
		for _, b := range frags {
			for _, c := range frags {
				item := strings.Trim(a+"\n"+b+"\n"+c, "\n")
				if strings.TrimSpace(item) == "" || strings.HasPrefix(strings.TrimLeft(item, " "), "-") ||
					strings.HasPrefix(item, "1.") || strings.HasPrefix(item, "#") || strings.HasPrefix(item, " ") ||
					strings.Contains(item, "\n\n\n") {
					continue // 첫 줄이 목록·표제어·들여쓰기면 항목 경계가 모호하므로 JSON 입력으로 쓰지 않는다
				}
				n++
				filler := make([]string, 9) // 두 자리 번호(10번) 위치도 확인한다
				for i := range filler {
					filler[i] = "채움"
				}
				for _, pre := range [][]string{nil, filler} {
					must := append(append([]string{}, pre...), item, "다음")
					f := Findings{MustFix: must, Improve: []string{"개선 " + item}}
					out := Markdown(f)
					g, err := Parse([]byte(out))
					if err != nil {
						t.Fatalf("%q: %v", item, err)
					}
					if len(g.MustFix) != len(must) || len(g.Improve) != 1 || Markdown(g) != out ||
						(strings.Contains(item, "```") && g.MustFix[len(pre)] != item) {
						t.Fatalf("항목 %q가 다시 읽을 때 바뀜:\n%s\n→ %q / %q", item, out, g.MustFix, g.Improve)
					}
				}
			}
		}
	}
	if n < 100 {
		t.Fatalf("조합이 너무 적음: %d", n)
	}
}

func TestParseKeepsCodeIndentation(t *testing.T) {
	in := "## 꼭 고칠 것\n```python\ndef f():\n    if x:\n        return 1\n```\n## 개선할 것\n"
	f, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := "```python\ndef f():\n    if x:\n        return 1\n```"
	if len(f.MustFix) != 1 || f.MustFix[0] != want {
		t.Fatalf("코드 들여쓰기 = %q", f.MustFix)
	}
	out := Markdown(f)
	if g, _ := Parse([]byte(out)); len(g.MustFix) != 1 || g.MustFix[0] != want {
		t.Fatalf("다시 읽어도 들여쓰기 유지: %q\n%s", g.MustFix, out)
	}
	// 목록 항목 안(본문 2칸) 코드 블록은 2칸만 뺀다.
	f, _ = Parse([]byte("## 개선할 것\n- 예시\n  ```go\n  if x {\n      y()\n  }\n  ```\n"))
	if len(f.Improve) != 1 || f.Improve[0] != "예시\n```go\nif x {\n    y()\n}\n```" {
		t.Fatalf("항목 안 코드 = %q", f.Improve)
	}
}

func TestRoundTripManyItems(t *testing.T) {
	var items []string
	for i := 0; i < 11; i++ {
		items = append(items, "항목\n둘째 줄")
	}
	items = append(items, "```python\ndef f():\n    return 1\n```")
	f := Findings{MustFix: items}
	out := Markdown(f)
	if !strings.Contains(out, "12. ```python\n    def f():\n        return 1\n") {
		t.Fatalf("10번 이후는 4칸 들여쓰기:\n%s", out)
	}
	g, err := Parse([]byte(out))
	if err != nil || len(g.MustFix) != 12 || g.MustFix[11] != items[11] || g.MustFix[10] != items[10] || Markdown(g) != out {
		t.Fatalf("두 자리 번호 항목도 다시 읽으면 같아야 함: %q", g.MustFix)
	}
}

func TestParseIndentedTopLevelList(t *testing.T) {
	f, err := Parse([]byte("## 꼭 고칠 것\n  - 첫 번째 문제\n  - 두 번째 문제\n    - 하위\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.MustFix) != 2 || f.MustFix[1] != "두 번째 문제\n- 하위" {
		t.Fatalf("같은 깊이는 별도 항목, 더 깊으면 하위: %q", f.MustFix)
	}
}

func TestParseBlankLineBetweenIndentedItems(t *testing.T) {
	f, err := Parse([]byte("## 꼭 고칠 것\n  - 첫 번째 문제\n\n  - 두 번째 문제\n\n    이어지는 문단\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.MustFix) != 2 || f.MustFix[1] != "두 번째 문제\n\n이어지는 문단" {
		t.Fatalf("빈 줄 뒤 같은 깊이 항목은 별도: %q", f.MustFix)
	}
}
