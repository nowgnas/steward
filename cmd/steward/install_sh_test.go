package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// installEnv는 공백이 든 임시 HOME·설치 폴더·스킬 폴더로 scripts/install.sh를 실행하는 함수를 돌려준다.
// date는 고정 시각을 찍는 가짜로 바꿔 같은 초의 재설치(백업 이름 충돌)를 재현한다.
func installEnv(t *testing.T) (run func(args ...string) (string, error), installDir, skillDir string) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go가 PATH에 없습니다")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/bin/sh", "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v %s", err, out)
	}
	base := filepath.Join(t.TempDir(), "with space")
	home := filepath.Join(base, "home dir")
	installDir = filepath.Join(base, "bin dir")
	skillDir = filepath.Join(home, ".claude", "skills", "cos")
	fake := filepath.Join(base, "fake bin")
	for _, d := range []string{home, fake} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeScript(t, fake, "date", `echo 20261222000000`)
	run = func(args ...string) (string, error) {
		cmd := exec.Command("/bin/sh", append([]string{script}, args...)...)
		cmd.Env = append(os.Environ(),
			"HOME="+home,
			"STEWARD_INSTALL_DIR="+installDir,
			"STEWARD_SKILL_DIR=",
			"STEWARD_CONFIG=",
			"XDG_CONFIG_HOME=",
			"PATH="+fake+string(os.PathListSeparator)+os.Getenv("PATH"),
		)
		cmd.Env = append(cmd.Env, goEnvKeep()...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	return run, installDir, skillDir
}

// goEnvKeep은 HOME을 바꿔도 go 빌드 캐시·모듈 캐시를 다시 받지 않도록 현재 값을 고정한다.
func goEnvKeep() []string {
	var env []string
	for _, k := range []string{"GOCACHE", "GOMODCACHE", "GOPATH"} {
		out, err := exec.Command("go", "env", k).Output()
		if err == nil && strings.TrimSpace(string(out)) != "" {
			env = append(env, k+"="+strings.TrimSpace(string(out)))
		}
	}
	return env
}

// TestInstallScriptBackupNoClobber는 공백 경로에서 설치되고, 같은 초에 재설치해도 기존 백업을 덮어쓰지 않고
// 번호를 붙인 새 백업을 만드는지 확인한다.
func TestInstallScriptBackupNoClobber(t *testing.T) {
	if testing.Short() {
		t.Skip("short: install.sh 빌드 생략")
	}
	run, installDir, skillDir := installEnv(t)
	skill := filepath.Join(skillDir, "SKILL.md")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	stamp := skill + ".bak.20261222000000"
	write(skill, "old-1")
	write(stamp, "precious")

	out, err := run()
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	for _, p := range []string{filepath.Join(installDir, "steward"), filepath.Join(installDir, "steward-open")} {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			t.Fatalf("%s가 일반 파일로 설치되지 않았습니다: %v", p, err)
		}
	}
	if got := read(stamp); got != "precious" {
		t.Fatalf("기존 백업을 덮어썼습니다: %q", got)
	}
	if got := read(stamp + ".1"); got != "old-1" {
		t.Fatalf("새 백업 .1 = %q\n%s", got, out)
	}
	if !strings.Contains(out, "백업했습니다: "+stamp+".1") {
		t.Fatalf("백업 경로 안내가 없습니다:\n%s", out)
	}

	// 같은 초에 다시 바뀐 파일을 설치하면 .2로 백업한다.
	write(skill, "old-2")
	if out, err := run(); err != nil {
		t.Fatalf("재설치: %v\n%s", err, out)
	}
	if read(stamp) != "precious" || read(stamp+".1") != "old-1" || read(stamp+".2") != "old-2" {
		t.Fatalf("백업이 보존되지 않았습니다: %q %q %q", read(stamp), read(stamp+".1"), read(stamp+".2"))
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "skills", "cos", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if read(skill) != string(src) {
		t.Fatal("SKILL.md가 새 내용으로 바뀌지 않았습니다")
	}
}

// TestInstallScriptRejectsDirTarget은 설치 대상이 디렉터리이거나 디렉터리를 가리키는 링크면 아무것도 바꾸지 않고
// 실패하는지 확인한다(mv가 그 안으로 옮기고 성공으로 보고하던 문제).
func TestInstallScriptRejectsDirTarget(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, installDir, skillDir string) string // 대상 경로를 돌려준다
	}{
		{"steward가 디렉터리", func(t *testing.T, installDir, _ string) string {
			p := filepath.Join(installDir, "steward")
			mustMkdir(t, p)
			return p
		}},
		{"steward-open이 디렉터리 링크", func(t *testing.T, installDir, _ string) string {
			mustMkdir(t, installDir)
			target := filepath.Join(filepath.Dir(installDir), "elsewhere dir")
			mustMkdir(t, target)
			p := filepath.Join(installDir, "steward-open")
			if err := os.Symlink(target, p); err != nil {
				t.Fatal(err)
			}
			return target
		}},
		{"SKILL.md가 디렉터리", func(t *testing.T, _, skillDir string) string {
			p := filepath.Join(skillDir, "SKILL.md")
			mustMkdir(t, p)
			return p
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run, installDir, skillDir := installEnv(t)
			dir := tc.setup(t, installDir, skillDir)
			for _, args := range [][]string{nil, {"--dry-run"}} {
				out, err := run(args...)
				if err == nil || !strings.Contains(out, "디렉터리") {
					t.Fatalf("%v: 실패해야 함 err=%v\n%s", args, err, out)
				}
				if strings.Contains(out, "설치했습니다") {
					t.Fatalf("%v: 일부를 설치했습니다:\n%s", args, out)
				}
			}
			if ents, err := os.ReadDir(dir); err != nil || len(ents) != 0 {
				t.Fatalf("대상 디렉터리 안에 무언가 옮겨졌습니다: %v %v", ents, err)
			}
			for _, p := range []string{filepath.Join(installDir, "steward"), filepath.Join(skillDir, "SKILL.md")} {
				if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
					t.Fatalf("실패했는데 %s를 설치했습니다", p)
				}
			}
		})
	}
}

