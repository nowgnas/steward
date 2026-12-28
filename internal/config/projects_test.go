package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectsValid(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	t.Setenv("STEWARD_STATE_DIR", filepath.Join(home, "state"))
	writeConfig(t, `{"projects": [{"id": "app", "path": "~/src/app"}, {"id": "lib-2", "path": "`+filepath.Join(home, "src", "lib")+`"}]}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Projects) != 2 || cfg.Projects[0].Path != filepath.Join(home, "src", "app") {
		t.Fatalf("projects = %+v", cfg.Projects)
	}
	if p, ok := cfg.Project("lib-2"); !ok || p.Path != filepath.Join(home, "src", "lib") {
		t.Fatalf("Project(lib-2) = %+v %v", p, ok)
	}
	if _, ok := cfg.Project("none"); ok {
		t.Fatal("없는 id를 찾음")
	}
	if got := ProjectNotesDir(cfg.StateDir, "app"); got != filepath.Join(home, "state", "notes", "_projects", "app") {
		t.Fatalf("ProjectNotesDir = %s", got)
	}
}

// 등록이 없어도, 경로가 아직 없어도 설정은 읽힌다(없는 저장소 때문에 hook이 모든 도구를 막지 않게).
func TestProjectsMissingPathIsNotConfigError(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	writeConfig(t, `{"projects": [{"id": "gone", "path": "/no/such/repo"}]}`)
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}

func TestProjectsInvalid(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	state := filepath.Join(home, "state")
	t.Setenv("STEWARD_STATE_DIR", state)
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, body, want string }{
		{"빈 id", `[{"id": "", "path": "/src/a"}]`, "projects[0].id"},
		{"대문자 id", `[{"id": "App", "path": "/src/a"}]`, "projects[0].id"},
		{"밑줄로 시작", `[{"id": "_session", "path": "/src/a"}]`, "projects[0].id"},
		{"중복 id", `[{"id": "a", "path": "/src/a"}, {"id": "a", "path": "/src/b"}]`, "중복"},
		{"빈 경로", `[{"id": "a", "path": ""}]`, "비어 있습니다"},
		{"상대 경로", `[{"id": "a", "path": "src/a"}]`, "절대 경로"},
		{"루트", `[{"id": "a", "path": "/"}]`, "파일시스템 루트"},
		{"홈", `[{"id": "a", "path": "~"}]`, "홈 디렉토리"},
		{"같은 경로", `[{"id": "a", "path": "/src/a"}, {"id": "b", "path": "/src/a/"}]`, "겹칩니다"},
		{"중첩", `[{"id": "a", "path": "/src/a"}, {"id": "b", "path": "/src/a/sub"}]`, "겹칩니다"},
		{"상태 폴더 안", `[{"id": "a", "path": "` + filepath.Join(state, "notes", "x") + `"}]`, "상태 폴더"},
		{"홈 아래 다른 폴더", `[{"id": "a", "path": "` + filepath.Join(home, "x") + `"}]`, ""},
		{"모르는 키", `[{"id": "a", "path": "/src/a", "write": ["docs"]}]`, "write"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := writeConfig(t, `{"projects": `+c.body+`}`)
			_, err := Load()
			if c.want == "" {
				// 상태 폴더와 겹치지 않는 홈 아래 폴더는 받는다.
				if err != nil {
					t.Fatalf("오류가 없어야 함: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q (%s)", err, c.want, p)
			}
		})
	}
	// 상태 폴더 상위를 등록하면 오류(관리 세션 CLI 작업 폴더가 상태 기록까지 덮음).
	writeConfig(t, `{"projects": [{"id": "a", "path": "`+home+`/"}]}`)
	if _, err := Load(); err == nil {
		t.Fatal("홈(상태 폴더 상위)을 받음")
	}
	t.Setenv("STEWARD_STATE_DIR", filepath.Join(home, "work", "state"))
	writeConfig(t, `{"projects": [{"id": "a", "path": "`+filepath.Join(home, "work")+`"}]}`)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "상태 폴더") {
		t.Fatalf("상태 폴더를 덮는 프로젝트: %v", err)
	}
	// 설정 폴더와 겹치는 프로젝트도 오류.
	cfgPath := writeConfig(t, `{}`)
	writeConfig(t, `{"projects": [{"id": "a", "path": "`+filepath.Dir(cfgPath)+`"}]}`)
	body, _ := os.ReadFile(os.Getenv("STEWARD_CONFIG"))
	if err := os.WriteFile(cfgPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfgPath)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "설정 폴더(") {
		t.Fatalf("설정 폴더를 덮는 프로젝트: %v", err)
	}
}

func TestProjectTaskWritePaths(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	writeConfig(t, `{"projects": [{"id": "a", "path": "/src/a", "taskWritePaths": ["docs/generated", "out"]}]}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Projects[0].TaskWriteRoots(); len(got) != 2 || got[0] != "/src/a/docs/generated" {
		t.Fatalf("TaskWriteRoots = %v", got)
	}
	for _, bad := range []string{`""`, `"."`, `"/abs"`, `"~/x"`, `"a/../b"`, `"a/"`, `".git"`, `"x/.git/hooks"`, `" x"`, `"a\\b"`} {
		writeConfig(t, `{"projects": [{"id": "a", "path": "/src/a", "taskWritePaths": [`+bad+`]}]}`)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "taskWritePaths[0]") {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}
