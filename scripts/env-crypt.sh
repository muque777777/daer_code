#!/usr/bin/env bash
# 加解密工作区 .env：明文只留在本机，密文提交到私有 workspace 仓库。
#
# 用法:
#   ./scripts/env-crypt.sh encrypt   # daer_code/.env -> 工作区 secrets/env.enc
#   ./scripts/env-crypt.sh decrypt   # 工作区 secrets/env.enc -> daer_code/.env
#
# 口令来源（按优先级）:
#   1. 环境变量 DAER_ENV_PASSPHRASE
#   2. macOS 登录钥匙串，服务名 daer-workspace-env
#   3. 首次 encrypt 或新机首次 decrypt 时交互输入，成功后写入钥匙串
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WS_ROOT="$(dirname "$ROOT")"
ENV_FILE="$ROOT/.env"
ENC_FILE="$WS_ROOT/secrets/env.enc"
SERVICE="daer-workspace-env"
ACCOUNT="${USER:-$(id -un)}"

usage() {
  sed -n '2,10p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

read_passphrase() {
  local mode="$1" pass=""

  if [[ -n "${DAER_ENV_PASSPHRASE:-}" ]]; then
    printf '%s' "$DAER_ENV_PASSPHRASE"
    return 0
  fi

  if ! command -v security >/dev/null 2>&1; then
    echo "未找到 macOS security 命令，请设置 DAER_ENV_PASSPHRASE 后重试" >&2
    return 1
  fi

  if pass="$(security find-generic-password -s "$SERVICE" -a "$ACCOUNT" -w 2>/dev/null)"; then
    printf '%s' "$pass"
    return 0
  fi

  if [[ ! -t 0 ]]; then
    echo "钥匙串中没有 $SERVICE 口令，且当前非交互环境；请设置 DAER_ENV_PASSPHRASE" >&2
    return 1
  fi

  if [[ "$mode" == "create" ]]; then
    echo "首次使用：请设置用于加密 .env 的口令（将保存到登录钥匙串，找回方式见 README）" >&2
    security add-generic-password -s "$SERVICE" -a "$ACCOUNT" -w
    security find-generic-password -s "$SERVICE" -a "$ACCOUNT" -w
    return 0
  fi

  read -rsp "输入 .env 加密口令: " pass
  echo
  printf '%s' "$pass"
}

save_passphrase() {
  local pass="$1"
  command -v security >/dev/null 2>&1 || return 0
  security add-generic-password -U -s "$SERVICE" -a "$ACCOUNT" -w "$pass" >/dev/null 2>&1 || true
}

encrypt() {
  [[ -f "$ENV_FILE" ]] || { echo "缺少 $ENV_FILE" >&2; exit 1; }
  local pass
  pass="$(read_passphrase create)"
  mkdir -p "$(dirname "$ENC_FILE")"
  printf '%s' "$pass" | openssl enc -aes-256-cbc -pbkdf2 -iter 200000 -salt \
    -in "$ENV_FILE" -out "$ENC_FILE" -pass stdin
  chmod 600 "$ENC_FILE" 2>/dev/null || true
  echo "已加密: $ENC_FILE"
  echo "把该文件提交到私有 workspace 仓库，新机即可用 bootstrap.sh 恢复"
}

decrypt() {
  [[ -f "$ENC_FILE" ]] || { echo "缺少 $ENC_FILE" >&2; exit 1; }
  local pass tmp
  pass="$(read_passphrase read)"
  tmp="$(mktemp "$ENV_FILE.XXXXXX")"
  if ! printf '%s' "$pass" | openssl enc -d -aes-256-cbc -pbkdf2 -iter 200000 \
    -in "$ENC_FILE" -out "$tmp" -pass stdin; then
    rm -f "$tmp"
    echo "解密失败：口令不正确或文件损坏" >&2
    exit 1
  fi
  if [[ -f "$ENV_FILE" ]] && ! cmp -s "$tmp" "$ENV_FILE"; then
    cp -p "$ENV_FILE" "$ENV_FILE.bak.$(date +%Y%m%d%H%M%S)"
    echo "已备份原 .env"
  fi
  mv "$tmp" "$ENV_FILE"
  chmod 600 "$ENV_FILE"
  save_passphrase "$pass"
  echo "已恢复: $ENV_FILE"
}

case "${1:-}" in
  encrypt) encrypt ;;
  decrypt) decrypt ;;
  -h|--help|"") usage ;;
  *) echo "未知命令: $1" >&2; usage; exit 1 ;;
esac