// TestInstallScriptReinstallUnchanged는 같은 내용으로 다시 설치하면 스킬 파일마다 '변경 없음'으로 끝나고
// 백업 파일을 새로 만들거나 파일을 다시 쓰지 않는지 확인한다.
func TestInstallScriptReinstallUnchanged(t *testing.T) {
	if testing.Short() {
		t.Skip("short: install.sh 빌드 생략")
	}
	run, _, skillDir := installEnv(t)
	skill := filepath.Join(skillDir, "SKILL.md")
	if out, err := run(); err != nil {
		t.Fatalf("첫 설치: %v\n%s", err, out)
	}
	names := func() []string {
		t.Helper()
		ents, err := os.ReadDir(skillDir)
		if err != nil {
			t.Fatal(err)
		}
		var s []string
		for _, e := range ents {
			s = append(s, e.Name())
		}
		return s
	}
	before := names()
	fiBefore, err := os.Stat(skill)
	if err != nil {
		t.Fatal(err)
	}

	out, err := run()
	if err != nil {
		t.Fatalf("재설치: %v\n%s", err, out)
	}
	if !strings.Contains(out, "변경 없음: "+skill) {
		t.Fatalf("'변경 없음' 안내가 없습니다:\n%s", out)
	}
	if strings.Contains(out, "백업했습니다") || strings.Contains(out, "설치했습니다: "+skill) {
		t.Fatalf("같은 내용인데 백업·덮어쓰기를 했습니다:\n%s", out)
	}
	after := names()
	if strings.Join(before, "\n") != strings.Join(after, "\n") {
		t.Fatalf("스킬 폴더가 바뀌었습니다:\n전: %q\n후: %q", before, after)
	}
	for _, n := range after {
		if strings.Contains(n, ".bak.") {
			t.Fatalf("백업 파일이 생겼습니다: %s", n)
		}
	}
	fiAfter, err := os.Stat(skill)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(fiBefore, fiAfter) || !fiBefore.ModTime().Equal(fiAfter.ModTime()) {
		t.Fatal("같은 내용인데 SKILL.md를 다시 썼습니다")
	}
}

