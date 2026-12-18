#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
if [[ ! -f "$REPO_ROOT/go.mod" ]]; then
  echo "Cannot locate the repository root." >&2
  exit 1
fi

DEV_RUNTIME_ROOT="$REPO_ROOT/.dev-workspace/.dev-runtime"
BOX_ROOT="$DEV_RUNTIME_ROOT/eucli-box"
BOX_BIN="$BOX_ROOT/eucli-box"

if [[ ! -x "$BOX_BIN" ]]; then
  echo "eucli-box not found. Run prepare-dev-box.sh first." >&2
  exit 1
fi

# 本体自治：实例根由本体自己推导（本体与 data/、programs/ 平级），零传递定位信息。
# 钥匙由本体首次启动时自行生成并记录；端口以启动配置或服务画像为准（默认 8765）。
LAUNCH_PORT=8765
LAUNCH_FILE="$BOX_ROOT/launch.local.json"
if [[ -f "$LAUNCH_FILE" ]] && command -v python3 >/dev/null 2>&1; then
  PARSED_PORT="$(python3 -c '
import json, sys
try:
    with open(sys.argv[1], "r", encoding="utf-8") as f:
        data = json.load(f)
    port = data.get("port")
    if port is not None:
        print(port)
except Exception:
    pass
' "$LAUNCH_FILE" 2>/dev/null || true)"
  if [[ -n "$PARSED_PORT" ]]; then
    LAUNCH_PORT="$PARSED_PORT"
  fi
fi

echo ""
echo "Starting eucli-box (current source)..."
echo "    Expected address: http://127.0.0.1:$LAUNCH_PORT (see ready log for actual address)"
echo ""
echo "Open the client and enter the address + key on the connection screen."
echo "Press Ctrl+C to stop the box."
echo ""

cd "$REPO_ROOT"
exec "$BOX_BIN" "$@"
