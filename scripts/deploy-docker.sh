#!/usr/bin/env bash
# 三环境 Docker 部署入口。
#   ./scripts/deploy-docker.sh init <local|test|prod>
#   ./scripts/deploy-docker.sh <local|test|prod> <check|up|down|ps|health|logs>
#   ./scripts/deploy-docker.sh <test|prod> set-image <不可变镜像引用>
# 实际配置位于不入库的 .deploy/<环境>.env。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENV_NAME="${1:-}"
ACTION="${2:-}"

ENV_FILE="$ROOT/.deploy/$ENV_NAME.env"
if [[ "$ENV_NAME" == "init" ]]; then
  ENV_NAME="$ACTION"
  ACTION=init
  ENV_FILE="$ROOT/.deploy/$ENV_NAME.env"
fi

if [[ "$ENV_NAME" != "local" && "$ENV_NAME" != "test" && "$ENV_NAME" != "prod" ]]; then
  sed -n '2,6p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
  echo "环境必须是 local、test 或 prod" >&2
  exit 2
fi

if [[ "$ACTION" == "init" ]]; then
  mkdir -p "$ROOT/.deploy"
  if [[ -e "$ENV_FILE" ]]; then
    echo "配置已存在，未覆盖: $ENV_FILE" >&2
    exit 1
  fi
  cp "$ROOT/deploy/env/$ENV_NAME.env.example" "$ENV_FILE"
  chmod 600 "$ENV_FILE" 2>/dev/null || true
  echo "已生成 $ENV_FILE，请修改后再执行部署"
  exit 0
fi

if [[ -z "$ACTION" ]]; then
  echo "缺少操作：check/up/down/ps/health/logs/set-image" >&2
  exit 2
fi
if [[ ! -f "$ENV_FILE" ]]; then
  echo "缺少 $ENV_FILE；先执行 $0 init $ENV_NAME" >&2
  exit 1
fi

export DAER_ENV_FILE="../.deploy/$ENV_NAME.env"
COMPOSE=(
  docker compose
  --project-name "daer-$ENV_NAME"
  --env-file "$ENV_FILE"
  -f "$ROOT/deploy/compose.yml"
  -f "$ROOT/deploy/compose.$ENV_NAME.yml"
)

env_value() {
  local key="$1"
  sed -n "s/^${key}=//p" "$ENV_FILE" | tail -n 1 | tr -d '\r' | sed -e 's/^"//' -e 's/"$//' -e "s/^'//" -e "s/'$//"
}

services_for_env() {
  if [[ "$ENV_NAME" != "prod" ]]; then
    SERVICES=(meta gateway room admin edge)
    return
  fi
  local raw
  raw="$(env_value DAER_SERVICES)"
  if [[ -z "$raw" ]]; then
    echo "正式环境必须在 $ENV_FILE 设置 DAER_SERVICES，例如 meta,gateway 或 room" >&2
    exit 1
  fi
  SERVICES=()
  local service
  IFS=',' read -ra SERVICES <<<"$raw"
  for service in "${SERVICES[@]}"; do
    case "$service" in
      meta|gateway|room|admin) ;;
      *) echo "DAER_SERVICES 含未知角色: $service" >&2; exit 1 ;;
    esac
  done
}

check_config() {
  "${COMPOSE[@]}" config --quiet
  if [[ "$ENV_NAME" == "local" ]]; then
    return
  fi
  if grep -nE 'REPLACE_ME|example\.com' "$ENV_FILE"; then
    echo "配置仍包含占位值，请先全部替换" >&2
    exit 1
  fi
  if [[ "$(env_value DAER_ENV)" != "production" && "$(env_value DAER_ENV)" != "prod" ]]; then
    echo "test/prod 必须启用 DAER_ENV=production" >&2
    exit 1
  fi
  if [[ "$(env_value WECHAT_PAY_MOCK)" == "1" || "$(env_value DAER_GATEWAY_ALLOW_ALL_ORIGINS)" == "1" ]]; then
    echo "test/prod 禁止模拟支付和全 Origin 放行" >&2
    exit 1
  fi
  if [[ "$(env_value DAER_DEVICE_LOGIN)" == "1" ]]; then
    if [[ "$ENV_NAME" == "prod" ]]; then
      echo "正式环境禁止设备登录，必须使用微信登录" >&2
      exit 1
    fi
    echo "警告：测试环境已启用设备登录，任何人无需微信即可建号；请勿用于对外试用" >&2
  fi
  local image
  image="$(env_value DAER_IMAGE)"
  if [[ "$image" == *":latest" || "$image" != *:* ]]; then
    echo "test/prod 必须使用不可变镜像版本，禁止 latest" >&2
    exit 1
  fi
  if [[ "$ENV_NAME" == "prod" ]]; then
    if [[ "$(env_value DAER_VOICE_STORE)" != "cos" || "$(env_value DAER_MEDIA_STORE)" != "cos" ]]; then
      echo "正式分布式环境必须使用 COS 保存语音和素材" >&2
      exit 1
    fi
    services_for_env
  fi
}

