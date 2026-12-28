package config

import (
	"fmt"
	"path/filepath"
	"regexp"
)

// ProjectNotesDirName은 메모 폴더 안에서 프로젝트별 관리 산출물을 두는 폴더 이름이다.
// 워커 slug 폴더(notes/<slug>/)와 겹치지 않게 밑줄로 시작한다(notes/_session/과 같은 방식).
const ProjectNotesDirName = "_projects"

// Project는 사용자가 등록한 프로젝트 하나다. ID는 관리 산출물 폴더 이름과 명령 인자로 쓰고,
// Path는 저장소 루트(절대 경로나 ~/로 시작하는 경로)다.
type Project struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

var projectIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ProjectNotesDir은 프로젝트 id의 관리 산출물 폴더(notes/_projects/<id>)다.
func ProjectNotesDir(stateDir, id string) string {
	if stateDir == "" {
		return ""
	}
	return filepath.Join(NotesDir(stateDir), ProjectNotesDirName, id)
}

// normalizeProjects는 projects 항목을 검사하고 경로를 정리한다. 경로가 지금 있는지는 보지 않는다
// (잠시 없는 저장소 때문에 hook이 모든 도구를 막지 않게). 있는지는 project doctor와 launch-args가 확인한다.
// 등록한 루트는 관리 세션 CLI의 작업 폴더가 되므로, 루트·홈 전체나 설정 폴더·상태 폴더와 겹치는 경로는 받지 않는다.
func (c *Config) normalizeProjects(configPath string) error {
	configDir := ""
	if configPath != "" {
		configDir = filepath.Dir(resolveExisting(filepath.Clean(configPath)))
	}
	state := resolveExisting(c.StateDir)
	ids := map[string]bool{}
	var roots []string
	for i := range c.Projects {
		p := &c.Projects[i]
		key := fmt.Sprintf("projects[%d]", i)
		if !projectIDPattern.MatchString(p.ID) {
			return fmt.Errorf("%s.id는 영문 소문자·숫자·하이픈(첫 글자는 영문 소문자·숫자, 63자 이하)이어야 합니다: %q", key, p.ID)
		}
		if ids[p.ID] {
			return fmt.Errorf("%s.id %q가 중복됩니다", key, p.ID)
		}
		ids[p.ID] = true
		if p.Path == "" {
			return fmt.Errorf("%s.path가 비어 있습니다", key)
		}
		dir, err := absPath(key+".path", p.Path)
		if err != nil {
			return err
		}
		if err := rejectBroadRoot(key+".path", dir); err != nil {
			return err
		}
		root := resolveExisting(dir)
		// 설정 폴더를 품은 루트는 관리 세션 CLI 작업 폴더가 설정(hook 설정 포함)까지 덮는다. 설정 폴더 아래의
		// 프로젝트는 부모를 넓히지 않으므로 받는다(STEWARD_CONFIG=~/config.json처럼 설정 폴더가 넓을 수 있음).
		if configDir != "" && within(root, configDir) {
			return fmt.Errorf("%s.path(%s)가 설정 폴더(%s)를 덮습니다", key, p.Path, configDir)
		}
		if within(root, state) || within(state, root) {
			return fmt.Errorf("%s.path(%s)가 상태 폴더(%s)와 겹칩니다", key, p.Path, c.StateDir)
		}
		for j, other := range roots {
			if within(other, root) || within(root, other) {
				return fmt.Errorf("%s.path(%s)가 projects[%d].path와 같거나 겹칩니다(프로젝트는 서로 다른 저장소 루트여야 합니다)", key, p.Path, j)
			}
		}
		roots = append(roots, root)
		p.Path = dir
	}
	return nil
}

// Project는 id로 등록된 프로젝트를 찾는다.
func (c Config) Project(id string) (Project, bool) {
	for _, p := range c.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

// ExpandHome은 셸처럼 맨 앞의 ~ 또는 ~/를 홈 디렉토리로 바꾼다. 그 밖의 경로는 그대로 돌려준다.
// ~user 형식은 풀지 않는다(호출부가 상대 경로나 오류로 다룸).
func ExpandHome(p string) (string, error) { return expandPath(p) }
