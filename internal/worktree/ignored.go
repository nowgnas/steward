package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ignored 항목 분류. git worktree remove는 ignored 파일을 함께 지우므로, 정리 전에 무엇이 지워지는지
// 나눠 보이고 보존이 필요할 수 있는 산출물은 사람이 정할 때까지 지우지 않는다.
const (
	// IgnoredDisposable은 다시 만들 수 있는 의존성·캐시·빌드 결과다(node_modules/, *.pyc 등). 그대로 지운다.
	IgnoredDisposable = "disposable"
	// IgnoredArtifact는 보고서·로그 등 보존이 필요할 수 있는 산출물이다. --keep-artifacts(복사 후 삭제)나
	// --discard-ignored(삭제)를 줄 때만 정리한다.
	IgnoredArtifact = "artifact"
	// IgnoredSensitive는 이름으로 보아 비밀일 수 있는 파일이다(.env, *.pem 등). 내용은 읽거나 출력하지 않고
	// 복사하지도 않는다. --discard-ignored를 줄 때만 지운다.
	IgnoredSensitive = "sensitive"
)

// IgnoredEntry는 worktree의 ignored 항목 하나다. 폴더 전체가 ignored면 "dir/" 하나로 나온다.
// 산출물 폴더 안에서 찾은 비밀 후보 파일은 따로 sensitive 항목으로 더한다.
type IgnoredEntry struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// 보존 복사 한도. 넘으면 복사하지 않고 사람이 옮기도록 건너뛴다(상태 폴더가 커지지 않게).
var (
	maxKeepFiles       = 5000
	maxKeepBytes int64 = 256 << 20
	// maxScanEntries는 산출물 폴더를 훑는 최대 항목 수다(이름·크기만 보고 내용은 읽지 않음).
	maxScanEntries = 20000
	// afterKeepHook은 테스트가 보존 복사 직후(재확인 전)에 산출물을 바꿔 보는 자리다.
	afterKeepHook func(root string)
)

// defaultDisposableDirs는 다시 만들 수 있는 의존성·캐시 폴더 이름이다. 보고서가 들어 있을 수 있는
// build·dist·target·out 등은 넣지 않는다(설정 wtCleanDisposable로 더할 수 있음).
var defaultDisposableDirs = []string{
	"node_modules", ".gradle", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache", ".tox",
	".venv", "venv", ".next", ".nuxt", ".turbo", ".parcel-cache", ".cache", ".terraform", ".idea", "bin",
}

// defaultDisposableFiles는 다시 만들 수 있는 파일 이름 패턴이다.
var defaultDisposableFiles = []string{
	"*.pyc", "*.pyo", "*.class", "*.o", "*.a", "*.so", "*.dylib", "*.test", "*.exe", "*.swp", "*~",
	".DS_Store", "Thumbs.db",
}

// sensitivePatterns는 비밀일 수 있는 파일·폴더 이름 패턴이다(대소문자 무시).
var sensitivePatterns = []string{
	".env", ".env.*", "*.env", "*.pem", "*.key", "*.p12", "*.pfx", "*.jks", "*.keystore", "*.kdbx",
	"id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*", "*credential*", "*secret*",
	".npmrc", ".pypirc", ".netrc", ".git-credentials", "*.tfstate", "*.tfstate.*",
}

func matchAny(patterns []string, name string) bool {
	name = strings.ToLower(name)
	for _, p := range patterns {
		if ok, _ := filepath.Match(strings.ToLower(p), name); ok {
			return true
		}
	}
	return false
}

func isSensitiveName(name string) bool { return matchAny(sensitivePatterns, name) }

// classifyIgnored는 ignored 항목 경로(슬래시 구분, 폴더면 끝에 /)를 나눈다. 비밀 후보가 가장 우선이다.
func (m *Manager) classifyIgnored(p string) string {
	parts := strings.Split(strings.TrimSuffix(p, "/"), "/")
	for _, part := range parts {
		if isSensitiveName(part) {
			return IgnoredSensitive
		}
	}
	isDir := strings.HasSuffix(p, "/")
	for i, part := range parts {
		last := i == len(parts)-1
		if (!last || isDir) && (matchAny(defaultDisposableDirs, part) || matchAny(m.disposable, part)) {
			return IgnoredDisposable
		}
	}
	base := parts[len(parts)-1]
	if (!isDir && matchAny(defaultDisposableFiles, base)) || matchAny(m.disposable, base) || matchAny(m.disposable, strings.TrimSuffix(p, "/")) {
		return IgnoredDisposable
	}
	return IgnoredArtifact
}

