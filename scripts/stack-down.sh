#!/usr/bin/env bash
# 停止 stack-up.sh 启动的全部应用进程；--with-deps 同时停止 postgres/redis 容器。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PID_DIR="$ROOT/run/pids"

stop_process() {
  local name="$1"
  local pid_file="$PID_DIR/$name.pid"
  if [[ ! -f "$pid_file" ]]; then
    echo "[skip] $name 未记录 pid"
    return
  fi
  local pid
  pid="$(cat "$pid_file")"
  if kill -0 "$pid" 2>/dev/null; then
    echo "[stop] $name pid=$pid"
    kill "$pid" 2>/dev/null || true
    for _ in $(seq 1 10); do
      if ! kill -0 "$pid" 2>/dev/null; then
        break
      fi
      sleep 0.5
    done
    if kill -0 "$pid" 2>/dev/null; then
      echo "[kill] $name 未在超时内退出，强制结束"
      kill -9 "$pid" 2>/dev/null || true
    fi
  else
    echo "[skip] $name 进程不存在"
  fi
  rm -f "$pid_file"
}

# 先停 nginx 边缘层，避免停机过程中仍有请求打进应用进程。
stop_process nginx

if [[ -d "$PID_DIR" ]]; then
  shopt -s nullglob
  for pid_file in "$PID_DIR"/*.pid; do
    name="$(basename "$pid_file" .pid)"
    [[ "$name" == "nginx" ]] && continue
    stop_process "$name"
  done
  shopt -u nullglob
fi

if [[ "${1:-}" == "--with-deps" ]]; then
  DOCKER_BIN="${DOCKER_BIN:-docker}"
  if ! command -v "$DOCKER_BIN" >/dev/null 2>&1 && [[ -x /Applications/Docker.app/Contents/Resources/bin/docker ]]; then
    DOCKER_BIN=/Applications/Docker.app/Contents/Resources/bin/docker
  fi
  COMPOSE_ARGS=(compose -f "$ROOT/docker-compose.yml")
  if [[ -f "$ROOT/.env" ]]; then
    COMPOSE_ARGS+=(--env-file "$ROOT/.env")
  fi
  echo "[stop] docker compose down"
  "$DOCKER_BIN" "${COMPOSE_ARGS[@]}" down
fi
