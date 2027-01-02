package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/harness"
)

// TestHarnessSpecMatchesFlagSets는 harness check의 명령 표가 실제 명령의 하위 명령·플래그 정의와 같은지 본다.
// 명령마다 -h를 붙여 부르면 플래그 해석에서 바로 끝나므로(사용법 오류) 아무 일도 하지 않고 플래그 정의만 모인다.
func TestHarnessSpecMatchesFlagSets(t *testing.T) {
	isolate(t)
	var got map[string]*flag.FlagSet
	flagSetCreated = func(name string, fs *flag.FlagSet) { got[name] = fs }
	t.Cleanup(func() { flagSetCreated = nil })
	check := func(path []string, c harness.Command) {
		t.Helper()
		got = map[string]*flag.FlagSet{}
		runApp("", append(append([]string{}, path...), "-h")...)
		want := append([]string(nil), c.Flags...)
		sort.Strings(want)
		var have []string
		for _, fs := range got {
			// 플래그는 만든 뒤에 정의되므로 실행이 끝난 뒤 모은다.
			fs.VisitAll(func(f *flag.Flag) { have = append(have, f.Name) })
		}
		sort.Strings(have)
		if len(got) > 1 || !reflect.DeepEqual(have, want) {
			t.Errorf("steward %s 플래그: 명령 표 %v, 실제 %v(%d개 FlagSet)", strings.Join(path, " "), want, have, len(got))
		}
	}
	for name, c := range commandSpec {
		if c.PassThrough || name == "help" {
			continue
		}
		if !c.NeedsSub {
			check([]string{name}, c)
		}
		for sub, sc := range c.Subs {
			check([]string{name, sub}, sc)
		}
	}
	// 명령 표에 없는 최상위 명령이 실제로 있으면 안 된다: 표에 없는 이름은 사용법 오류여야 한다.
	if code, _, stderr := runApp("", "no-such-command"); code != exitUsage || !strings.Contains(stderr, "알 수 없는 명령") {
		t.Fatalf("없는 명령 = %d %s", code, stderr)
	}
}

// TestHarnessCheckRepoDocs는 저장소의 스킬·배정표·README·docs/ 문서가 경고 없이 통과하는지 본다(문서가 없는 명령·플래그·설정
// 키를 가리키게 되면 여기서 실패한다). README의 상세 사용법은 docs/로 옮겼으므로 docs/*.md를 모두 본다.
func TestHarnessCheckRepoDocs(t *testing.T) {
	isolate(t)
	root := filepath.Join("..", "..")
	docs, err := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	if err != nil || len(docs) == 0 {
		t.Fatalf("docs/*.md = %v, %v", docs, err)
	}
	skills, err := filepath.Glob(filepath.Join(root, "skills", "cos", "*.md"))
	if err != nil || len(skills) < 2 {
		t.Fatalf("skills/cos/*.md = %v, %v", skills, err)
	}
	files := []string{"routing.md", "README.md"}
	args := []string{"harness", "check", "--json"}
	for _, p := range skills {
		args = append(args, "--file", p)
	}
	for _, p := range files {
		args = append(args, "--file", filepath.Join(root, p))
	}
	for _, p := range docs {
		args = append(args, "--file", p)
	}
	code, out, stderr := runApp("", args...)
	if code != exitOK {
		t.Fatalf("code=%d %s", code, stderr)
	}
	var res harnessOutput
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 0 {
		t.Fatalf("저장소 문서 경고: %+v", res.Findings)
	}
	checked := 0
	for _, f := range res.Files {
		if f.Checked {
			checked++
		}
	}
	if checked != len(skills)+len(files)+len(docs) {
		t.Fatalf("점검한 파일 %d개: %+v", checked, res.Files)
	}
}

// TestHarnessSkillFilesMatchRepo는 harness check가 기본으로 점검하는 스킬 파일 목록이 install.sh가 설치하는
// 저장소의 skills/cos/*.md와 같은지 본다(상황별 절차 파일을 새로 나누고 목록에 넣지 않으면 여기서 실패한다).
func TestHarnessSkillFilesMatchRepo(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "skills", "cos", "*"))
	if err != nil {
		t.Fatal(err)
	}
	var repo []string
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			repo = append(repo, filepath.Base(p))
		}
	}
	sort.Strings(repo)
	want := append([]string(nil), cosSkillFiles...)
	sort.Strings(want)
	if !reflect.DeepEqual(repo, want) {
		t.Fatalf("skills/cos 파일 %v, harness check 대상 %v", repo, want)
	}
}

