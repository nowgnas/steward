package retro

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// KST는 사람에게 보이는 시각대다.
var KST = time.FixedZone("KST", 9*60*60)

// Branch는 개선안 PR 브랜치 이름이다(날짜는 KST).
func Branch(day time.Time) string { return "retro/" + day.In(KST).Format("2006-01-02") }

// DocPath는 개선안 문서의 저장소 안 경로다.
func DocPath(day time.Time) string { return "docs/retro/" + day.In(KST).Format("2006-01-02") + ".md" }

// Title은 개선안 PR 제목이다.
func Title(day time.Time) string {
	return "retro: 회고 개선안 " + day.In(KST).Format("2006-01-02")
}

// CommitMessage는 개선안 커밋 메시지다.
func CommitMessage(day time.Time) string {
	return "docs: steward 회고 개선안 " + day.In(KST).Format("2006-01-02") + " 추가\n\n" +
		"steward retro가 이벤트 집계만으로 만든 개선 후보 문서입니다(작업 이름·경로·원문 없음)."
}

var sourceLabels = map[string]string{
	SourceRework:        "검토·완료 뒤 재작업 전이",
	SourceInterveneFix:  "관리 세션 수정 개입(fix)",
	SourceInterveneRun:  "관리 세션 재실행 개입(rerun)",
	SourceReviewMustFix: "리뷰 필수 수정(must fix 1건 이상)",
}

var categoryLabels = map[string]string{
	"spec": "spec(요구·지시 이해)", "verify": "verify(검증)", "scope": "scope(범위)",
	"style": "style(스타일)", "other": "other(기타)", "none": "미지정",
}

// Document는 개선안 문서(docs/retro/YYYY-MM-DD.md)다. 집계 수·비율·카테고리·원인 후보·개선 제안만 담는다.
// slug·저장소 식별자·로컬 경로·이벤트 detail 원문은 넣지 않는다.
func Document(r Report, day time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# steward 회고 개선안 (%s)\n\n", day.In(KST).Format("2006-01-02"))
	b.WriteString(aggregate(r))
	b.WriteString(transcriptSection(r.Summary.Transcript, false))
	b.WriteString(causes(r.Causes))
	b.WriteString("## 만든 방법\n\n")
	b.WriteString("- `steward retro`가 로컬 이벤트 로그를 결정론적 규칙으로 집계했습니다. 명시(explicit)는 `steward worker feedback` 기록이고, 관측 후보(inferred)는 자동 이벤트에서 읽은 것이라 원인이 확정된 것이 아닙니다.\n")
	b.WriteString("- 이 저장소로 귀속된 신호만 셌습니다. 개별 작업 이름·경로·대화 원문은 담지 않습니다.\n")
	b.WriteString("- 원인 후보는 관측 근거와 반증 조건을 함께 적었습니다. 근거가 모자란 신호는 귀속 불가로 남겼습니다.\n")
	if r.Summary.Transcript != nil {
		b.WriteString("- 대화 로그 보조 분류(transcript)는 이 저장소로 귀속된 로컬 세션의 사용자 발화를 결정론적 패턴으로 센 개수입니다. 대화 원문·세션 정보는 담지 않고, 신호 합계·minCount·원인 후보에 넣지 않습니다.\n")
	}
	return b.String()
}

// PRBody는 개선안 PR 본문이다. 문서와 같은 내용에 검토 안내를 더한다.
func PRBody(r Report, day time.Time) string {
	doc := Document(r, day)
	if _, rest, ok := strings.Cut(doc, "\n\n"); ok {
		doc = rest // 제목 줄은 PR 제목과 같으므로 뺀다
	}
	return "steward retro가 만든 개선안 초안입니다. 자동으로 머지하지 않으며, 체크리스트를 검토한 뒤 사람이 반영 여부를 정합니다.\n\n" +
		"변경 파일: `" + DocPath(day) + "` 1개\n\n" + doc
}

