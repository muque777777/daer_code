#!/usr/bin/env bash
# 本地编译 Nakama Go 插件
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUTPUT="${1:-${ROOT_DIR}/build/backend.so}"

mkdir -p "$(dirname "${OUTPUT}")"
cd "$ROOT_DIR"

CGO_ENABLED=1 go build --trimpath --buildmode=plugin -o "${OUTPUT}" ./cmd
echo "built: ${OUTPUT}"
