#!/usr/bin/env bash
# 启动泸州大贰后端：docker compose 起 mysql/redis，再以 meta/gateway/room/admin 多进程运行。
#
# 默认开启 nginx 边缘层，对外只暴露：
#   DAER_EDGE_META_PORT    18080  -> meta 实例池
#   DAER_EDGE_GATEWAY_PORT 18081  -> gateway 实例池（WebSocket）
#   DAER_EDGE_ADMIN_PORT   18082  -> admin 聚合后台（全部节点）
# 应用实例监听内部端口：
#   meta 18090, 18095 ...    gateway 18091, 18096 ...    room admin 18100, 18105 ...
#   gateway admin 18130, 18135 ...    admin 聚合 18120
#
# 实例数（默认各 1 个）：
#   DAER_META_INSTANCES / DAER_GATEWAY_INSTANCES / DAER_ROOM_INSTANCES
# 关闭 nginx、直接暴露应用端口：
#   DAER_WITH_NGINX=0 ./scripts/stack-up.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

RUN_DIR="$ROOT/run"
LOG_DIR="$RUN_DIR/logs"
PID_DIR="$RUN_DIR/pids"
NGINX_DIR="$RUN_DIR/nginx"
mkdir -p "$LOG_DIR" "$PID_DIR" "$NGINX_DIR"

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

DAER_META_INSTANCES="$(require_count DAER_META_INSTANCES "${DAER_META_INSTANCES:-1}")"
DAER_GATEWAY_INSTANCES="$(require_count DAER_GATEWAY_INSTANCES "${DAER_GATEWAY_INSTANCES:-1}")"
DAER_ROOM_INSTANCES="$(require_count DAER_ROOM_INSTANCES "${DAER_ROOM_INSTANCES:-1}")"
DAER_INSTANCE_PORT_STEP="${DAER_INSTANCE_PORT_STEP:-5}"
DAER_WITH_NGINX="${DAER_WITH_NGINX:-1}"
DAER_EDGE_META_PORT="${DAER_EDGE_META_PORT:-18080}"
DAER_EDGE_GATEWAY_PORT="${DAER_EDGE_GATEWAY_PORT:-18081}"
DAER_EDGE_ADMIN_PORT="${DAER_EDGE_ADMIN_PORT:-18082}"
DAER_AGGREGATOR_PORT="${DAER_AGGREGATOR_PORT:-18120}"
DAER_GATEWAY_ADMIN_BASE_PORT="${DAER_GATEWAY_ADMIN_BASE_PORT:-18130}"

if [[ "$DAER_WITH_NGINX" == "1" ]]; then
  # nginx 占用对外端口，应用实例改用内部端口。
  DAER_META_BASE_PORT="${DAER_META_BASE_PORT:-18090}"
  DAER_GATEWAY_BASE_PORT="${DAER_GATEWAY_BASE_PORT:-18091}"
  DAER_ADMIN_BASE_PORT="${DAER_ADMIN_BASE_PORT:-18100}"
else
  DAER_META_BASE_PORT="${DAER_META_BASE_PORT:-18080}"
  DAER_GATEWAY_BASE_PORT="${DAER_GATEWAY_BASE_PORT:-18081}"
  DAER_ADMIN_BASE_PORT="${DAER_ADMIN_BASE_PORT:-18082}"
fi

# 应用进程默认值；可被 .env 或调用方环境变量覆盖。
export META_JWT_SECRET="${META_JWT_SECRET:-local-dev-secret-please-change}"
export REDIS_PASSWORD="${REDIS_PASSWORD:-daer_redis_pwd}"
export REDIS_ADDRESS="${REDIS_ADDRESS:-127.0.0.1:${REDIS_PORT:-6379}}"
export DAER_DATABASE_URL="${DAER_DATABASE_URL:-daer:localdb@tcp(127.0.0.1:3306)/daer?charset=utf8mb4&parseTime=true&loc=UTC&time_zone=%27%2B00%3A00%27&transaction_isolation=%27READ-COMMITTED%27&multiStatements=false}"
# 管理后台 Token 不再使用弱默认值：未显式配置时每次启动生成随机值并落盘 run/admin-token.txt。
if [[ -z "${DAER_ADMIN_TOKEN:-}" ]]; then
  DAER_ADMIN_TOKEN="$(openssl rand -hex 24 2>/dev/null || head -c 24 /dev/urandom | xxd -p | tr -d '\n')"
  export DAER_ADMIN_TOKEN
  printf '%s\n' "$DAER_ADMIN_TOKEN" >"$RUN_DIR/admin-token.txt" 2>/dev/null || true
