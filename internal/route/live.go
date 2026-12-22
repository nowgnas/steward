package route

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

// OutputVersion은 --live·route report의 --json 출력 스키마 버전이다.
const OutputVersion = 1

// DefaultCooldown은 리셋 시각을 모르는 한도 기록에 적용하는 기본 쿨다운이다.
// 출처는 config.DefaultCooldownMinutes 하나다.
const DefaultCooldown = time.Duration(config.DefaultCooldownMinutes) * time.Minute

// KST는 사람에게 보여 주는 시각의 시간대다. 저장은 항상 UTC다.
var KST = time.FixedZone("KST", 9*60*60)

// route report의 --status 값.
const (
	StatusOK      = "ok"
	StatusLimited = "limited"
)

// --live 출력의 reasonCode 값.
const (
	ReasonPrimary     = "primary"      // 기본 추천을 그대로 씀
	ReasonCooldown    = "cooldown"     // 앞 후보가 쿨다운이라 폴백을 고름
	ReasonAllCooldown = "all_cooldown" // 모든 후보가 쿨다운
)

// 모델값의 출처.
const (
	ModelSourceDefault = "default"
	ModelSourceConfig  = "config"
)

// ErrUnknownStatus는 --status에 ok·limited가 아닌 값을 준 경우다(사용법 오류).
var ErrUnknownStatus = errors.New("알 수 없는 상태")

// ErrAllCooldown은 후보 CLI가 모두 쿨다운인 경우다(종료 코드 3).
var ErrAllCooldown = errors.New("사용 가능한 CLI가 없습니다")

// ErrInvalidModels는 설정의 models 값이 잘못된 경우다(설정 오류).
var ErrInvalidModels = config.ErrInvalidModels

// LiveChoice는 --live에서 고른 CLI·모델과 모델값의 출처다.
type LiveChoice struct {
	CLI         string `json:"cli"`
	Model       string `json:"model"`
	ModelSource string `json:"modelSource"`
}

// Skipped는 쿨다운이라 건너뛴 후보다.
type Skipped struct {
	CLI   string    `json:"cli"`
	Until time.Time `json:"until"`
}

// LiveRecommendation은 `steward route --live --json` 출력 형식이다.
// task·cli·model·fallback은 정적 추천(Recommendation)과 같은 뜻이다.
type LiveRecommendation struct {
	Version int    `json:"version"`
	Task    string `json:"task"`
	// CLI·Model·ModelSource는 모든 후보가 쿨다운(all_cooldown)이면 빠진다.
	CLI         string       `json:"cli,omitempty"`
	Model       string       `json:"model,omitempty"`
	ModelSource string       `json:"modelSource,omitempty"`
	Reason      string       `json:"reason"`
	ReasonCode  string       `json:"reasonCode"`
	Fallback    []LiveChoice `json:"fallback"`
	Skipped     []Skipped    `json:"skipped"`
	// AvailableAt은 모든 후보가 쿨다운일 때 가장 빨리 풀리는 시각이다.
	AvailableAt *time.Time `json:"availableAt,omitempty"`
}

// ApplyReport는 CLI 하나의 실행 결과를 쿨다운 기록에 반영한 새 목록과, 반영 후 그 CLI의
// 쿨다운 종료 시각(해제면 0)을 돌려준다.
//
//   - ok: 그 CLI의 쿨다운을 푼다.
//   - limited: reset이 now 뒤면 그 시각까지, 아니면(모름·이미 지남) now+def까지 쿨다운한다.
//     이미 쿨다운 중이면 더 늦은 쪽을 남긴다.
//   - 이미 지난 기록은 이번 쓰기에서 지운다.
func ApplyReport(cur []state.Limit, cli, status string, reset, now time.Time, def time.Duration) ([]state.Limit, time.Time, error) {
	if !config.IsKnownCLI(cli) {
		return nil, time.Time{}, fmt.Errorf("%w: %q (가능한 값: %s)", ErrUnknownCLI, cli, strings.Join(KnownCLIs(), ", "))
	}
	if status != StatusOK && status != StatusLimited {
		return nil, time.Time{}, fmt.Errorf("%w: %q (가능한 값: %s, %s)", ErrUnknownStatus, status, StatusOK, StatusLimited)
	}
	if def <= 0 {
		def = DefaultCooldown
	}
	now = now.UTC().Truncate(time.Second)

	var until time.Time
	if status == StatusLimited {
		until = now.Add(def)
		if reset.After(now) {
			until = reset.UTC().Truncate(time.Second)
		}
	}

	next := make([]state.Limit, 0, len(cur)+1)
	for _, l := range cur {
		if !l.Until.After(now) {
			continue
		}
		if l.CLI == cli {
			if status == StatusLimited && l.Until.After(until) {
				until = l.Until
			}
			continue
		}
		next = append(next, l)
	}
	if status == StatusLimited {
		next = append(next, state.Limit{CLI: cli, Until: until, RecordedAt: now})
	}
	return next, until, nil
}

