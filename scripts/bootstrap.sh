#!/usr/bin/env bash
# 新机一键恢复开发环境：校验依赖 -> 恢复 .env -> 起 postgres/redis -> 编译 -> 启动 -> 健康检查。
#
# 用法:
#   ./scripts/bootstrap.sh            # 完整执行
#   ./scripts/bootstrap.sh --dry-run  # 只打印将要执行的命令
#
# 依赖: Go、Docker Desktop、make、curl、git；同级目录需已 clone web-client。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WS_ROOT="$(dirname "$ROOT")"
DRY_RUN=0

for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    -h|--help)
      sed -n '2,8p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "未知参数: $arg" >&2
      exit 1
      ;;
  esac
done

step() { printf '\n==> %s\n' "$*"; }
run() {
  if ((DRY_RUN)); then
    printf '[dry-run] %s\n' "$*"
  else
    "$@"
  fi
}

step "检查依赖"
missing=0
for bin in go docker make curl git; do
  if command -v "$bin" >/dev/null 2>&1; then
    printf '  %-7s ok\n' "$bin"
  else
    printf '  %-7s 缺失\n' "$bin"
    missing=1
  fi
done
if ((missing)); then
  echo "请先安装缺失依赖（Go 1.25+、Docker Desktop）后重试" >&2
  exit 1
fi
if ! docker compose version >/dev/null 2>&1; then
  echo "docker compose 不可用，请升级 Docker Desktop" >&2
  exit 1
fi

step "检查目录"
[[ -d "$WS_ROOT/web-client" ]] || echo "提示：同级目录缺少 web-client，后端可启动，网页客户端不可用"
[[ -d "$ROOT/.git" ]] || echo "提示：daer_code 不是 git 仓库，sync.sh 将跳过它"

step "准备 .env"
if [[ -f "$ROOT/.env" ]]; then
  echo "已存在 $ROOT/.env，保持不变"
elif [[ -f "$WS_ROOT/secrets/env.enc" ]]; then
  run "$ROOT/scripts/env-crypt.sh" decrypt
else
  run cp "$ROOT/configs/.env.example" "$ROOT/.env"
  echo "已从 configs/.env.example 生成 .env；请补全 WECHAT_APP_ID / WECHAT_APP_SECRET 等配置" >&2
fi

step "启动 postgres / redis"
run docker compose -f "$ROOT/docker-compose.yml" --env-file "$ROOT/.env" up -d --wait

step "编译"
run make -C "$ROOT" build

step "启动应用"
run "$ROOT/scripts/stack-up.sh"

step "健康检查"
if ((DRY_RUN)); then
  echo "[dry-run] curl http://127.0.0.1:18080/api/v1/health"
  echo "[dry-run] curl http://127.0.0.1:18081/health"
else
  for url in http://127.0.0.1:18080/api/v1/health http://127.0.0.1:18081/health; do
    ok=0
    for _ in $(seq 1 20); do
      if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
        ok=1
        break
      fi
      sleep 1
    done
    if ((ok)); then
      echo "  $url ok"
    else
      echo "  $url 未就绪，查看 run/logs/" >&2
      exit 1
    fi
  done
fi

echo
echo "完成：Admin http://localhost:18082（Token 见 .env 的 DAER_ADMIN_TOKEN）"