// Local은 사람이 읽는 로컬 리포트(Markdown)다. 외부 산출물과 달리 작업별 신호(slug)와 저장소별 개수를 함께 보인다.
func Local(r Report) string {
	var b strings.Builder
	b.WriteString("# steward 회고 리포트\n\n")
	if r.Repo != "" {
		fmt.Fprintf(&b, "대상 저장소: %s (이 저장소로 귀속된 이벤트만 셈)\n\n", r.Repo)
	}
	b.WriteString(aggregate(r))
	b.WriteString(transcriptSection(r.Summary.Transcript, true))
	b.WriteString(causes(r.Causes))
	b.WriteString("## 작업별 신호 (로컬 전용)\n\n")
	if len(r.Signals) == 0 {
		b.WriteString("신호가 없습니다.\n")
		return b.String()
	}
	type row struct {
		slug, repo         string
		explicit, inferred KindCounts
	}
	rows := map[string]*row{}
	repos := map[string]int{}
	var order []string
	for _, s := range r.Signals {
		key := s.Slug + "\x00" + s.Repo
		x := rows[key]
		if x == nil {
			x = &row{slug: s.Slug, repo: s.Repo}
			rows[key] = x
			order = append(order, key)
		}
		if s.Confidence == Explicit {
			x.explicit.add(s.Kind)
		} else {
			x.inferred.add(s.Kind)
		}
		repo := s.Repo
		if repo == "" {
			repo = "(미귀속)"
		}
		repos[repo]++
	}
	b.WriteString("| 작업 | 저장소 | 명시 redo/reject/wrong | 관측 후보 redo/reject/wrong |\n| --- | --- | --- | --- |\n")
	for _, k := range order {
		x := rows[k]
		repo := x.repo
		if repo == "" {
			repo = "(미귀속)"
		}
		fmt.Fprintf(&b, "| %s | %s | %d/%d/%d | %d/%d/%d |\n", cell(x.slug), cell(repo),
			x.explicit.Redo, x.explicit.Reject, x.explicit.Wrong, x.inferred.Redo, x.inferred.Reject, x.inferred.Wrong)
	}
	fmt.Fprintf(&b, "\n저장소별 신호: %s\n", countList(repos, nil))
	return b.String()
}

func aggregate(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "기간: %s — %s (KST, 끝 시각 제외)\n\n", r.From.In(KST).Format("2006-01-02 15:04"), r.To.In(KST).Format("2006-01-02 15:04"))
	if r.IncompletePeriod {
		b.WriteString("> 경고: 기간 시작이 가장 오래된 보존 이벤트보다 앞섭니다. 로그 회전으로 앞부분 기록이 빠졌을 수 있어 집계가 불완전합니다.\n\n")
	}
	s := r.Summary
	b.WriteString("## 집계\n\n")
	b.WriteString("| 구분 | 재지시(redo) | 불수용(reject) | 오작업(wrong) | 합계 | 비율 |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, x := range []struct {
		label string
		k     KindCounts
	}{{"명시(explicit)", s.Explicit}, {"관측 후보(inferred)", s.Inferred}} {
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %s |\n", x.label, x.k.Redo, x.k.Reject, x.k.Wrong, x.k.Total(), ratio(x.k.Total(), s.Total))
	}
	fmt.Fprintf(&b, "| 합계 | %d | %d | %d | %d | %s |\n\n", s.Explicit.Redo+s.Inferred.Redo, s.Explicit.Reject+s.Inferred.Reject,
		s.Explicit.Wrong+s.Inferred.Wrong, s.Total, ratio(s.Total, s.Total))
	b.WriteString("### 명시 피드백 카테고리\n\n| 카테고리 | 건수 |\n| --- | --- |\n")
	for _, c := range append(Categories(), "none") {
		fmt.Fprintf(&b, "| %s | %d |\n", categoryLabels[c], s.ExplicitByCategory[c])
	}
	b.WriteString("\n### 관측 후보 출처\n\n| 출처 | 건수 |\n| --- | --- |\n")
	for _, src := range []string{SourceRework, SourceInterveneFix, SourceInterveneRun, SourceReviewMustFix} {
		fmt.Fprintf(&b, "| %s | %d |\n", sourceLabels[src], s.InferredBySource[src])
	}
	b.WriteString("\n### 운영 지표 (작업별 분류와 별도)\n\n| 지표 | 값 |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| hook 거부 | %d |\n", s.Operational.HookDenied)
	fmt.Fprintf(&b, "| hook 거부 사유 | %s |\n", countList(s.Operational.HookDeniedByReason, nil))
	fmt.Fprintf(&b, "| 워커 결과 줄 누락·깨짐 | %d |\n\n", s.Operational.RunResultIssues)
	return b.String()
}