// Active는 now 기준으로 아직 효력이 있는 CLI별 쿨다운 종료 시각이다.
func Active(limits []state.Limit, now time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	for _, l := range limits {
		if l.Until.After(now) && l.Until.After(out[l.CLI]) {
			out[l.CLI] = l.Until.UTC()
		}
	}
	return out
}

// Live는 정적 추천의 후보(기본 → 폴백 순) 중 쿨다운이 아닌 첫 CLI를 고른다.
// models는 설정의 CLI별 모델 덮어쓰기다. 모든 후보가 쿨다운이면 ErrAllCooldown과 함께
// 가장 빨리 풀리는 시각(AvailableAt)을 채운 결과를 돌려준다.
func Live(task, impl string, limits []state.Limit, models map[string]string, now time.Time) (LiveRecommendation, error) {
	if err := config.ValidateModels(models); err != nil {
		return LiveRecommendation{}, err
	}
	rec, err := Recommend(task, impl)
	if err != nil {
		return LiveRecommendation{}, err
	}
	active := Active(limits, now)
	candidates := append([]Choice{{rec.CLI, rec.Model}}, rec.Fallback...)

	out := LiveRecommendation{Version: OutputVersion, Task: rec.Task, Fallback: []LiveChoice{}, Skipped: []Skipped{}}
	var picked *LiveChoice
	for _, c := range candidates {
		if until, ok := active[c.CLI]; ok {
			out.Skipped = append(out.Skipped, Skipped{CLI: c.CLI, Until: until})
			continue
		}
		lc := withModel(c, models)
		if picked == nil {
			picked = &lc
			continue
		}
		out.Fallback = append(out.Fallback, lc)
	}

	if picked == nil {
		earliest := out.Skipped[0].Until
		for _, s := range out.Skipped[1:] {
			if s.Until.Before(earliest) {
				earliest = s.Until
			}
		}
		out.ReasonCode = ReasonAllCooldown
		out.Reason = fmt.Sprintf("모든 후보 쿨다운: %s. 가장 빠른 해제 %s", skippedText(out.Skipped), FormatKST(earliest))
		out.AvailableAt = &earliest
		return out, fmt.Errorf("%w(가장 빠른 해제 %s)", ErrAllCooldown, FormatKST(earliest))
	}

	out.CLI, out.Model, out.ModelSource = picked.CLI, picked.Model, picked.ModelSource
	if picked.CLI == rec.CLI {
		out.ReasonCode = ReasonPrimary
		out.Reason = "기본 추천"
		if len(out.Skipped) > 0 {
			out.Reason += "(폴백 중 쿨다운: " + skippedText(out.Skipped) + ")"
		}
	} else {
		out.ReasonCode = ReasonCooldown
		out.Reason = skippedText(out.Skipped)
	}
	return out, nil
}

// defaultModels는 CLI별 배정표 기본 모델이다.
var defaultModels = map[string]string{CLIClaude: ModelClaude, CLICodex: ModelCodex, CLIAgy: ModelAgy, CLICursor: ModelCursor}

// DefaultModel은 CLI의 추천 모델이다. 설정 models에 있으면 그 값(출처 config), 없으면 배정표
// 기본값(출처 default)을 쓴다. 모르는 CLI면 false다.
func DefaultModel(cli string, models map[string]string) (LiveChoice, bool) {
	m, ok := defaultModels[cli]
	if !ok {
		return LiveChoice{}, false
	}
	return withModel(Choice{CLI: cli, Model: m}, models), true
}

func withModel(c Choice, models map[string]string) LiveChoice {
	if m, ok := models[c.CLI]; ok {
		return LiveChoice{CLI: c.CLI, Model: m, ModelSource: ModelSourceConfig}
	}
	return LiveChoice{CLI: c.CLI, Model: c.Model, ModelSource: ModelSourceDefault}
}

func skippedText(s []Skipped) string {
	parts := make([]string, len(s))
	for i, x := range s {
		parts[i] = fmt.Sprintf("%s 쿨다운(리셋 %s)", x.CLI, FormatKST(x.Until))
	}
	return strings.Join(parts, ", ")
}

// FormatKST는 시각을 사람이 읽는 KST 형식으로 바꾼다.
func FormatKST(t time.Time) string {
	return t.In(KST).Format("2006-01-02 15:04 KST")
}

// FormatLiveText는 사람이 읽는 --live 출력이다.
func FormatLiveText(r LiveRecommendation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "작업: %s (%s)\n", r.Task, Label(r.Task))
	if r.CLI == "" {
		fmt.Fprintf(&b, "추천: 없음\n이유: %s\n", r.Reason)
		return b.String()
	}
	fmt.Fprintf(&b, "추천: %s (%s, 모델 출처 %s)\n", r.CLI, r.Model, r.ModelSource)
	fmt.Fprintf(&b, "이유: %s\n", r.Reason)
	if len(r.Fallback) == 0 {
		b.WriteString("폴백: 없음\n")
		return b.String()
	}
	b.WriteString("폴백:")
	for i, c := range r.Fallback {
		fmt.Fprintf(&b, " %d. %s (%s)", i+1, c.CLI, c.Model)
	}
	b.WriteString("\n")
	return b.String()
}