// ignoredScan은 worktree의 ignored 항목과 산출물의 크기 요약이다.
type ignoredScan struct {
	entries []IgnoredEntry
	files   int   // 산출물의 일반 파일 수(비밀 후보 제외)
	bytes   int64 // 그 크기 합
	// problem은 산출물을 안전하게 복사할 수 없는 이유다(특수 파일·읽기 실패·한도 초과). 있으면 보존 복사를 하지 않는다.
	problem string
}

func (s ignoredScan) count(kind string) int {
	n := 0
	for _, e := range s.entries {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func (s ignoredScan) names(kind string) string {
	var out []string
	for _, e := range s.entries {
		if e.Kind == kind {
			out = append(out, e.Path)
		}
	}
	return listNames(out)
}

// listNames는 경로를 최대 5개까지 보이고 나머지는 개수로 줄인다. 제어 문자는 ?로 바꾼다.
func listNames(paths []string) string {
	const max = 5
	shown := paths
	if len(shown) > max {
		shown = shown[:max]
	}
	clean := make([]string, len(shown))
	for i, p := range shown {
		clean[i] = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
				return '?'
			}
			return r
		}, p)
	}
	s := strings.Join(clean, ", ")
	if len(paths) > max {
		s += fmt.Sprintf(" (+%d more)", len(paths)-max)
	}
	return s
}

