#!/usr/bin/env bash
# CI 专用远端发布：固定 known_hosts、串行更新主机，不读取或上传真实环境文件。
# 所需输入全部通过环境变量传入，禁止在命令行参数中放私钥。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DEPLOY_ENV="${DEPLOY_ENV:-}"
DAER_IMAGE_REF="${DAER_IMAGE_REF:-}"
DEPLOY_SSH_USER="${DEPLOY_SSH_USER:-}"
DEPLOY_SSH_PORT="${DEPLOY_SSH_PORT:-22}"
DEPLOY_HOSTS="${DEPLOY_HOSTS:-}"
DEPLOY_PATH="${DEPLOY_PATH:-/opt/daer}"
DEPLOY_SSH_KEY="${DEPLOY_SSH_KEY:-}"
DEPLOY_KNOWN_HOSTS="${DEPLOY_KNOWN_HOSTS:-}"

if [[ "$DEPLOY_ENV" != "test" && "$DEPLOY_ENV" != "prod" ]]; then
  echo "DEPLOY_ENV 必须是 test 或 prod" >&2
  exit 2
fi
if [[ ! "$DAER_IMAGE_REF" =~ ^[A-Za-z0-9][A-Za-z0-9._/@:-]*@sha256:[0-9a-f]{64}$ ]]; then
  echo "DAER_IMAGE_REF 必须是 仓库@sha256:<64位digest>，禁止标签或 latest" >&2
  exit 2
fi
if [[ ! "$DEPLOY_SSH_USER" =~ ^[A-Za-z_][A-Za-z0-9_-]*$ ]]; then
  echo "DEPLOY_SSH_USER 不合法" >&2
  exit 2
fi
if [[ ! "$DEPLOY_SSH_PORT" =~ ^[0-9]+$ ]] || ((DEPLOY_SSH_PORT < 1 || DEPLOY_SSH_PORT > 65535)); then
  echo "DEPLOY_SSH_PORT 不合法" >&2
  exit 2
fi
if [[ ! "$DEPLOY_PATH" =~ ^/[A-Za-z0-9._/-]+$ || "$DEPLOY_PATH" == *"/../"* || "$DEPLOY_PATH" == */.. ]]; then
  echo "DEPLOY_PATH 必须是不含 .. 的绝对路径" >&2
  exit 2
fi
if [[ -z "$DEPLOY_SSH_KEY" || -z "$DEPLOY_KNOWN_HOSTS" || -z "$DEPLOY_HOSTS" ]]; then
  echo "DEPLOY_SSH_KEY、DEPLOY_KNOWN_HOSTS、DEPLOY_HOSTS 均不能为空" >&2
  exit 2
fi

DEPLOY_HOSTS="${DEPLOY_HOSTS//,/ }"
read -r -a HOSTS <<<"$DEPLOY_HOSTS"
if ((${#HOSTS[@]} == 0)); then
  echo "DEPLOY_HOSTS 未包含主机" >&2
  exit 2
fi
for host in "${HOSTS[@]}"; do
  if [[ ! "$host" =~ ^[A-Za-z0-9._-]+$ ]]; then
    echo "主机名含非法字符: $host" >&2
    exit 2
  fi
done

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/daer-ci-deploy.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT
printf '%s\n' "$DEPLOY_SSH_KEY" | tr -d '\r' >"$WORK_DIR/id_ed25519"
printf '%s\n' "$DEPLOY_KNOWN_HOSTS" | tr -d '\r' >"$WORK_DIR/known_hosts"
chmod 600 "$WORK_DIR/id_ed25519" "$WORK_DIR/known_hosts"

SSH_OPTIONS=(
  -i "$WORK_DIR/id_ed25519"
  -o BatchMode=yes
  -o IdentitiesOnly=yes
  -o StrictHostKeyChecking=yes
  -o "UserKnownHostsFile=$WORK_DIR/known_hosts"
  -o ConnectTimeout=15
  -o ServerAliveInterval=15
  -o ServerAliveCountMax=4
  -p "$DEPLOY_SSH_PORT"
)

run_ssh() {
  local host="$1"
  shift
  ssh "${SSH_OPTIONS[@]}" "$DEPLOY_SSH_USER@$host" "$@"
}

# 先完成全部主机的连接、目录和现有配置预检，再开始逐台更新。
for host in "${HOSTS[@]}"; do
  echo "==> 预检 $host"
  run_ssh "$host" "test -f '$DEPLOY_PATH/.deploy/$DEPLOY_ENV.env' && docker compose version >/dev/null"
  tar -czf - -C "$ROOT" deploy scripts/deploy-docker.sh | \
    run_ssh "$host" "mkdir -p '$DEPLOY_PATH' && tar -xzf - -C '$DEPLOY_PATH'"
done

# 正式环境按 DEPLOY_HOSTS 的顺序逐台发布；任何一台失败都会停止后续主机。
for host in "${HOSTS[@]}"; do
  echo "==> 发布 $host"
  run_ssh "$host" "cd '$DEPLOY_PATH' && \
    bash ./scripts/deploy-docker.sh '$DEPLOY_ENV' set-image '$DAER_IMAGE_REF' && \
    bash ./scripts/deploy-docker.sh '$DEPLOY_ENV' up && \
    bash ./scripts/deploy-docker.sh '$DEPLOY_ENV' health"
done

echo "$DEPLOY_ENV 发布完成，共 ${#HOSTS[@]} 台主机"