// transcriptSection은 대화 로그 보조 분류 집계 절이다(t가 nil이면 빈 문자열). 카테고리·개수만 쓴다.
// local이 아니면(외부 산출물) 세션·발화 수와 저장소별 표 없이 종류별·카테고리별 개수만 쓰고, minCount 미만으로
// 생략된 집계(Omitted)는 생략 표시만 쓴다.
func transcriptSection(t *TranscriptSummary, local bool) string {
	if t == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("## 대화 로그 보조 분류 (transcript)\n\n")
	b.WriteString("> 보조 신호입니다. 로컬 세션 기록의 사용자 발화를 결정론적 패턴으로 분류한 개수이며, 위 집계의 합계·minCount·원인 후보에 넣지 않습니다.\n\n")
	if local {
		fmt.Fprintf(&b, "세션: 기간 안 발화가 있는 세션 %d개 중 허용 저장소로 귀속 %d개, 제외 %d개 (사용자 발화 %d건)\n\n", t.SessionsScanned, t.SessionsMatched, t.SessionsExcluded, t.Messages)
	} else if t.Omitted {
		b.WriteString("minCount 미만으로 생략했습니다(소량 집계로 개별 작업을 유추하지 않게 개수를 싣지 않음).\n\n")
		return b.String()
	}
	b.WriteString("| 재지시(redo) | 불수용(reject) | 오작업(wrong) | 합계 |\n| --- | --- | --- | --- |\n")
	fmt.Fprintf(&b, "| %d | %d | %d | %d |\n\n", t.Kinds.Redo, t.Kinds.Reject, t.Kinds.Wrong, t.Kinds.Total())
	b.WriteString("| 카테고리 | 건수 |\n| --- | --- |\n")
	for _, c := range Categories() {
		fmt.Fprintf(&b, "| %s | %d |\n", categoryLabels[c], t.ByCategory[c])
	}
	b.WriteString("\n")
	if !local || len(t.ByRepo) == 0 {
		return b.String()
	}
	repos := make([]string, 0, len(t.ByRepo))
	for repo := range t.ByRepo {
		repos = append(repos, repo)
	}
	sort.Strings(repos)
	b.WriteString("| 저장소 (로컬 전용) | 세션 | 발화 | redo/reject/wrong |\n| --- | --- | --- | --- |\n")
	for _, repo := range repos {
		c := t.ByRepo[repo]
		fmt.Fprintf(&b, "| %s | %d | %d | %d/%d/%d |\n", cell(repo), c.Sessions, c.Messages, c.Kinds.Redo, c.Kinds.Reject, c.Kinds.Wrong)
	}
	b.WriteString("\n")
	return b.String()
}

func causes(list []Cause) string {
	var b strings.Builder
	b.WriteString("## 원인 후보\n\n")
	if len(list) == 0 {
		b.WriteString("기간 안에 원인 후보로 묶을 신호가 없습니다.\n\n")
		return b.String()
	}
	for i, c := range list {
		fmt.Fprintf(&b, "### %d. %s (`%s`, 귀속 신호 %d건)\n\n", i+1, c.Title, c.ID, c.Signals)
		b.WriteString("**관측 근거**\n\n")
		for _, e := range c.Evidence {
			fmt.Fprintf(&b, "- %s\n", e)
		}
		b.WriteString("\n**변경 대상 파일**\n\n")
		if len(c.Targets) == 0 {
			b.WriteString("- 없음(근거가 모이면 정함)\n")
		}
		for _, t := range c.Targets {
			fmt.Fprintf(&b, "- `%s`\n", t)
		}
		b.WriteString("\n**개선 제안**\n\n")
		for _, s := range c.Suggestions {
			fmt.Fprintf(&b, "- [ ] %s\n", s)
		}
		fmt.Fprintf(&b, "\n**반증 조건**\n\n- %s\n\n", c.Falsification)
	}
	return b.String()
}

func ratio(n, total int) string {
	if total == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", float64(n)*100/float64(total))
}

// countList는 "a 1, b 2" 형식(키 이름순)이다. 비면 "-"다.
func countList(m map[string]int, label map[string]string) string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v > 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return "-"
	}
	parts := make([]string, len(keys))
	for i, k := range keys {
		name := k
		if l, ok := label[k]; ok {
			name = l
		}
		parts[i] = fmt.Sprintf("%s %d", name, m[k])
	}
	return strings.Join(parts, ", ")
}

// cell은 표 칸에 넣을 값이다(파이프·줄바꿈이 표를 깨지 않게).
func cell(s string) string {
	return strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ").Replace(s)
}