// scanIgnored는 ignored 항목을 나열·분류하고, 산출물 폴더는 이름·크기만 훑어 비밀 후보와 복사 가능 여부를 본다.
// 파일 내용은 읽지 않는다. 심볼릭 링크는 따라가지 않는다. walk가 거짓이면 항목만 나열한다(정리 후보가 아닐 때).
func (m *Manager) scanIgnored(ctx context.Context, root string, walk bool) (ignoredScan, error) {
	// 폴더 전체가 ignored면 폴더 하나로 나오도록 --untracked-files=normal을 쓴다(node_modules/ 등을 파일마다 나열하지 않음).
	out, err := gitStatus(ctx, root, "--porcelain", "-z", "--ignored=traditional", "--untracked-files=normal")
	if err != nil {
		return ignoredScan{}, err
	}
	var s ignoredScan
	scanned := 0
	for _, rec := range strings.Split(out, "\x00") {
		p, ok := strings.CutPrefix(rec, "!! ")
		if !ok || p == "" {
			continue
		}
		kind := m.classifyIgnored(p)
		s.entries = append(s.entries, IgnoredEntry{Path: p, Kind: kind})
		// 앞 폴더에서 문제가 생겨도 나머지 산출물 폴더의 비밀 후보 이름은 계속 찾는다(dry-run 목록이 빠지지 않게).
		if !walk || kind != IgnoredArtifact {
			continue
		}
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(p, "/"))), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			scanned++
			if scanned > maxScanEntries {
				return fmt.Errorf("too many files (over %d)", maxScanEntries)
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if isSensitiveName(d.Name()) {
				suffix := ""
				if d.IsDir() {
					suffix = "/"
				}
				s.entries = append(s.entries, IgnoredEntry{Path: rel + suffix, Kind: IgnoredSensitive})
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			switch t := d.Type(); {
			case t.IsDir(), t&fs.ModeSymlink != 0:
				return nil
			case t.IsRegular():
				info, err := d.Info()
				if err != nil {
					return err
				}
				s.files++
				s.bytes += info.Size()
				return nil
			default:
				return fmt.Errorf("special file %s", rel)
			}
		})
		if err != nil && s.problem == "" {
			s.problem = "cannot check artifacts safely: " + err.Error()
		}
	}
	if s.problem == "" && (s.files > maxKeepFiles || s.bytes > maxKeepBytes) {
		s.problem = fmt.Sprintf("artifacts too large to copy (%d files, %s; limit %d files, %s) — move them yourself",
			s.files, humanBytes(s.bytes), maxKeepFiles, humanBytes(maxKeepBytes))
	}
	return s, nil
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// ignoredGate는 ignored 항목을 보고 이 worktree를 지워도 되는지 정한다. 지우면 사유에 덧붙일 말을,
// 지우지 않으면 skip 사유를 돌려준다.
func (m *Manager) ignoredGate(slug string, s ignoredScan, scanErr error, opts CleanOptions) (note string, skip string) {
	if scanErr != nil {
		// 열 수 없는 폴더는 안을 확인할 수 없고 git worktree remove도 비우지 못해 실패하므로 옵션과 관계없이 남긴다.
		// 권한을 대신 바꿔 지우지 않는다: 그 안에 무엇이(산출물·비밀 후보) 있는지 모른 채 지우게 된다.
		var unreadable *UnreadableDirsError
		if errors.As(scanErr, &unreadable) {
			return "", "skipped: cannot check artifacts safely: " + unreadable.Error()
		}
		if opts.DiscardIgnored {
			return " — could not list ignored files; deleting them anyway (--discard-ignored)", ""
		}
		return "", "skipped: could not list ignored files (" + scanErr.Error() + "); check them, then rerun with --discard-ignored to delete them"
	}
	if len(s.entries) == 0 {
		return "", ""
	}
	artifacts, sensitive, disposable := s.count(IgnoredArtifact), s.count(IgnoredSensitive), s.count(IgnoredDisposable)
	var parts []string
	if disposable > 0 {
		parts = append(parts, fmt.Sprintf("%d build/cache item(s) will be deleted (%s)", disposable, s.names(IgnoredDisposable)))
	}
	if artifacts == 0 && sensitive == 0 {
		return " — " + strings.Join(parts, "; "), ""
	}
	if opts.DiscardIgnored {
		if opts.KeepArtifacts && artifacts > 0 {
			if s.problem != "" {
				return "", "skipped: " + s.problem + " (or rerun with only --discard-ignored to delete them)"
			}
			parts = append(parts, fmt.Sprintf("%d artifact item(s) (%d files, %s) will be copied to %s first (%s)",
				artifacts, s.files, humanBytes(s.bytes), m.artifactsHint(slug), s.names(IgnoredArtifact)))
			if sensitive > 0 {
				parts = append(parts, fmt.Sprintf("%d sensitive item(s) will be deleted without copying (%s)", sensitive, s.names(IgnoredSensitive)))
			}
		} else {
			parts = append(parts, fmt.Sprintf("%d ignored item(s) will be deleted (--discard-ignored): %s",
				artifacts+sensitive, listNames(append(s.namesOf(IgnoredArtifact), s.namesOf(IgnoredSensitive)...))))
		}
		return " — " + strings.Join(parts, "; "), ""
	}
	if opts.KeepArtifacts {
		if sensitive > 0 {
			return "", fmt.Sprintf("skipped: sensitive-looking ignored files are never copied (%s) — add --discard-ignored to delete them, or move them yourself", s.names(IgnoredSensitive))
		}
		if s.problem != "" {
			return "", "skipped: " + s.problem + " (or rerun with --discard-ignored to delete them)"
		}
		parts = append(parts, fmt.Sprintf("%d artifact item(s) (%d files, %s) will be copied to %s first (%s)",
			artifacts, s.files, humanBytes(s.bytes), m.artifactsHint(slug), s.names(IgnoredArtifact)))
		return " — " + strings.Join(parts, "; "), ""
	}
	var keep []string
	if artifacts > 0 {
		keep = append(keep, fmt.Sprintf("artifacts %s", s.names(IgnoredArtifact)))
	}
	if sensitive > 0 {
		keep = append(keep, fmt.Sprintf("sensitive %s", s.names(IgnoredSensitive)))
	}
	return "", fmt.Sprintf("skipped: ignored files may need keeping (%s) — rerun with --keep-artifacts to copy artifacts to %s, or --discard-ignored to delete them",
		strings.Join(keep, "; "), m.artifactsHint(slug))
}

func (s ignoredScan) namesOf(kind string) []string {
	var out []string
	for _, e := range s.entries {
		if e.Kind == kind {
			out = append(out, e.Path)
		}
	}
	return out
}

func (m *Manager) artifactsHint(slug string) string {
	if m.stateDir == "" {
		return "<state>/artifacts/" + slug + "/"
	}
	return filepath.Join(m.stateDir, "artifacts", slug) + string(filepath.Separator)
}

