#!/usr/bin/env bash
# proto 一致性校验：比较 daer_code/api/proto 与 web-client/proto 的 .proto 文件。
#
# 用法:
#   ./scripts/check-proto-sync.sh          # 只校验，不一致时退出码 1
#   ./scripts/check-proto-sync.sh --fix    # 以 api/proto 为准同步到 web-client/proto
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC="$ROOT/api/proto"
DST="$(dirname "$ROOT")/web-client/proto"
MODE="${1:-check}"
FAIL=0

usage() {
  sed -n '2,6p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

list_proto() {
  local dir="$1"
  (cd "$dir" && for f in *.proto; do [[ -e "$f" ]] && printf '%s\n' "$f"; done | LC_ALL=C sort)
}

in_list() {
  local needle="$1" list="$2"
  printf '%s\n' "$list" | grep -qxF "$needle"
}

require_dirs() {
  local dir
  for dir in "$SRC" "$DST"; do
    if [[ ! -d "$dir" ]]; then
      echo "缺少 proto 目录: $dir" >&2
      echo "该脚本需在完整工作区中运行（daer_code 与 web-client 同级）。" >&2
      exit 2
    fi
  done
}

check() {
  local name total
  while IFS= read -r name; do
    [[ -z "$name" ]] && continue
    if ! in_list "$name" "$DST_LIST"; then
      echo "缺失: web-client/proto/$name"
      FAIL=1
      continue
    fi
    if ! cmp -s "$SRC/$name" "$DST/$name"; then
      echo "不一致: $name"
      diff -u "$SRC/$name" "$DST/$name" | sed -n '1,20p' || true
      FAIL=1
    fi
  done <<< "$SRC_LIST"

  while IFS= read -r name; do
    [[ -z "$name" ]] && continue
    if ! in_list "$name" "$SRC_LIST"; then
      echo "多余: web-client/proto/$name（后端 api/proto 中不存在）"
      FAIL=1
    fi
  done <<< "$DST_LIST"

  if [[ "$FAIL" -ne 0 ]]; then
    echo "proto 不一致；如需以后端为准同步，执行: $0 --fix" >&2
    return 1
  fi

  total="$(printf '%s\n' "$SRC_LIST" | sed '/^$/d' | wc -l | tr -d ' ')"
  echo "proto 一致：$total 个文件"
}

fix() {
  local name changed=0
  while IFS= read -r name; do
    [[ -z "$name" ]] && continue
    if [[ ! -e "$DST/$name" ]] || ! cmp -s "$SRC/$name" "$DST/$name"; then
      cp "$SRC/$name" "$DST/$name"
      echo "已同步: $name"
      changed=1
    fi
  done <<< "$SRC_LIST"

  if [[ "$changed" -eq 0 ]]; then
    echo "无需同步"
  fi

  DST_LIST="$(list_proto "$DST")"
  check
}

case "$MODE" in
  check|"")
    require_dirs
    SRC_LIST="$(list_proto "$SRC")"
    DST_LIST="$(list_proto "$DST")"
    check
    ;;
  --fix|fix)
    require_dirs
    SRC_LIST="$(list_proto "$SRC")"
    DST_LIST="$(list_proto "$DST")"
    fix
    ;;
  -h|--help)
    usage
    ;;
  *)
    echo "未知参数: $MODE" >&2
    usage
    exit 2
    ;;
esac
