#!/bin/sh
# steward를 로컬에서 빌드해 설치한다(macOS·Linux). 터미널 실행 도우미 steward-open(zsh)과 Claude Code 스킬 cos도 함께 설치한다.
# 설치 위치: ${STEWARD_INSTALL_DIR:-$HOME/.local/bin}/steward, .../steward-open
#            ${STEWARD_SKILL_DIR:-$HOME/.claude/skills/cos}/SKILL.md (내용이 다른 기존 파일은 <파일>.bak.<시각>으로 백업 후 덮어씀)
# 사용법: install.sh [--dry-run]   --dry-run이면 아무것도 빌드·쓰지 않고 설치 대상 경로만 출력한다.
set -eu

dry_run=0
for arg in "$@"; do
  case "$arg" in
    --dry-run | -n) dry_run=1 ;;
    -h | --help)
      echo "사용법: $0 [--dry-run]"
      exit 0
      ;;
    *) echo "steward 설치: 알 수 없는 인자입니다: $arg (사용법: $0 [--dry-run])" >&2; exit 2 ;;
  esac
done

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) echo "steward 설치: 지원하지 않는 OS입니다: $(uname -s) (macOS·Linux만 지원)" >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "steward 설치: 지원하지 않는 아키텍처입니다: $(uname -m) (amd64·arm64만 지원)" >&2; exit 1 ;;
esac

root=$(cd "$(dirname "$0")/.." && pwd)
install_dir=${STEWARD_INSTALL_DIR:-"$HOME/.local/bin"}
skill_src="$root/skills/cos"
skill_dir=${STEWARD_SKILL_DIR:-"$HOME/.claude/skills/cos"}

if [ "$dry_run" -eq 1 ]; then
  echo "steward 설치(dry-run): 아무것도 쓰지 않습니다. 설치 대상:"
  echo "  $install_dir/steward"
  echo "  $install_dir/steward-open"
  for f in "$skill_src"/*; do
    [ -f "$f" ] || continue
    dst="$skill_dir/$(basename "$f")"
    if [ -f "$dst" ] && ! cmp -s "$f" "$dst"; then
      echo "  $dst (기존 파일 백업 후 덮어씀)"
    else
      echo "  $dst"
    fi
  done
  exit 0
fi

if ! command -v go >/dev/null 2>&1; then
  echo "steward 설치: Go가 설치되어 있지 않습니다." >&2
  echo "  macOS: brew install go" >&2
  echo "  Linux: https://go.dev/doc/install 안내를 따라 설치한 뒤 PATH에 추가하세요." >&2
  exit 1
fi

version=$(git -C "$root" describe --tags --always --dirty 2>/dev/null || echo dev)

echo "steward 빌드: $os/$arch ($version)"
mkdir -p "$install_dir"
tmp=$(mktemp "$install_dir/.steward.XXXXXX")
tmp_open=$(mktemp "$install_dir/.steward-open.XXXXXX")
trap 'rm -f "$tmp" "$tmp_open"' EXIT INT TERM

(cd "$root" && GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$tmp" ./cmd/steward)
chmod 0755 "$tmp"
cp "$root/scripts/steward-open" "$tmp_open"
chmod 0755 "$tmp_open"
mv -f "$tmp" "$install_dir/steward"
mv -f "$tmp_open" "$install_dir/steward-open"
trap - EXIT INT TERM

echo "설치했습니다: $install_dir/steward"
echo "설치했습니다: $install_dir/steward-open"

# 스킬 설치: 백업 파일은 SKILL.md가 아닌 이름으로 같은 폴더에 두어 스킬로 다시 읽히지 않게 한다.
mkdir -p "$skill_dir"
stamp=$(date +%Y%m%d%H%M%S)
for f in "$skill_src"/*; do
  [ -f "$f" ] || continue
  dst="$skill_dir/$(basename "$f")"
  if [ -f "$dst" ]; then
    if cmp -s "$f" "$dst"; then
      echo "변경 없음: $dst"
      continue
    fi
    cp -p "$dst" "$dst.bak.$stamp"
    echo "백업했습니다: $dst.bak.$stamp"
  fi
  tmp_skill=$(mktemp "$skill_dir/.skill.XXXXXX")
  cp "$f" "$tmp_skill"
  chmod 0644 "$tmp_skill"
  mv -f "$tmp_skill" "$dst"
  echo "설치했습니다: $dst"
done

"$install_dir/steward" version
if ! command -v zsh >/dev/null 2>&1; then
  echo "참고: steward-open은 zsh 스크립트입니다. zsh가 없으면 실행되지 않습니다(steward 본체는 상관없음)." >&2
fi

case ":$PATH:" in
  *":$install_dir:"*) ;;
  *)
    echo ""
    echo "$install_dir 가 PATH에 없습니다. 셸 설정 파일(~/.zshrc, ~/.bashrc 등)에 아래 줄을 추가하세요:"
    echo "  export PATH=\"$install_dir:\$PATH\""
    ;;
esac