// keepArtifacts는 산출물 항목을 상태 폴더 artifacts/<slug>/<UTC 시각>/ 아래에 같은 상대 경로로 복사한다.
// 비밀 후보는 복사하지 않는다. 심볼릭 링크는 따라가지 않고 링크로 다시 만든다. 이미 있는 경로는 덮어쓰지 않는다.
// 하나라도 실패하면 만든 복사본을 지우고 오류를 돌려준다(이때 worktree는 지우지 않는다).
func (m *Manager) keepArtifacts(root, slug string, s ignoredScan) (string, error) {
	if m.stateDir == "" {
		return "", errors.New("상태 폴더가 없어 산출물을 보존할 수 없습니다")
	}
	parent := filepath.Join(m.stateDir, "artifacts", slug)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	stamp := m.now().UTC().Format("20060102-150405")
	dest := ""
	for i := 0; i < 100; i++ {
		name := stamp
		if i > 0 {
			name = fmt.Sprintf("%s-%d", stamp, i+1)
		}
		cand := filepath.Join(parent, name)
		if err := os.Mkdir(cand, 0o700); err == nil {
			dest = cand
			break
		} else if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	if dest == "" {
		return "", errors.New("보존 폴더 이름을 정하지 못했습니다(이미 있는 이름이 너무 많음)")
	}
	files := 0
	var total int64
	err := func() error {
		for _, e := range s.entries {
			if e.Kind != IgnoredArtifact {
				continue
			}
			src := filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(e.Path, "/")))
			err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if isSensitiveName(d.Name()) {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				rel, err := filepath.Rel(root, path)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return fmt.Errorf("worktree 밖 경로: %s", path)
				}
				target := filepath.Join(dest, rel)
				if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
					return err
				}
				switch t := d.Type(); {
				case t.IsDir():
					if err := os.Mkdir(target, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
						return err
					}
					return nil
				case t&fs.ModeSymlink != 0:
					link, err := os.Readlink(path)
					if err != nil {
						return err
					}
					return os.Symlink(link, target)
				case t.IsRegular():
					files++
					if files > maxKeepFiles {
						return errors.New("복사 중 파일 수 한도를 넘었습니다(판단 이후 산출물이 늘어남)")
					}
					// 남은 한도만큼만 읽어, 판단 뒤 커졌거나 복사 중 자라는 파일이 상태 폴더를 한도 넘게 채우지 않게 한다.
					n, err := copyRegular(path, target, maxKeepBytes-total)
					total += n
					return err
				default:
					return fmt.Errorf("특수 파일은 복사하지 않습니다: %s", rel)
				}
			})
			if err != nil {
				return err
			}
		}
		return nil
	}()
	if err != nil {
		_ = os.RemoveAll(dest)
		return "", fmt.Errorf("산출물 보존 복사 실패(worktree는 지우지 않음): %w", err)
	}
	return dest, nil
}

// copyRegular는 심볼릭 링크를 따라가지 않고 일반 파일 하나를 새 파일(0600, 덮어쓰지 않음)로 복사한다.
// limit바이트를 넘게 읽게 되면 그 자리에서 멈추고 오류를 돌려준다.
func copyRegular(src, dst string, limit int64) (int64, error) {
	if limit < 0 {
		limit = 0
	}
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("일반 파일이 아닙니다: %s", src)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > limit {
		err = errors.New("복사 중 크기 한도를 넘었습니다(판단 이후 산출물이 커짐)")
	}
	if err == nil && n != info.Size() {
		err = fmt.Errorf("복사한 크기가 다릅니다: %s", src)
	}
	if err == nil {
		_ = os.Chtimes(dst, time.Now(), info.ModTime())
	}
	return n, err
}

// sameScan은 두 ignored 검사 결과의 항목·산출물 파일 수·크기가 같은지 본다(복사 중 바뀌었는지 확인).
func sameScan(a, b ignoredScan) bool {
	if a.files != b.files || a.bytes != b.bytes || a.problem != b.problem || len(a.entries) != len(b.entries) {
		return false
	}
	for i := range a.entries {
		if a.entries[i] != b.entries[i] {
			return false
		}
	}
	return true
}
