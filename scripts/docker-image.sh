#!/usr/bin/env bash
# 构建或推送不可变服务端镜像。
# 用法：./scripts/docker-image.sh build registry.example.com/daer/server:20261229-abc1234
#       ./scripts/docker-image.sh push  registry.example.com/daer/server:20261229-abc1234
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ACTION="${1:-}"
IMAGE="${2:-}"
shift 2 2>/dev/null || true

if [[ "$ACTION" != "build" && "$ACTION" != "push" ]] || [[ -z "$IMAGE" ]]; then
  echo "用法: $0 <build|push> <完整镜像:版本>" >&2
  exit 2
fi

case "$ACTION" in
  build)
    # 可追加 --build-arg GO_IMAGE=... / ALPINE_IMAGE=... / GOPROXY=... 选择可用镜像源。
    docker build --pull -t "$IMAGE" "$@" -f "$ROOT/Dockerfile" "$ROOT"
    docker image inspect "$IMAGE" --format 'image={{index .RepoTags 0}} size={{.Size}}'
    ;;
  push)
    if [[ "$IMAGE" == *":latest" || "$IMAGE" != *:* ]]; then
      echo "推送必须使用不可变版本标签，禁止使用 latest 或省略标签" >&2
      exit 1
    fi
    docker push "$IMAGE"
    ;;
esac
