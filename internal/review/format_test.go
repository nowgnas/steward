package review

import (
	"errors"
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
