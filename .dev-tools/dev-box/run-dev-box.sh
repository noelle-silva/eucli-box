#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
"$SCRIPT_DIR/prepare-dev-box.sh" "$@"
exec "$SCRIPT_DIR/start-dev-box.sh" "$@"
