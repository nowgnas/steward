package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/review"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worktree"
)

const reviewUsage = "사용법: steward review <record|check|format> (steward help 참고)"

// maxReviewInput은 review format이 읽는 입력의 최대 크기다.
const maxReviewInput = 1 << 20

func (a app) runReview(args []string) int {
	if len(args) == 0 {
		return a.usage(reviewUsage)
	}
	switch args[0] {
	case "record":
		return a.reviewRecord(args[1:])
	case "check":
		return a.reviewCheck(args[1:])
	case "format":
		return a.reviewFormat(args[1:])
	}
	return a.usage("알 수 없는 review 하위 명령입니다: %s\n%s", args[0], reviewUsage)
}

type reviewRecordOutput struct {
	Version int `json:"version"`
	state.Review
}

type reviewCheckOutput struct {
	Version int `json:"version"`
	review.Result
}

// reviewArgs는 record·check 공통 인자(--slug --cli --model)를 확인한다.
func (a app) reviewArgs(name string, args []string, extra func(*flag.FlagSet)) (slug, cli, model string, asJSON bool, code int) {
	fs := newFlagSet("review " + name)
	s := fs.String("slug", "", "")
	c := fs.String("cli", "", "")
	m := fs.String("model", "", "")
	j := fs.Bool("json", false, "")
	if extra != nil {
		extra(fs)
	}
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return "", "", "", false, a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return "", "", "", false, a.usage("review %s는 위치 인자를 받지 않습니다: %s", name, strings.Join(rest, " "))
	}
	if !worktree.ValidSlug(*s) {
		return "", "", "", false, a.usage("--slug가 필요합니다(%v)", worktree.ErrInvalidSlug)
	}
	if !config.IsKnownCLI(*c) {
		return "", "", "", false, a.usage("--cli가 필요합니다 (%s)", strings.Join(route.KnownCLIs(), "|"))
	}
	if strings.TrimSpace(*m) == "" {
		return "", "", "", false, a.usage("--model이 필요합니다")
	}
	return *s, *c, *m, *j, -1
}

