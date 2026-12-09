#!/usr/bin/env bash
# 双机切换同步：daer_code、web-client、workspace 三个仓库。
#
# 用法:
#   ./scripts/sync.sh           # 查看三个仓库的分支与同步状态
#   ./scripts/sync.sh arrive    # 到一台机器后拉取（要求工作区干净）
#   ./scripts/sync.sh leave     # 离开一台机器前推送（要求已提交）
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WS_ROOT="$(dirname "$ROOT")"
MODE="${1:-status}"
FAIL=0

repo_label() {
  case "$1" in
    "$ROOT") echo "daer_code" ;;
    "$WS_ROOT/web-client") echo "web-client" ;;
    *) echo "workspace" ;;
  esac
}

is_repo() {
  git -C "$1" rev-parse --git-dir >/dev/null 2>&1
}

dirty_count() {
  git -C "$1" status --porcelain | wc -l | tr -d ' '
}

upstream_of() {
  git -C "$1" rev-parse --abbrev-ref '@{u}' 2>/dev/null || true
}

ahead_behind() {
  # 输出: "<behind> <ahead>"，无 upstream 时输出 "0 0"
  local repo="$1" upstream
  upstream="$(upstream_of "$repo")"
  if [[ -z "$upstream" ]]; then
    echo "0 0"
    return 0
  fi
  git -C "$repo" rev-list --left-right --count "$upstream...HEAD" 2>/dev/null | awk '{print $1, $2}'
}

show_status() {
  local repo="$1" label branch dirty behind ahead upstream
  label="$(repo_label "$repo")"
  if ! is_repo "$repo"; then
    printf '%-12s %s\n' "$label" "非 git 仓库，跳过"
    return 0
  fi
  branch="$(git -C "$repo" rev-parse --abbrev-ref HEAD)"
  dirty="$(dirty_count "$repo")"
  upstream="$(upstream_of "$repo")"
  read -r behind ahead < <(ahead_behind "$repo")

  printf '%-12s %-12s' "$label" "$branch"
  if [[ -z "$upstream" ]]; then
    printf ' 无远程跟踪'
  else
    printf ' 落后 %s / 领先 %s' "$behind" "$ahead"
  fi
  if [[ "$dirty" != "0" ]]; then
    printf ' / 未提交 %s' "$dirty"
    FAIL=1
  fi
  printf '\n'
}

env_enc_rev() {
  git -C "$WS_ROOT" rev-parse 'HEAD:secrets/env.enc' 2>/dev/null || true
}

arrive() {
  local before_env revs
  before_env="$(env_enc_rev)"
  for repo in "$ROOT" "$WS_ROOT/web-client" "$WS_ROOT"; do
    local label branch upstream behind ahead dirty
    label="$(repo_label "$repo")"
    if ! is_repo "$repo"; then
      echo "[$label] 非 git 仓库，跳过"
      continue
    fi
    branch="$(git -C "$repo" rev-parse --abbrev-ref HEAD)"
    upstream="$(upstream_of "$repo")"
    dirty="$(dirty_count "$repo")"
    if [[ -z "$upstream" ]]; then
      echo "[$label] $branch 没有远程跟踪分支，跳过拉取"
      continue
    fi
    if [[ "$dirty" != "0" ]]; then
      echo "[$label] 有 $dirty 个未提交改动，跳过拉取；请先提交或 stash"
      FAIL=1
      continue
    fi
    git -C "$repo" fetch --prune --quiet
    read -r behind ahead < <(ahead_behind "$repo")
    if [[ "$behind" != "0" ]]; then
      echo "[$label] 拉取 $behind 个提交"
      git -C "$repo" pull --rebase --quiet
    else
      echo "[$label] 已是最新"
    fi
    if [[ "$ahead" != "0" ]]; then
      echo "[$label] 本地有 $ahead 个提交未推送，离开前记得 sync.sh leave"
    fi
    unset behind ahead
  done
  if [[ -n "$before_env" && "$before_env" != "$(env_enc_rev)" ]]; then
    echo "secrets/env.enc 已更新，执行 ./scripts/env-crypt.sh decrypt 刷新 .env"
  fi
}

leave() {
  for repo in "$ROOT" "$WS_ROOT/web-client" "$WS_ROOT"; do
    local label branch upstream dirty ahead
    label="$(repo_label "$repo")"
    if ! is_repo "$repo"; then
      continue
    fi
    branch="$(git -C "$repo" rev-parse --abbrev-ref HEAD)"
    upstream="$(upstream_of "$repo")"
    dirty="$(dirty_count "$repo")"
    if [[ "$dirty" != "0" ]]; then
      echo "[$label] 有 $dirty 个未提交改动，先提交：git -C $repo status"
      FAIL=1
      continue
    fi
    if [[ -z "$upstream" ]]; then
      echo "[$label] $branch 没有远程跟踪分支，无法推送"
      FAIL=1
      continue
    fi
    read -r _ ahead < <(ahead_behind "$repo")
    if [[ "$ahead" == "0" ]]; then
      echo "[$label] 无需推送"
      continue
    fi
    git -C "$repo" push --quiet
    echo "[$label] 已推送 $ahead 个提交"
  done
}

case "$MODE" in
  status)
    for repo in "$ROOT" "$WS_ROOT/web-client" "$WS_ROOT"; do
      show_status "$repo"
    done
    ;;
  arrive) arrive ;;
  leave) leave ;;
  -h|--help)
    sed -n '2,7p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
    ;;
  *)
    echo "未知命令: $MODE" >&2
    sed -n '2,7p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
    exit 1
    ;;
esac

exit "$FAIL"