fi

# 生产形态：gateway 只做接入与路由，房间 actor 独立运行在 room 进程。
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

DOCKER_BIN="${DOCKER_BIN:-docker}"
if ! command -v "$DOCKER_BIN" >/dev/null 2>&1; then
  if [[ -x /Applications/Docker.app/Contents/Resources/bin/docker ]]; then
    DOCKER_BIN=/Applications/Docker.app/Contents/Resources/bin/docker
  else
    echo "未找到 docker CLI，请安装 Docker Desktop 或设置 DOCKER_BIN" >&2
    exit 1
  fi
fi

echo "==> 启动依赖 mysql / redis"
COMPOSE_ARGS=(compose -f "$ROOT/docker-compose.yml")
if [[ -f "$ROOT/.env" ]]; then
  COMPOSE_ARGS+=(--env-file "$ROOT/.env")
fi
"$DOCKER_BIN" "${COMPOSE_ARGS[@]}" up -d --wait mysql redis

echo "==> 构建 build/daer"
make build

# 启动前按大小轮转历史日志，避免重启覆盖旧日志。
if [[ -x "$ROOT/scripts/rotate-logs.sh" ]]; then
  "$ROOT/scripts/rotate-logs.sh" || true
fi

start_process() {
  local name="$1"
  shift
  local pid_file="$PID_DIR/$name.pid"
  if [[ -f "$pid_file" ]] && kill -0 "$(cat "$pid_file")" 2>/dev/null; then
    echo "[skip] $name 已在运行 (pid $(cat "$pid_file"))"
    return
  fi
  # 追加写：重启不丢历史日志，轮转由 rotate-logs.sh 负责。
  nohup "$@" >>"$LOG_DIR/$name.log" 2>&1 &
  local pid=$!
  echo "$pid" >"$pid_file"
  echo "[start] $name pid=$pid log=$LOG_DIR/$name.log"
}

port_in_use() {
  command -v lsof >/dev/null 2>&1 && lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1
}

nginx_servers() {
  local base="$1" count="$2" out=""
  for ((i = 1; i <= count; i++)); do
    out="${out}server 127.0.0.1:$(port_of "$base" "$i"); "
  done
  echo "$out"
}

render_nginx_config() {
  local meta_servers gateway_servers admin_servers
  meta_servers="$(nginx_servers "$DAER_META_BASE_PORT" "$DAER_META_INSTANCES")"
  gateway_servers="$(nginx_servers "$DAER_GATEWAY_BASE_PORT" "$DAER_GATEWAY_INSTANCES")"
  admin_servers="server 127.0.0.1:${DAER_AGGREGATOR_PORT}; "

  # 管理后台默认只绑回环（值带结尾冒号，直接拼在端口前）；测试期远程管理可显式设
  # DAER_EDGE_ADMIN_BIND="0.0.0.0:"，此时自动注入仅私网放行的白名单；上线必须改回默认。
  local admin_bind="${DAER_EDGE_ADMIN_BIND:-127.0.0.1:}"
  local admin_access=""
  case "$admin_bind" in
    0.0.0.0:* | :)
      admin_access='allow 127.0.0.1; allow ::1; allow 10.0.0.0/8; allow 172.16.0.0/12; allow 192.168.0.0/16; deny all;'
      ;;
  esac

  sed \
    -e "s|__RUN_DIR__|$RUN_DIR|g" \
    -e "s|__PID_FILE__|$PID_DIR/nginx.pid|g" \
    -e "s|__EDGE_META_PORT__|$DAER_EDGE_META_PORT|g" \
    -e "s|__EDGE_GATEWAY_PORT__|$DAER_EDGE_GATEWAY_PORT|g" \
    -e "s|__EDGE_ADMIN_BIND__|$admin_bind|g" \
    -e "s|__EDGE_ADMIN_ACCESS__|$admin_access|g" \
    -e "s|__EDGE_ADMIN_PORT__|$DAER_EDGE_ADMIN_PORT|g" \
    -e "s|__META_SERVERS__|$meta_servers|g" \
    -e "s|__GATEWAY_SERVERS__|$gateway_servers|g" \
    -e "s|__ADMIN_SERVERS__|$admin_servers|g" \
    "$ROOT/configs/nginx.conf.template" >"$NGINX_DIR/nginx.conf"
}