set_image() {
  local new_image="${1:-}"
  local image_name tmp
  if [[ -z "$new_image" || ! "$new_image" =~ ^[A-Za-z0-9][A-Za-z0-9._/@:-]*$ ]]; then
    echo "镜像引用为空或含非法字符" >&2
    exit 1
  fi
  image_name="${new_image##*/}"
  if [[ "$new_image" == *@* ]]; then
    if [[ ! "$new_image" =~ @sha256:[0-9a-f]{64}$ ]]; then
      echo "镜像 digest 必须是完整的 sha256 引用" >&2
      exit 1
    fi
  elif [[ "$image_name" != *:* || "$new_image" == *":latest" ]]; then
    echo "镜像必须使用不可变标签或完整 digest，禁止 latest" >&2
    exit 1
  fi

  # 在同一目录创建临时文件后 rename，避免发布中断留下半份环境文件。
  tmp="$(mktemp "$ENV_FILE.tmp.XXXXXX")"
  if ! awk -v image="$new_image" '
    BEGIN { replaced = 0 }
    /^DAER_IMAGE=/ { print "DAER_IMAGE=" image; replaced = 1; next }
    { print }
    END { if (!replaced) print "DAER_IMAGE=" image }
  ' "$ENV_FILE" >"$tmp"; then
    rm -f "$tmp"
    exit 1
  fi
  chmod --reference="$ENV_FILE" "$tmp" 2>/dev/null || chmod 600 "$tmp"
  mv -f "$tmp" "$ENV_FILE"
  echo "$ENV_NAME 镜像已设置为 $new_image"
}

health_status() {
  local service cid status failed=0
  services_for_env
  for service in "${SERVICES[@]}"; do
    cid="$("${COMPOSE[@]}" ps -q "$service")"
    if [[ -z "$cid" ]]; then
      echo "$service: missing"
      failed=1
      continue
    fi
    status="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid")"
    echo "$service: $status"
    if [[ "$status" != "healthy" && "$status" != "running" ]]; then
      failed=1
    fi
  done
  return "$failed"
}

services_for_env
case "$ACTION" in
  check)
    check_config
    echo "$ENV_NAME 配置检查通过"
    ;;
  up)
    check_config
    if [[ "$ENV_NAME" == "local" ]]; then
      build_args=()
      for key in GO_IMAGE ALPINE_IMAGE GOPROXY; do
        value="$(env_value "$key")"
        if [[ -n "$value" ]]; then
          build_args+=(--build-arg "$key=$value")
        fi
      done
      docker build -t "$(env_value DAER_IMAGE)" "${build_args[@]}" -f "$ROOT/Dockerfile" "$ROOT"
    elif [[ "${DEPLOY_PULL:-1}" == "1" ]]; then
      "${COMPOSE[@]}" pull "${SERVICES[@]}"
    fi
    if [[ "$ENV_NAME" != "prod" ]]; then
      "${COMPOSE[@]}" up -d --wait mysql redis
    fi
    "${COMPOSE[@]}" up -d --wait "${SERVICES[@]}"
    health_status
    ;;
  down)
    # down 默认保留数据库、语音、素材和证书卷，不执行 -v。
    "${COMPOSE[@]}" down
    ;;
  ps)
    "${COMPOSE[@]}" ps
    ;;
  health)
    health_status
    ;;
  set-image)
    if [[ "$ENV_NAME" == "local" ]]; then
      echo "local 固定从源码构建，不使用 set-image" >&2
      exit 1
    fi
    set_image "${3:-}"
    ;;
  logs)
    "${COMPOSE[@]}" logs -f --tail=200 "${SERVICES[@]}"
    ;;
  *)
    echo "未知操作: $ACTION" >&2
    exit 2
    ;;
esac