// TestInstallScriptAllSkillFiles는 skills/cos의 파일(본문과 분리된 상황별 절차 파일)을 모두 설치하고, 로컬 규칙은
// SKILL.md에만 덧붙이며, 내용이 다른 기존 절차 파일도 <파일>.bak.<시각>으로 백업한 뒤 덮어쓰는지 확인한다.
func TestInstallScriptAllSkillFiles(t *testing.T) {
	if testing.Short() {
		t.Skip("short: install.sh 빌드 생략")
	}
	run, _, skillDir := installEnv(t)
	home := filepath.Dir(filepath.Dir(filepath.Dir(skillDir)))
	rules := filepath.Join(home, ".config", "steward", "cos.local.md")
	mustMkdir(t, filepath.Dir(rules))
	mustMkdir(t, skillDir)
	if err := os.WriteFile(rules, []byte("- 로컬 규칙 한 줄\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(skillDir, "handoff.md")
	if err := os.WriteFile(old, []byte("old handoff"), 0o600); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join("..", "..", "skills", "cos")
	ents, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	if len(names) < 3 {
		t.Fatalf("skills/cos 파일이 너무 적습니다: %v", names)
	}

	out, err := run("--dry-run")
	if err != nil {
		t.Fatalf("dry-run: %v\n%s", err, out)
	}
	for _, n := range names {
		if !strings.Contains(out, filepath.Join(skillDir, n)) {
			t.Fatalf("dry-run에 %s가 없습니다:\n%s", n, out)
		}
	}
	if !strings.Contains(out, old+" (기존 파일 백업 후 덮어씀)") {
		t.Fatalf("dry-run에 백업 안내가 없습니다:\n%s", out)
	}

	if out, err = run(); err != nil {
		t.Fatalf("설치: %v\n%s", err, out)
	}
	for _, n := range names {
		src, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(skillDir, n))
		if err != nil {
			t.Fatalf("%s가 설치되지 않았습니다: %v\n%s", n, err, out)
		}
		if n == "SKILL.md" {
			if !strings.HasPrefix(string(got), string(src)) || !strings.HasSuffix(string(got), "- 로컬 규칙 한 줄\n") {
				t.Fatal("SKILL.md에 로컬 규칙이 덧붙지 않았습니다")
			}
			continue
		}
		if string(got) != string(src) {
			t.Fatalf("%s 내용이 원본과 다릅니다(로컬 규칙은 SKILL.md에만 붙어야 함)", n)
		}
	}
	bak := old + ".bak.20261222000000"
	if b, err := os.ReadFile(bak); err != nil || string(b) != "old handoff" || !strings.Contains(out, "백업했습니다: "+bak) {
		t.Fatalf("handoff.md 백업 = %q %v\n%s", b, err, out)
	}
}

func mustMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
}

// TestInstallScriptLocalRules는 설정 폴더의 cos.local.md가 있으면 설치하는 SKILL.md 끝에 덧붙이고(저장소 원본은
// 그대로), 내용이 같으면 '변경 없음'이며, 로컬 규칙이 바뀌면 백업 후 다시 덧붙이는지 확인한다.
func TestInstallScriptLocalRules(t *testing.T) {
	if testing.Short() {
		t.Skip("short: install.sh 빌드 생략")
	}
	run, _, skillDir := installEnv(t)
	home := filepath.Dir(filepath.Dir(filepath.Dir(skillDir)))
	rules := filepath.Join(home, ".config", "steward", "cos.local.md")
	mustMkdir(t, filepath.Dir(rules))
	if err := os.WriteFile(rules, []byte("- 보고는 영어로 한다.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "skills", "cos", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := run("--dry-run")
	if err != nil || !strings.Contains(out, "로컬 규칙 "+rules) {
		t.Fatalf("dry-run: %v\n%s", err, out)
	}
	if out, err := run(); err != nil || !strings.Contains(out, "로컬 규칙을 덧붙였습니다: "+rules) {
		t.Fatalf("설치: %v\n%s", err, out)
	}
	skill := filepath.Join(skillDir, "SKILL.md")
	got, err := os.ReadFile(skill)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), string(src)) || !strings.HasSuffix(string(got), "\n\n- 보고는 영어로 한다.\n") ||
		!strings.Contains(string(got), "## 로컬 규칙") {
		t.Fatalf("덧붙인 SKILL.md 끝:\n%s", string(got)[len(src)-20:])
	}
	if out, err := run(); err != nil || !strings.Contains(out, "변경 없음: "+skill) {
		t.Fatalf("재설치는 변경 없음이어야 함: %v\n%s", err, out)
	}
	if err := os.WriteFile(rules, []byte("- 보고는 한국어로 한다.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err != nil || !strings.Contains(out, "백업했습니다: ") {
		t.Fatalf("로컬 규칙 변경 후 재설치: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(skill); !strings.HasSuffix(string(got), "- 보고는 한국어로 한다.\n") {
		t.Fatalf("바뀐 로컬 규칙이 반영되지 않았습니다")
	}
	// 로컬 규칙이 디렉터리면 아무것도 바꾸지 않고 멈춘다.
	if err := os.Remove(rules); err != nil {
		t.Fatal(err)
	}
	mustMkdir(t, rules)
	if out, err := run(); err == nil || strings.Contains(out, "설치했습니다") {
		t.Fatalf("로컬 규칙이 디렉터리면 실패해야 함: %v\n%s", err, out)
	}
}