nginx_running() {
  local pid_file="$PID_DIR/nginx.pid"
  [[ -f "$pid_file" ]] || return 1
  local pid
  pid="$(cat "$pid_file" 2>/dev/null || true)"
  [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null || return 1
  # master 可能正处于优雅退出（已释放监听端口），这时必须冷启动而不是 reload。
  port_in_use "$DAER_EDGE_GATEWAY_PORT"
}

start_nginx() {
  DAER_NGINX_BIN="${DAER_NGINX_BIN:-nginx}"
  if ! command -v "$DAER_NGINX_BIN" >/dev/null 2>&1; then
    echo "未找到 nginx，请安装或设置 DAER_NGINX_BIN；也可用 DAER_WITH_NGINX=0 直接暴露应用端口" >&2
    exit 1
  fi

  # 已在运行时走 reload：只热加载新配置，不断开现有连接；首次启动才做端口检查。
  local reload=0
  if nginx_running; then
    reload=1
  else
    rm -f "$PID_DIR/nginx.pid"
    for port in "$DAER_EDGE_META_PORT" "$DAER_EDGE_GATEWAY_PORT" "$DAER_EDGE_ADMIN_PORT"; do
      if port_in_use "$port"; then
        echo "边缘端口 $port 已被占用，请先执行 ./scripts/stack-down.sh 或停止占用进程" >&2
        exit 1
      fi
    done
  fi

  mkdir -p "$NGINX_DIR/client_body_temp" "$NGINX_DIR/proxy_temp" \
    "$NGINX_DIR/fastcgi_temp" "$NGINX_DIR/uwsgi_temp" "$NGINX_DIR/scgi_temp"
  render_nginx_config

  # nginx 会在读取配置前尝试打开编译期默认错误日志，该告警无害，过滤后再展示。
  local test_out="$NGINX_DIR/config-test.log"
  if ! "$DAER_NGINX_BIN" -t -p "$NGINX_DIR" -c "$NGINX_DIR/nginx.conf" >"$test_out" 2>&1; then
    cat "$test_out" >&2
    exit 1
  fi
  grep -v 'could not open error log file' "$test_out" >&2 || true
  rm -f "$test_out"

  local start_err="$NGINX_DIR/start.err"
  if [[ "$reload" == "1" ]]; then
    if ! "$DAER_NGINX_BIN" -p "$NGINX_DIR" -c "$NGINX_DIR/nginx.conf" -s reload >"$start_err" 2>&1; then
      cat "$start_err" >&2
      exit 1
    fi
    grep -v 'could not open error log file' "$start_err" >&2 || true
    rm -f "$start_err"
    echo "[reload] nginx pid=$(cat "$PID_DIR/nginx.pid") conf=$NGINX_DIR/nginx.conf"
    return
  fi

  if ! "$DAER_NGINX_BIN" -p "$NGINX_DIR" -c "$NGINX_DIR/nginx.conf" >/dev/null 2>"$start_err"; then
    cat "$start_err" >&2
    exit 1
  fi
  grep -v 'could not open error log file' "$start_err" >&2 || true
  rm -f "$start_err"
  echo "[start] nginx pid=$(cat "$PID_DIR/nginx.pid") conf=$NGINX_DIR/nginx.conf"
}

echo "==> 启动应用进程"
for ((i = 1; i <= DAER_META_INSTANCES; i++)); do
  start_process "meta-$i" \
    env DAER_NODE_ID="meta-$i" \
    DAER_HTTP_ADDR="0.0.0.0:$(port_of "$DAER_META_BASE_PORT" "$i")" \
    ./build/daer -mode meta
done
for ((i = 1; i <= DAER_GATEWAY_INSTANCES; i++)); do
  start_process "gateway-$i" \
    env DAER_NODE_ID="gw-$i" \
    DAER_GATEWAY_ADDR="0.0.0.0:$(port_of "$DAER_GATEWAY_BASE_PORT" "$i")" \
    DAER_ADMIN_ADDR="127.0.0.1:$(port_of "$DAER_GATEWAY_ADMIN_BASE_PORT" "$i")" \
    ./build/daer -mode gateway
done
for ((i = 1; i <= DAER_ROOM_INSTANCES; i++)); do
  start_process "room-$i" \
    env DAER_NODE_ID="room-$i" \
    DAER_ADMIN_ADDR="127.0.0.1:$(port_of "$DAER_ADMIN_BASE_PORT" "$i")" \
    ./build/daer -mode room
done
start_process "admin-1" \
  env DAER_ADMIN_ADDR="127.0.0.1:${DAER_AGGREGATOR_PORT}" \
  ./build/daer -mode admin

wait_http() {
  local url="$1" label="$2"
  for _ in $(seq 1 30); do
    if curl -fsS "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  echo "等待 $label 超时: $url" >&2
  return 1
}

echo "==> 等待 gateway 健康检查"
for ((i = 1; i <= DAER_GATEWAY_INSTANCES; i++)); do
  wait_http "http://127.0.0.1:$(port_of "$DAER_GATEWAY_BASE_PORT" "$i")/health" "gateway-$i"
done
wait_http "http://127.0.0.1:${DAER_AGGREGATOR_PORT}/" "admin 聚合后台"

if [[ "$DAER_WITH_NGINX" == "1" ]]; then
  echo "==> 启动 nginx 边缘层"
  start_nginx
  wait_http "http://127.0.0.1:${DAER_EDGE_GATEWAY_PORT}/health" "nginx gateway 入口"
  wait_http "http://127.0.0.1:${DAER_EDGE_META_PORT}/api/v1/health" "nginx meta 入口"
fi

echo
echo "后端已启动（meta x${DAER_META_INSTANCES}, gateway x${DAER_GATEWAY_INSTANCES}, room x${DAER_ROOM_INSTANCES}）："
if [[ "$DAER_WITH_NGINX" == "1" ]]; then
  echo "  对外入口（nginx）："
  echo "    Meta       http://127.0.0.1:${DAER_EDGE_META_PORT}"
  echo "    Gateway    ws://127.0.0.1:${DAER_EDGE_GATEWAY_PORT}/ws"
  echo "    Admin      http://127.0.0.1:${DAER_EDGE_ADMIN_PORT}  (聚合全部节点)"
fi
echo "  Admin 聚合:  http://127.0.0.1:${DAER_AGGREGATOR_PORT}"
echo "  Meta 实例:"
for ((i = 1; i <= DAER_META_INSTANCES; i++)); do
  echo "    meta-$i      http://127.0.0.1:$(port_of "$DAER_META_BASE_PORT" "$i")"
done
echo "  Gateway 实例:"
for ((i = 1; i <= DAER_GATEWAY_INSTANCES; i++)); do
  echo "    gateway-$i   ws://127.0.0.1:$(port_of "$DAER_GATEWAY_BASE_PORT" "$i")/ws  admin 127.0.0.1:$(port_of "$DAER_GATEWAY_ADMIN_BASE_PORT" "$i")  (node gw-$i)"
done
echo "  Room 实例:"
for ((i = 1; i <= DAER_ROOM_INSTANCES; i++)); do
  echo "    room-$i      admin http://127.0.0.1:$(port_of "$DAER_ADMIN_BASE_PORT" "$i")  (node room-$i)"
done
echo "  Room 节点列表  $DAER_ROOM_NODES"
echo "  依赖          ${DOCKER_BIN} compose ps"
echo
echo "日志: $LOG_DIR  (nginx: nginx-access.log / nginx-error.log)"
echo "停止: $ROOT/scripts/stack-down.sh"
