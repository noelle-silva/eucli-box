#!/usr/bin/env bash
set -euo pipefail

# Build command-analyzer release binary into the development runtime slot (1:1 Linux mirror of build.cmd).
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../../.." && pwd)"

if [[ ! -f "$REPO/go.mod" ]]; then
  echo "FAIL: repo root not found from $HERE" >&2
  exit 1
fi

VER="0.1.0"
SLOT=".dev-workspace/.dev-tools-runtime/shell-command-analyzer/$VER"
mkdir -p "$REPO/$SLOT"

export CARGO_TARGET_DIR="$REPO/.dev-workspace/ca-target"
cargo build --release --manifest-path "$REPO/tools/shell_command/analyzer/Cargo.toml"

PRODUCT="$CARGO_TARGET_DIR/release/command-analyzer"
if [[ ! -f "$PRODUCT" ]]; then
  echo "FAIL: build product missing" >&2
  exit 1
fi

cp -f "$PRODUCT" "$REPO/$SLOT/command-analyzer"
chmod +x "$REPO/$SLOT/command-analyzer"
echo "OK: command-analyzer $VER ready at $SLOT/command-analyzer"