func (a app) reviewRecord(args []string) int {
	var newRound *bool
	slug, cli, model, asJSON, code := a.reviewArgs("record", args, func(fs *flag.FlagSet) { newRound = fs.Bool("new", false, "") })
	if code >= 0 {
		return code
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	table := review.NewTable(cfg.ModelGrades)
	var rec state.Review
	err = state.Open(cfg.StateDir).UpdateReviews(func(cur []state.Review) ([]state.Review, error) {
		next, r, err := review.Record(cur, slug, cli, model, *newRound, table, a.clock())
		rec = r
		return next, err
	})
	if err != nil {
		return a.fail(err)
	}
	a.recordEvent(cfg, state.Event{Type: state.EventReviewRecorded, Slug: slug, CLI: cli, Detail: "impl model " + reviewEventModel(table, model)})
	if _, ok := table.Lookup(model); !ok {
		fmt.Fprintf(a.stderr, "steward: 경고: %s는 등급표에 없습니다. review check는 판단 불가(종료 코드 4)가 됩니다. 설정 modelGrades에 추가하세요\n", table.Normalize(model))
	}
	if asJSON {
		return a.writeJSON(reviewRecordOutput{Version: route.OutputVersion, Review: rec})
	}
	impl := make([]string, len(rec.Impl))
	for i, im := range rec.Impl {
		impl[i] = fmt.Sprintf("%s (%s)", im.CLI, im.Model)
	}
	fmt.Fprintf(a.stdout, "%s 구현 모델: %s\n", slug, strings.Join(impl, ", "))
	return exitOK
}

func (a app) reviewCheck(args []string) int {
	slug, cli, model, asJSON, code := a.reviewArgs("check", args, nil)
	if code >= 0 {
		return code
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	list, err := state.Open(cfg.StateDir).ListReviews()
	if err != nil {
		return a.fail(err)
	}
	table := review.NewTable(cfg.ModelGrades)
	res, err := review.Check(list, slug, cli, model, table)
	if err != nil {
		return a.fail(err)
	}
	code = exitOK
	typ := state.EventReviewPassed
	switch res.Verdict {
	case review.VerdictFail:
		code, typ = exitCheckFail, state.EventReviewFailed
	case review.VerdictUnknown:
		code, typ = exitUnknownModel, state.EventReviewUnknown
	}
	a.recordEvent(cfg, state.Event{Type: typ, Slug: slug, CLI: cli, Detail: "review model " + reviewEventModel(table, model)})
	if asJSON {
		if c := a.writeJSON(reviewCheckOutput{Version: route.OutputVersion, Result: res}); c != exitOK {
			return c
		}
		return code
	}
	label := map[string]string{review.VerdictPass: "통과", review.VerdictFail: "불통과", review.VerdictUnknown: "판단 불가"}[res.Verdict]
	fmt.Fprintf(a.stdout, "리뷰 게이트: %s (%s)\n리뷰: %s\n", label, slug, gradedText(res.Reviewer))
	for _, g := range res.Impl {
		fmt.Fprintf(a.stdout, "구현: %s\n", gradedText(g))
	}
	for _, r := range res.Reasons {
		fmt.Fprintf(a.stdout, "  - %s\n", r)
	}
	return code
}

// writeNote는 메모를 같은 폴더의 임시 파일에 쓴 뒤 rename으로 바꿔, 읽는 쪽이 반쯤 쓴 파일을 보지 않게 한다.
func writeNote(path, body string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("메모 폴더를 만들 수 없습니다: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".review-*.tmp")
	if err != nil {
		return fmt.Errorf("메모를 쓸 수 없습니다: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		return fmt.Errorf("메모를 쓸 수 없습니다: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("메모를 쓸 수 없습니다: %w", err)
	}
	return os.Rename(tmp.Name(), path)
}

// unknownModelDetail은 등급표에 없는 모델을 이벤트에 남길 때 쓰는 일반화된 이름이다.
const unknownModelDetail = "등급표에 없는 모델"

// reviewEventModel은 events.jsonl에 남길 모델 이름이다. 등급표(설정)에 있는 모델만 정식 이름으로 남긴다.
// 표에 없는 --model 값은 사용자 입력 원문이라 경로·토큰·제어 문자가 섞일 수 있어 남기지 않는다.
func reviewEventModel(t *review.Table, model string) string {
	if g, ok := t.Lookup(model); ok {
		return g.Name
	}
	return unknownModelDetail
}

func gradedText(g review.Graded) string {
	if !g.Known {
		return fmt.Sprintf("%s (%s, 등급표에 없음)", g.CLI, g.Model)
	}
	return fmt.Sprintf("%s (%s, %s 등급 %d)", g.CLI, g.Model, g.Vendor, g.Tier)
}

func (a app) reviewFormat(args []string) int {
	fs := newFlagSet("review format")
	file := fs.String("file", "", "")
	asJSON := fs.Bool("json", false, "")
	slug := fs.String("slug", "", "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("review format은 위치 인자를 받지 않습니다(입력은 stdin 또는 --file): %s", strings.Join(rest, " "))
	}
	if *slug != "" && !worktree.ValidSlug(*slug) {
		return a.usage("--slug가 올바르지 않습니다(%v)", worktree.ErrInvalidSlug)
	}
	var in io.Reader = a.stdin
	if *file != "" {
		if !filepath.IsAbs(*file) {
			return a.usage("--file은 절대 경로여야 합니다: %q", *file)
		}
		f, err := os.Open(*file)
		if err != nil {
			return a.fail(err)
		}
		defer f.Close()
		in = f
	}
	data, err := io.ReadAll(io.LimitReader(in, maxReviewInput+1))
	if err != nil {
		return a.fail(err)
	}
	if len(data) > maxReviewInput {
		return a.fail(fmt.Errorf("리뷰 결과가 너무 큽니다(최대 %dKB)", maxReviewInput>>10))
	}
	f, err := review.Parse(data)
	if err != nil {
		return a.fail(err)
	}
	if *slug != "" {
		cfg, err := a.loadConfig()
		if err != nil {
			return a.fail(err)
		}
		path := config.ReviewNotePath(cfg.StateDir, *slug)
		body := fmt.Sprintf("# 리뷰 결과: %s\n\n저장 시각: %s\n\n%s", *slug,
			a.clock().In(route.KST).Format("2006-01-02 15:04 KST"), review.Markdown(f))
		if err := writeNote(path, body); err != nil {
			return a.fail(err)
		}
		a.recordEvent(cfg, state.Event{Type: state.EventReviewSaved, Slug: *slug,
			Detail: fmt.Sprintf("must fix %d · improve %d", len(f.MustFix), len(f.Improve))})
		fmt.Fprintf(a.stderr, "steward: 저장했습니다: %s\n", path)
	}
	if *asJSON {
		return a.writeJSON(struct {
			Version int `json:"version"`
			review.Findings
		}{route.OutputVersion, f})
	}
	fmt.Fprint(a.stdout, review.Markdown(f))
	return exitOK
}
