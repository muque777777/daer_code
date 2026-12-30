#!/usr/bin/env bash
# 滚动重启应用进程：nginx 与 mysql/redis 保持在线，按实例逐个优雅停止并拉起。
#
# 与 stack-down.sh + stack-up.sh 的全量停机不同，本脚本：
#   1. 先构建一次新二进制，运行中的旧进程不受影响；
#   2. 按 meta -> gateway -> room -> admin 顺序逐实例重启，每次只影响一个实例；
#   3. gateway 退出时会向在线会话广播 go_away，客户端立即改连其他实例。
#
# 注意：WebSocket 长连接无法无损迁移，重启实例上的用户会经历一次重连；
# room 实例重启期间，其承载的房间要等快照恢复后才能继续服务。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

RUN_DIR="$ROOT/run"
LOG_DIR="$RUN_DIR/logs"
PID_DIR="$RUN_DIR/pids"
mkdir -p "$LOG_DIR" "$PID_DIR"

if [[ -f "$ROOT/.env" ]]; then
  set -a
  # shellcheck disable=SC1091
  source "$ROOT/.env"
  set +a
fi

require_count() {
  local name="$1" value="$2"
  if ! [[ "$value" =~ ^[1-9][0-9]*$ ]]; then
    echo "$name 必须是正整数，当前为 \"$value\"" >&2
    exit 1
  fi
  echo "$value"
}

# 与 stack-up.sh 保持一致的实例数与端口规则。
DAER_META_INSTANCES="$(require_count DAER_META_INSTANCES "${DAER_META_INSTANCES:-1}")"
DAER_GATEWAY_INSTANCES="$(require_count DAER_GATEWAY_INSTANCES "${DAER_GATEWAY_INSTANCES:-1}")"
DAER_ROOM_INSTANCES="$(require_count DAER_ROOM_INSTANCES "${DAER_ROOM_INSTANCES:-1}")"
DAER_INSTANCE_PORT_STEP="${DAER_INSTANCE_PORT_STEP:-5}"
DAER_WITH_NGINX="${DAER_WITH_NGINX:-1}"
DAER_AGGREGATOR_PORT="${DAER_AGGREGATOR_PORT:-18120}"
DAER_GATEWAY_ADMIN_BASE_PORT="${DAER_GATEWAY_ADMIN_BASE_PORT:-18130}"

if [[ "$DAER_WITH_NGINX" == "1" ]]; then
  DAER_META_BASE_PORT="${DAER_META_BASE_PORT:-18090}"
  DAER_GATEWAY_BASE_PORT="${DAER_GATEWAY_BASE_PORT:-18091}"
  DAER_ADMIN_BASE_PORT="${DAER_ADMIN_BASE_PORT:-18100}"
else
  DAER_META_BASE_PORT="${DAER_META_BASE_PORT:-18080}"
  DAER_GATEWAY_BASE_PORT="${DAER_GATEWAY_BASE_PORT:-18081}"
  DAER_ADMIN_BASE_PORT="${DAER_ADMIN_BASE_PORT:-18082}"
fi

# 与 stack-up.sh 相同的进程默认环境。
export META_JWT_SECRET="${META_JWT_SECRET:-local-dev-secret-please-change}"
export REDIS_PASSWORD="${REDIS_PASSWORD:-daer_redis_pwd}"
export REDIS_ADDRESS="${REDIS_ADDRESS:-127.0.0.1:${REDIS_PORT:-6379}}"
export DAER_DATABASE_URL="${DAER_DATABASE_URL:-daer:localdb@tcp(127.0.0.1:3306)/daer?charset=utf8mb4&parseTime=true&loc=UTC&time_zone=%27%2B00%3A00%27&transaction_isolation=%27READ-COMMITTED%27&multiStatements=false}"
if [[ -z "${DAER_ADMIN_TOKEN:-}" ]]; then
  if [[ -f "$RUN_DIR/admin-token.txt" ]]; then
    DAER_ADMIN_TOKEN="$(cat "$RUN_DIR/admin-token.txt")"
  else
    DAER_ADMIN_TOKEN="$(openssl rand -hex 24 2>/dev/null || head -c 24 /dev/urandom | xxd -p | tr -d '\n')"
    printf '%s\n' "$DAER_ADMIN_TOKEN" >"$RUN_DIR/admin-token.txt" 2>/dev/null || true
  fi
  export DAER_ADMIN_TOKEN
fi

export DAER_GATEWAY_LOCAL_ROOMS="${DAER_GATEWAY_LOCAL_ROOMS:-0}"
room_nodes=""
for ((i = 1; i <= DAER_ROOM_INSTANCES; i++)); do
  room_nodes="${room_nodes:+$room_nodes,}room-$i"
