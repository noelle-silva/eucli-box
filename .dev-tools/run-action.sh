#!/usr/bin/env bash
set -euo pipefail

# eucli-run.json 的 1:1 Linux 执行器：
# 直接读取仓库根 eucli-run.json（单一事实源），执行任意原子动作或组合动作（verify-static / verify-unit / verify-instances / verify-fast / verify-all）。
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
MANIFEST="$REPO_ROOT/eucli-run.json"

if [[ ! -f "$MANIFEST" ]]; then
  echo "找不到 eucli-run.json: $MANIFEST" >&2
  exit 1
fi

if [[ $# -lt 1 || "$1" == "-h" || "$1" == "--help" ]]; then
  cat <<'EOF'
用法：
  ./.dev-tools/run-action.sh --list
  ./.dev-tools/run-action.sh <action-name> [action-name...]

说明：
  读取仓库根目录 eucli-run.json 并按 Linux/macOS 原生方式执行对应动作（需本机安装 python3）。
  支持所有原子动作（如 atom-test-core / atom-test-devtools / atom-static-lint）
  以及所有组合动作（verify-static / verify-unit / verify-instances / verify-fast / verify-all）。
EOF
  exit 0
fi

if [[ "$1" == "--list" || "$1" == "-l" ]]; then
  python3 - "$MANIFEST" <<'PY'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    data = json.load(f)
for name in data.get("actions", {}):
    print(name)
PY
  exit 0
fi

# 使用 python3 递归展开 eucli-run.json 中的组合动作（原 pwsh @('a','b',...) 列表）并按顺序执行底层命令。
python3 - "$REPO_ROOT" "$MANIFEST" "$@" <<'PY'
import json, os, re, subprocess, sys

repo_root = sys.argv[1]
manifest_path = sys.argv[2]
requested = sys.argv[3:]

with open(manifest_path, "r", encoding="utf-8") as f:
    actions = json.load(f).get("actions", {})

def resolve_command(entry):
    if isinstance(entry, str):
        return entry
    if isinstance(entry, dict) and isinstance(entry.get("command"), str):
        return entry["command"]
    raise ValueError(f"unsupported action definition: {entry!r}")

def run_action(name, stack):
    if name in stack:
        raise RuntimeError(f"cyclic action reference: {' -> '.join(stack + [name])}")
    if name not in actions:
        raise KeyError(f"unknown action: {name}")
    cmd = resolve_command(actions[name]).strip()
    if cmd.startswith("pwsh ") and "@(" in cmd:
        match = re.search(r"@\(([^)]+)\)", cmd)
        if not match:
            raise RuntimeError(f"cannot parse composite action {name}: {cmd}")
        children = re.findall(r"'([^']+)'", match.group(1))
        if not children:
            raise RuntimeError(f"empty composite action {name}")
        print(f"==> [{name}] 组合动作：{', '.join(children)}", flush=True)
        for child in children:
            run_action(child, stack + [name])
        return
    print(f"==> [{name}] {cmd}", flush=True)
    result = subprocess.run(["bash", "-lc", cmd], cwd=repo_root)
    if result.returncode != 0:
        sys.exit(result.returncode)

try:
    for action_name in requested:
        run_action(action_name, [])
except Exception as exc:
    print(f"[FAIL] {exc}", file=sys.stderr)
    sys.exit(1)
PY
