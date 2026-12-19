#!/usr/bin/env bash
# 数据库边界校验：SQL 只允许出现在 pkg/database，存储层不得反向依赖业务包。
#
# 用法:
#   ./scripts/check-db-boundary.sh
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

FAIL=0
SQL_RE='(CREATE|ALTER|DROP)[[:space:]]+(TABLE|INDEX|DATABASE)|INSERT[[:space:]]+INTO|DELETE[[:space:]]+FROM|UPDATE[[:space:]]+[A-Za-z_][A-Za-z0-9_]*[[:space:]]+SET|SELECT[[:space:]].*[[:space:]]+FROM'

report() {
  echo "$1" >&2
  FAIL=1
}

# 1. SQL 只能出现在 pkg/database；internal/cmd 中不允许拼 SQL。
sql_hits="$(grep -rnE --include='*.go' "$SQL_RE" internal cmd 2>/dev/null | grep -vE '^[^:]+:[0-9]+:[[:space:]]*//' || true)"
if [[ -n "$sql_hits" ]]; then
  report "发现 pkg/database 之外的 SQL："
  printf '%s\n' "$sql_hits" >&2
fi

# 2. database/sql 与 MySQL 驱动只允许在 pkg/database 和进程装配入口使用。
sql_import_hits="$(grep -rnE --include='*.go' '"(database/sql|github.com/go-sql-driver/mysql)"' internal cmd 2>/dev/null | grep -vE '^cmd/daer/main\.go:' || true)"
if [[ -n "$sql_import_hits" ]]; then
  report "发现 pkg/database 之外的 database/sql 或 MySQL 驱动引用："
  printf '%s\n' "$sql_import_hits" >&2
fi

# 3. 存储层不得反向依赖 internal/cmd，避免 pkg 与业务包形成环。
reverse_hits="$(grep -rnE --include='*.go' 'daer_code/(internal|cmd)/' pkg/database pkg/cache 2>/dev/null || true)"
if [[ -n "$reverse_hits" ]]; then
  report "pkg/database 或 pkg/cache 反向依赖了 internal/cmd："
  printf '%s\n' "$reverse_hits" >&2
fi

if [[ "$FAIL" -ne 0 ]]; then
  exit 1
fi

echo "数据库边界 OK：SQL 仅在 pkg/database，存储层无反向依赖。"