// TestHarnessCheck는 기본 대상(설치된 스킬·cos.local.md·설정 파일)과 --file 문서에서 없는 명령·플래그·설정 키를
// 파일·줄과 함께 보고하고, 파일을 고치지 않으며, 정상 문서는 경고 없이 끝나는지 본다.
func TestHarnessCheck(t *testing.T) {
	isolate(t)
	home := os.Getenv("HOME")
	skill := filepath.Join(home, "skills", "cos")
	t.Setenv("STEWARD_SKILL_DIR", skill)
	cfgDir := filepath.Join(home, "cfg")
	cfgPath := filepath.Join(cfgDir, "config.json")
	t.Setenv("STEWARD_CONFIG", cfgPath)
	for _, d := range []string{skill, cfgDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 아무 파일도 없으면 기본 대상은 건너뛰고 경고 없음.
	code, out, stderr := runApp("", "harness", "check")
	if code != exitOK || !strings.Contains(out, "건너뜀: "+filepath.Join(skill, "SKILL.md")+" (없음)") || !strings.HasSuffix(out, "경고 없음\n") {
		t.Fatalf("빈 환경 = %d %q %s", code, out, stderr)
	}

	skillText := "# cos\n\n- `steward worker add <slug> --cli <cli>`로 기록한다.\n- `steward worker spawn <slug>`로 띄운다.\n"
	localText := "## 로컬\n\n```sh\nsteward status --compact --verbose\n```\n설정 `maxWorkerz`를 4로 둔다.\n"
	cfgText := "{\n  \"maxWorkers\": 3,\n  \"maxWorkerz\": 4\n}\n"
	write(filepath.Join(skill, "SKILL.md"), skillText)
	handoffText := "# 인계\n\n저장한 뒤 `steward handoff check --strict`로 확인한다.\n"
	write(filepath.Join(skill, "handoff.md"), handoffText)
	write(filepath.Join(skill, "SKILL.md.bak.20260101000000"), skillText)
	write(filepath.Join(cfgDir, "cos.local.md"), localText)
	write(cfgPath, cfgText)
	extra := filepath.Join(home, "routing.md")
	write(extra, "배정: `steward route --task fix --live`\n")

	code, out, stderr = runApp("", "harness", "check", "--file", extra, "--json")
	if code != exitOK {
		t.Fatalf("code=%d %s", code, stderr)
	}
	var res harnessOutput
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	type key struct {
		file string
		line int
		kind string
	}
	var keys []key
	for _, f := range res.Findings {
		keys = append(keys, key{filepath.Base(f.File), f.Line, f.Kind})
	}
	want := []key{
		{"cos.local.md", 4, harness.KindUnknownFlag},
		{"cos.local.md", 6, harness.KindUnknownConfigRef},
		{"config.json", 3, harness.KindUnknownConfigKey},
		{"SKILL.md", 4, harness.KindUnknownCommand},
		{"handoff.md", 3, harness.KindUnknownFlag},
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].file+string(rune(keys[i].line)) < keys[j].file+string(rune(keys[j].line))
	})
	sort.Slice(want, func(i, j int) bool {
		return want[i].file+string(rune(want[i].line)) < want[j].file+string(rune(want[j].line))
	})
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("결과 = %+v\n%s", keys, out)
	}
	// 기본 대상은 분리된 스킬 파일 전부 + cos.local.md + 설정 파일이고, 백업 파일은 점검하지 않는다.
	if len(res.Files) != len(cosSkillFiles)+3 {
		t.Fatalf("대상 = %+v", res.Files)
	}
	for _, f := range res.Files {
		if strings.Contains(f.Path, ".bak.") {
			t.Fatalf("백업 파일을 점검함: %+v", f)
		}
	}

	// 사람용 출력은 파일:줄과 이유를 보인다.
	code, out, _ = runApp("", "harness", "check")
	if code != exitOK || !strings.Contains(out, "경고 5건") ||
		!strings.Contains(out, "점검: "+filepath.Join(skill, "handoff.md")) ||
		!strings.Contains(out, "건너뜀: "+filepath.Join(skill, "failure-recovery.md")+" (없음)") ||
		!strings.Contains(out, filepath.Join(skill, "SKILL.md")+":4: 없는 하위 명령 steward worker spawn") ||
		!strings.Contains(out, cfgPath+":3: steward가 모르는 설정 키 \"maxWorkerz\"") ||
		!strings.Contains(out, "steward status에 없는 플래그 --verbose") {
		t.Fatalf("출력 = %q", out)
	}

	// 읽기 전용: 파일 내용이 그대로다.
	for p, s := range map[string]string{filepath.Join(skill, "SKILL.md"): skillText, filepath.Join(skill, "handoff.md"): handoffText, filepath.Join(cfgDir, "cos.local.md"): localText, cfgPath: cfgText} {
		if b, _ := os.ReadFile(p); string(b) != s {
			t.Fatalf("%s가 바뀜", p)
		}
	}

	// 사용법 오류와 --file 대상이 없을 때의 실행 오류.
	if code, _, _ := runApp("", "harness"); code != exitUsage {
		t.Fatalf("하위 명령 없음 = %d", code)
	}
	if code, _, _ := runApp("", "harness", "check", "extra"); code != exitUsage {
		t.Fatalf("위치 인자 = %d", code)
	}
	if code, _, stderr := runApp("", "harness", "check", "--file", filepath.Join(home, "nope.md")); code != exitError || !strings.Contains(stderr, "nope.md") {
		t.Fatalf("없는 --file = %d %s", code, stderr)
	}
}