done
export DAER_ROOM_NODES="${DAER_ROOM_NODES:-$room_nodes}"

port_of() {
  local base="$1" index="$2"
  echo $((base + (index - 1) * DAER_INSTANCE_PORT_STEP))
}

wait_http() {
  local url="$1" label="$2" tries="$3"
  for _ in $(seq 1 "$tries"); do
    if curl -fsS "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "等待 $label 超时: $url" >&2
  return 1
}

stop_process() {
  local name="$1"
  local pid_file="$PID_DIR/$name.pid"
  local pid=""
  if [[ -f "$pid_file" ]]; then
    pid="$(cat "$pid_file" 2>/dev/null || true)"
  fi
  if [[ -z "$pid" ]] || ! kill -0 "$pid" 2>/dev/null; then
    rm -f "$pid_file"
    return 0
  fi
  echo "[stop] ${name} pid=${pid}（等待优雅退出）"
  kill -TERM "$pid" 2>/dev/null || true
  # gateway 需要时间广播 go_away，最多等 20 秒。
  for _ in $(seq 1 200); do
    if ! kill -0 "$pid" 2>/dev/null; then
      break
    fi
    sleep 0.1
  done
  if kill -0 "$pid" 2>/dev/null; then
    echo "[kill] $name 未在超时内退出，强制结束"
    kill -9 "$pid" 2>/dev/null || true
  fi
  rm -f "$pid_file"
}

start_process() {
  local name="$1"
  shift
  nohup "$@" >>"$LOG_DIR/$name.log" 2>&1 &
  local pid=$!
  echo "$pid" >"$PID_DIR/$name.pid"
  echo "[start] $name pid=$pid"
}

restart_process() {
  local name="$1" health="$2" tries="$3"
  shift 3
  stop_process "$name"
  start_process "$name" "$@"
  wait_http "$health" "$name" "$tries"
}

if [[ "$DAER_WITH_NGINX" == "1" ]]; then
  nginx_pid="$(cat "$PID_DIR/nginx.pid" 2>/dev/null || true)"
  if [[ -z "$nginx_pid" ]] || ! kill -0 "$nginx_pid" 2>/dev/null; then
    echo "警告：未检测到运行中的 nginx，滚动期间对外入口可能不可用" >&2
  fi
fi

echo "==> 构建新二进制（原子替换 build/daer，旧进程继续运行）"
mkdir -p "$ROOT/build"
tmp_bin="$ROOT/build/daer.rolling.$$"
go build -trimpath -o "$tmp_bin" ./cmd/daer
mv -f "$tmp_bin" "$ROOT/build/daer"

for ((i = 1; i <= DAER_META_INSTANCES; i++)); do
  echo "==> 滚动 meta-$i"
  restart_process "meta-$i" "http://127.0.0.1:$(port_of "$DAER_META_BASE_PORT" "$i")/api/v1/health" 30 \
    env DAER_NODE_ID="meta-$i" \
    DAER_HTTP_ADDR="0.0.0.0:$(port_of "$DAER_META_BASE_PORT" "$i")" \
    ./build/daer -mode meta
done

for ((i = 1; i <= DAER_GATEWAY_INSTANCES; i++)); do
  echo "==> 滚动 gateway-$i"
  restart_process "gateway-$i" "http://127.0.0.1:$(port_of "$DAER_GATEWAY_BASE_PORT" "$i")/health" 30 \
    env DAER_NODE_ID="gw-$i" \
    DAER_GATEWAY_ADDR="0.0.0.0:$(port_of "$DAER_GATEWAY_BASE_PORT" "$i")" \
    DAER_ADMIN_ADDR="127.0.0.1:$(port_of "$DAER_GATEWAY_ADMIN_BASE_PORT" "$i")" \
    ./build/daer -mode gateway
done

for ((i = 1; i <= DAER_ROOM_INSTANCES; i++)); do
  echo "==> 滚动 room-$i"
  restart_process "room-$i" "http://127.0.0.1:$(port_of "$DAER_ADMIN_BASE_PORT" "$i")/" 60 \
    env DAER_NODE_ID="room-$i" \
    DAER_ADMIN_ADDR="127.0.0.1:$(port_of "$DAER_ADMIN_BASE_PORT" "$i")" \
    ./build/daer -mode room
done

echo "==> 重启 admin-1"
restart_process "admin-1" "http://127.0.0.1:${DAER_AGGREGATOR_PORT}/" 30 \
  env DAER_ADMIN_ADDR="127.0.0.1:${DAER_AGGREGATOR_PORT}" \
  ./build/daer -mode admin

echo
echo "滚动重启完成（meta x${DAER_META_INSTANCES}, gateway x${DAER_GATEWAY_INSTANCES}, room x${DAER_ROOM_INSTANCES}）"
echo "日志: $LOG_DIR"
