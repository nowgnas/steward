#!/bin/sh
# steward를 로컬에서 빌드해 설치한다(macOS·Linux). 터미널 실행 도우미 steward-open(zsh)도 함께 설치한다.
# 설치 위치: ${STEWARD_INSTALL_DIR:-$HOME/.local/bin}/steward, .../steward-open
set -eu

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

if ! command -v go >/dev/null 2>&1; then
  echo "steward 설치: Go가 설치되어 있지 않습니다." >&2
  echo "  macOS: brew install go" >&2
  echo "  Linux: https://go.dev/doc/install 안내를 따라 설치한 뒤 PATH에 추가하세요." >&2
  exit 1
fi

root=$(cd "$(dirname "$0")/.." && pwd)
install_dir=${STEWARD_INSTALL_DIR:-"$HOME/.local/bin"}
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
