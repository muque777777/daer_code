#!/usr/bin/env bash
# 本地/单机日志轮转：按大小切分 run/logs/*.log 并压缩，保留最近 N 份。
#
# 采用 copytruncate：先压缩副本再把原文件截断为 0，进程持有的 fd 可继续追加，
# 因此无需重启应用或向 nginx 发送 reopen 信号。
#
# 用法：
#   ./scripts/rotate-logs.sh              # 由 stack-up.sh 启动时调用
#   */10 * * * * /path/to/scripts/rotate-logs.sh >/dev/null 2>&1   # 长期运行建议加 cron
#
# 可调环境变量：
#   DAER_LOG_MAX_BYTES  单个日志超过该字节数时轮转，默认 50MB
#   DAER_LOG_KEEP       每种日志保留的归档份数，默认 5
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
LOG_DIR="${1:-$ROOT/run/logs}"
MAX_BYTES="${DAER_LOG_MAX_BYTES:-52428800}"
KEEP="${DAER_LOG_KEEP:-5}"

[[ -d "$LOG_DIR" ]] || exit 0

rotate_one() {
  local file="$1" base size ts gz old count
  [[ -f "$file" ]] || return 0
  size="$(wc -c <"$file" | tr -d ' ')"
  (( size >= MAX_BYTES )) || return 0

  base="$(basename "$file")"
  ts="$(date +%Y%m%d-%H%M%S)"
  gz="$LOG_DIR/${base}.${ts}.gz"
  gzip -c "$file" >"$gz"
  : >"$file"
  echo "[rotate] $base ($size bytes) -> $(basename "$gz")"

  count=0
  while IFS= read -r old; do
    count=$((count + 1))
    if (( count > KEEP )); then
      rm -f "$old"
    fi
  done < <(ls -1t "$LOG_DIR/${base}".*.gz 2>/dev/null || true)
}

for file in "$LOG_DIR"/*.log; do
  rotate_one "$file"
done
