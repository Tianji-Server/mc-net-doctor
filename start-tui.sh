#!/usr/bin/env bash
# MC Net Doctor — TUI 独立调试启动脚本 (Linux / macOS)
# 用法示例:
#   ./start-tui.sh
#   ./start-tui.sh -host play.example.com -auto
#   ./start-tui.sh --rebuild -host 59.110.156.10 -port 25565 -frp-port 443

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TUI_DIR="$ROOT_DIR/cmd/tui"
CACHE_DIR="$ROOT_DIR/.mc-net-doctor/bin"
BIN_PATH="$CACHE_DIR/mc-net-doctor-tui"

FORCE_REBUILD=0
PASS_ARGS=()
for arg in "$@"; do
  if [[ "$arg" == "--rebuild" || "$arg" == "-rebuild" ]]; then
    FORCE_REBUILD=1
  else
    PASS_ARGS+=("$arg")
  fi
done

if ! command -v go >/dev/null 2>&1; then
  echo "[错误] 未找到 Go 环境，请先安装 Go 1.24+ 并确保 go 在 PATH 中。" >&2
  exit 1
fi

NEED_BUILD=0
if [[ "$FORCE_REBUILD" -eq 1 || ! -x "$BIN_PATH" ]]; then
  NEED_BUILD=1
else
  if [[ -n "$(find "$ROOT_DIR/doctor" "$TUI_DIR" -type f \( -name '*.go' -o -name 'go.mod' -o -name 'go.sum' \) -newer "$BIN_PATH" -print -quit)" ]]; then
    NEED_BUILD=1
  fi
fi

if [[ "$NEED_BUILD" -eq 1 ]]; then
  mkdir -p "$CACHE_DIR"
  echo "◆ 正在编译 MC Net Doctor TUI 调试缓存..."
  (cd "$TUI_DIR" && go build -o "$BIN_PATH" .)
fi

cd "$ROOT_DIR"
exec "$BIN_PATH" "${PASS_ARGS[@]}"
