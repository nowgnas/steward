// Package review는 구현 모델 기록과 "다른 계열·동급 이상" 리뷰 게이트, 리뷰 결과 정리를 맡는다.
// 모델을 호출하지 않는다.
package review

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

// 게이트 판정.
const (
	VerdictPass    = "pass"    // 통과(종료 코드 0)
	VerdictFail    = "fail"    // 등급 미달·같은 계열(종료 코드 5)
	VerdictUnknown = "unknown" // 등급표에 없는 모델이 있어 판단 불가(종료 코드 4)
)

var (
	// ErrNoRecord는 slug의 구현 모델 기록이 없는 경우다.
	ErrNoRecord = errors.New("구현 모델 기록이 없습니다")
	// ErrEmptyModel은 모델 이름이 비어 있는 경우다(사용법 오류).
	ErrEmptyModel = errors.New("모델 이름이 비어 있습니다")
)

// Table은 이름·alias(대소문자 무시)로 찾는 모델 등급표다.
type Table struct {
	byKey map[string]config.ModelGrade
}

// NewTable은 등급표를 만든다. grades는 config.Load가 검사·병합한 값이다.
func NewTable(grades []config.ModelGrade) *Table {
	t := &Table{byKey: map[string]config.ModelGrade{}}
	for _, g := range grades {
		for _, n := range append([]string{g.Name}, g.Aliases...) {
			t.byKey[strings.ToLower(strings.TrimSpace(n))] = g
		}
	}
	return t
}

// variantSuffixes는 Cursor 등이 기본 모델 이름 뒤에 붙이는 추론 강도·속도 표시다.
// 같은 모델의 변형이라 계열·등급은 기본 이름과 같다(예: claude-opus-5-5-high-fast → claude-opus-5-5).
var variantSuffixes = []string{"-fast", "-none", "-minimal", "-low", "-medium", "-high", "-xhigh", "-max", "-thinking"}

// Lookup은 모델 이름이나 alias로 등급을 찾는다. 그대로 없으면 `[...]` 매개변수와 변형 접미사를
// 떼어 가며 다시 찾는다.
func (t *Table) Lookup(model string) (config.ModelGrade, bool) {
	key := strings.ToLower(strings.TrimSpace(model))
	if g, ok := t.byKey[key]; ok {
		return g, true
	}
	if i := strings.IndexByte(key, '['); i > 0 {
		key = key[:i]
	}
	for {
		if g, ok := t.byKey[key]; ok {
			return g, true
		}
		trimmed := false
		for _, s := range variantSuffixes {
			if strings.HasSuffix(key, s) && len(key) > len(s) {
				key, trimmed = strings.TrimSuffix(key, s), true
				break
			}
		}
		if !trimmed {
			return config.ModelGrade{}, false
		}
	}
}

// Normalize는 alias를 정식 이름으로 바꾼다. 표에 없으면 앞뒤 공백만 뺀다.
func (t *Table) Normalize(model string) string {
	if g, ok := t.Lookup(model); ok {
		return g.Name
	}
	return strings.TrimSpace(model)
}

func active(cur []state.Review, slug string) int {
	for i, r := range cur {
		if r.Slug == slug && !r.Archived {
			return i
		}
	}
	return -1
}

// Record는 slug의 구현 모델을 기록한다. 같은 CLI·모델은 한 번만 남긴다(폴백하면 누적).
// newRound면 기존 기록을 보관(archived)하고 새로 시작한다(같은 slug를 다른 작업에 다시 쓸 때).
func Record(cur []state.Review, slug, cli, model string, newRound bool, t *Table, now time.Time) ([]state.Review, state.Review, error) {
	if !config.IsKnownCLI(cli) {
		return nil, state.Review{}, fmt.Errorf("알 수 없는 CLI: %q (가능한 값: %s)", cli, strings.Join(config.KnownCLIs(), ", "))
	}
	if strings.TrimSpace(model) == "" {
		return nil, state.Review{}, ErrEmptyModel
	}
	model = t.Normalize(model)
	now = now.UTC().Truncate(time.Second)
	next := append([]state.Review(nil), cur...)

	i := active(next, slug)
	if i >= 0 && newRound {
		at := now
		next[i].Archived, next[i].ArchivedAt = true, &at
		i = -1
	}
	if i < 0 {
		next = append(next, state.Review{Slug: slug, CreatedAt: now})
		i = len(next) - 1
	}
	r := next[i]
	r.Impl = append([]state.ReviewImpl(nil), r.Impl...)
	dup := false
	for _, im := range r.Impl {
		if im.CLI == cli && im.Model == model {
			dup = true
		}
	}
	if !dup {
		r.Impl = append(r.Impl, state.ReviewImpl{CLI: cli, Model: model, RecordedAt: now})
	}
	r.UpdatedAt = now
	next[i] = r
	return next, r, nil
}

