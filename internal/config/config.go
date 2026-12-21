// Package config는 steward 설정 파일을 읽고 상태·설정 경로를 해결한다.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// DefaultMaxWorkers는 동시에 돌릴 워커 수의 기본값이다.
const DefaultMaxWorkers = 3

// Config는 steward 설정이다. 경로 값은 절대 경로이거나 `~/`로 시작해야 한다.
type Config struct {
	StateDir            string   `json:"stateDir,omitempty"`
	WorktreeDir         string   `json:"worktreeDir,omitempty"`
	MaxWorkers          int      `json:"maxWorkers,omitempty"`
	AllowedTools        []string `json:"allowedTools,omitempty"`
	AllowedWritePaths   []string `json:"allowedWritePaths,omitempty"`
	AllowedBashPrefixes []string `json:"allowedBashPrefixes,omitempty"`
}

// ResolveConfigPath는 STEWARD_CONFIG → $XDG_CONFIG_HOME/steward/config.json →
// ~/.config/steward/config.json 순서로 설정 파일 경로를 정한다.
// macOS도 Linux와 같은 경로를 쓰도록 os.UserConfigDir는 쓰지 않는다.
func ResolveConfigPath() (string, error) {
	if p := os.Getenv("STEWARD_CONFIG"); p != "" {
		return envAbsPath("STEWARD_CONFIG", p)
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "steward", "config.json"), nil
	}
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "steward", "config.json"), nil
}

// ResolveStateDir는 STEWARD_STATE_DIR → $XDG_STATE_HOME/steward →
// ~/.local/state/steward 순서로 상태 폴더를 정한다.
func ResolveStateDir() (string, error) {
	if p := os.Getenv("STEWARD_STATE_DIR"); p != "" {
		return envAbsPath("STEWARD_STATE_DIR", p)
	}
	if x := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "steward"), nil
	}
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "steward"), nil
}

// Load는 설정 파일을 읽는다. 파일이 없으면 기본값을 돌려주고,
// 파일이 있는데 읽거나 해석할 수 없으면 오류를 돌려준다(hook은 이 오류로 차단한다).
func Load() (Config, error) {
	path, err := ResolveConfigPath()
	if err != nil {
		return Config{}, err
	}
	return LoadFile(path)
}

// LoadFile은 지정한 경로의 설정 파일을 읽는다. 규칙은 Load와 같다.
func LoadFile(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return Config{}, fmt.Errorf("설정 파일을 읽을 수 없습니다(%s): %w", path, err)
	default:
		dec := json.NewDecoder(bytes.NewReader(data))
		// 키 오타가 조용히 무시되면 허용 목록이 기대와 달라지므로 모르는 키는 오류로 본다.
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return Config{}, fmt.Errorf("설정 파일 형식이 잘못되었습니다(%s): %w", path, err)
		}
		var extra any
		if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
			return Config{}, fmt.Errorf("설정 파일 형식이 잘못되었습니다(%s): JSON 뒤에 불필요한 내용이 있습니다", path)
		}
	}
	if err := cfg.normalize(); err != nil {
		return Config{}, fmt.Errorf("설정 값이 잘못되었습니다(%s): %w", path, err)
	}
	return cfg, nil
}

// normalize는 기본값을 채우고 경로를 절대 경로로 정리한다.
// 상태 폴더는 STEWARD_STATE_DIR 환경 변수가 설정 파일 값보다 우선한다.
func (c *Config) normalize() error {
	if c.MaxWorkers == 0 {
		c.MaxWorkers = DefaultMaxWorkers
	}
	if c.MaxWorkers < 1 {
		return fmt.Errorf("maxWorkers는 1 이상이어야 합니다: %d", c.MaxWorkers)
	}

	switch {
	case os.Getenv("STEWARD_STATE_DIR") != "" || c.StateDir == "":
		dir, err := ResolveStateDir()
		if err != nil {
			return err
		}
		c.StateDir = dir
	default:
		dir, err := absPath("stateDir", c.StateDir)
		if err != nil {
			return err
		}
		c.StateDir = dir
	}

	if c.WorktreeDir != "" {
		dir, err := absPath("worktreeDir", c.WorktreeDir)
		if err != nil {
			return err
		}
		c.WorktreeDir = dir
	}

	for i, p := range c.AllowedWritePaths {
		dir, err := absPath("allowedWritePaths", p)
		if err != nil {
			return err
		}
		c.AllowedWritePaths[i] = dir
	}

	// 루트나 홈 전체를 쓰기 허용 루트로 두면 hook이 사실상 모든 쓰기를 허용한다.
	if err := rejectBroadRoot("stateDir", c.StateDir); err != nil {
		return err
	}
	for _, p := range c.AllowedWritePaths {
		if err := rejectBroadRoot("allowedWritePaths", p); err != nil {
			return err
		}
	}

	for _, t := range c.AllowedTools {
		if judgedTools[t] {
			return fmt.Errorf("allowedTools에 %s를 넣을 수 없습니다(hook 판정을 건너뛰게 됩니다)", t)
		}
	}
	return nil
}

// judgedTools는 hook이 입력을 직접 판정하는 도구다. allowedTools로 통째로 허용하면 판정이 우회된다.
var judgedTools = map[string]bool{
	"Bash": true, "Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true,
}

func rejectBroadRoot(key, p string) error {
	clean := filepath.Clean(p)
	if clean == string(filepath.Separator) {
		return fmt.Errorf("%s에 파일시스템 루트를 쓸 수 없습니다: %q", key, p)
	}
	home, err := homeDir()
	if err != nil {
		return err
	}
	if clean == filepath.Clean(home) {
		return fmt.Errorf("%s에 홈 디렉토리 자체를 쓸 수 없습니다: %q", key, p)
	}
	return nil
}

// envAbsPath는 환경 변수로 받은 경로를 펼치고, 상대 경로면 오류를 돌려준다.
// 상대 경로는 hook을 실행하는 cwd에 따라 다른 곳을 가리키게 된다.
func envAbsPath(key, p string) (string, error) {
	expanded, err := expandPath(p)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("%s는 절대 경로나 ~/로 시작하는 경로여야 합니다: %q", key, p)
	}
	return expanded, nil
}

func absPath(key, p string) (string, error) {
	expanded, err := expandPath(p)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expanded) {
		return "", fmt.Errorf("%s는 절대 경로나 ~/로 시작하는 경로여야 합니다: %q", key, p)
	}
	return filepath.Clean(expanded), nil
}

func expandPath(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
}

func homeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("홈 디렉토리를 찾을 수 없습니다: %v", err)
	}
	return home, nil
}