// Graded는 판정에 쓴 모델과 등급(표에 없으면 Known=false)이다.
type Graded struct {
	CLI    string `json:"cli"`
	Model  string `json:"model"`
	Vendor string `json:"vendor,omitempty"`
	Tier   int    `json:"tier,omitempty"`
	Known  bool   `json:"known"`
}

// Result는 review check 결과다.
type Result struct {
	Slug     string   `json:"slug"`
	Verdict  string   `json:"verdict"`
	Reasons  []string `json:"reasons"`
	Reviewer Graded   `json:"reviewer"`
	Impl     []Graded `json:"impl"`
}

func grade(t *Table, cli, model string) Graded {
	g := Graded{CLI: cli, Model: t.Normalize(model)}
	if mg, ok := t.Lookup(model); ok {
		g.Vendor, g.Tier, g.Known = mg.Vendor, mg.Tier, true
	}
	return g
}

// Check는 리뷰 모델이 slug의 모든 구현 모델과 다른 계열이고, 구현 모델 중 가장 높은 등급 이상인지 본다.
// 확실한 위반(같은 계열·등급 미달)이 있으면 fail, 없지만 표에 없는 모델이 있으면 unknown이다.
func Check(cur []state.Review, slug, cli, model string, t *Table) (Result, error) {
	if !config.IsKnownCLI(cli) {
		return Result{}, fmt.Errorf("알 수 없는 CLI: %q (가능한 값: %s)", cli, strings.Join(config.KnownCLIs(), ", "))
	}
	if strings.TrimSpace(model) == "" {
		return Result{}, ErrEmptyModel
	}
	i := active(cur, slug)
	if i < 0 || len(cur[i].Impl) == 0 {
		return Result{}, fmt.Errorf("%w: %s (steward review record --slug %s --cli <cli> --model <model>로 먼저 기록하세요)", ErrNoRecord, slug, slug)
	}
	res := Result{Slug: slug, Reviewer: grade(t, cli, model), Reasons: []string{}}
	var fails, unknowns []string
	if !res.Reviewer.Known {
		unknowns = append(unknowns, fmt.Sprintf("리뷰 모델 %s가 등급표에 없습니다", res.Reviewer.Model))
	}
	maxTier, maxModel := 0, ""
	for _, im := range cur[i].Impl {
		g := grade(t, im.CLI, im.Model)
		res.Impl = append(res.Impl, g)
		if !g.Known {
			unknowns = append(unknowns, fmt.Sprintf("구현 모델 %s가 등급표에 없습니다", g.Model))
			continue
		}
		if res.Reviewer.Known && g.Vendor == res.Reviewer.Vendor {
			fails = append(fails, fmt.Sprintf("리뷰 모델 %s가 구현 모델 %s와 같은 계열(%s)입니다", res.Reviewer.Model, g.Model, g.Vendor))
		}
		if g.Tier > maxTier {
			maxTier, maxModel = g.Tier, g.Model
		}
	}
	if res.Reviewer.Known && maxTier > 0 && res.Reviewer.Tier < maxTier {
		fails = append(fails, fmt.Sprintf("리뷰 모델 %s(등급 %d)가 구현 모델 %s(등급 %d)보다 낮습니다", res.Reviewer.Model, res.Reviewer.Tier, maxModel, maxTier))
	}
	switch {
	case len(fails) > 0:
		res.Verdict, res.Reasons = VerdictFail, append(fails, unknowns...)
	case len(unknowns) > 0:
		res.Verdict, res.Reasons = VerdictUnknown, append(unknowns, "설정 modelGrades에 모델을 추가하면 판단할 수 있습니다")
	default:
		res.Verdict = VerdictPass
		res.Reasons = []string{fmt.Sprintf("다른 계열이고 구현 모델 최고 등급(%d) 이상입니다", maxTier)}
	}
	return res, nil
}
