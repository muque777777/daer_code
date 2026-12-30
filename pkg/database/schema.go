package database

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// schemaBaselineVersion 是 MySQL 基线的版本号；全部表结构合并为一份最终形态 DDL。
const schemaBaselineVersion = 21

// schemaLockName 是执行 schema 变更时使用的 MySQL 命名锁。
const schemaLockName = "daer_schema"

// sqlExecer 抽象 *sql.DB / *sql.Conn / *sql.Tx 的查询与执行能力，
// 便于 schema 与分区维护在不同连接作用域复用。
type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// indexSpec 描述一个需要按 information_schema 判断是否存在的索引。
type indexSpec struct {
	table string
	name  string
	ddl   string
}

// columnSpec 描述一个需要按 information_schema 判断是否存在的列，
// 用于给已建库补列；新建库由 mysqlTables 直接建出。
type columnSpec struct {
	table  string
	column string
	ddl    string
}

// mysqlTables 是最终形态的表结构，全部幂等。
// 时间统一 DATETIME(6) 且存 UTC；ID 类文本列使用 ascii_bin 以保证大小写敏感并节省索引空间。
var mysqlTables = []string{
	`CREATE TABLE IF NOT EXISTS daer_users (
		user_id BIGINT NOT NULL AUTO_INCREMENT,
		openid VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		unionid VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		device_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		nickname VARCHAR(64) NOT NULL DEFAULT '',
		avatar_url VARCHAR(1024) NOT NULL DEFAULT '',
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		last_login_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		banned_at DATETIME(6) NULL,
		ban_until DATETIME(6) NULL,
		ban_reason VARCHAR(255) NOT NULL DEFAULT '',
		is_bot TINYINT(1) NOT NULL DEFAULT 0,
		bot_kind VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		openid_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin
			GENERATED ALWAYS AS (NULLIF(openid, '')) STORED,
		device_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin
			GENERATED ALWAYS AS (NULLIF(device_id, '')) STORED,
		PRIMARY KEY (user_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci AUTO_INCREMENT=10000000`,

	`CREATE TABLE IF NOT EXISTS daer_refresh_tokens (
		token_hash VARBINARY(32) NOT NULL,
		user_id BIGINT NOT NULL,
		session_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		device VARCHAR(64) NOT NULL DEFAULT '',
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		expires_at DATETIME(6) NOT NULL,
		revoked_at DATETIME(6) NULL,
		PRIMARY KEY (token_hash),
		CONSTRAINT fk_daer_refresh_tokens_user FOREIGN KEY (user_id)
			REFERENCES daer_users (user_id) ON DELETE CASCADE
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_wallets (
		user_id BIGINT NOT NULL,
		diamonds INT NOT NULL DEFAULT 0,
		total_recharged INT NOT NULL DEFAULT 0,
		updated_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (user_id),
		CONSTRAINT chk_daer_wallets_diamonds CHECK (diamonds >= 0)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_diamond_ledger (
		ledger_id BIGINT NOT NULL AUTO_INCREMENT,
		user_id BIGINT NOT NULL,
		delta INT NOT NULL,
		balance_after INT NOT NULL,
		reason VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		ref_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		ref_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin
			GENERATED ALWAYS AS (NULLIF(ref_id, '')) STORED,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (ledger_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_shop_products (
		product_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		kind VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		name VARCHAR(128) NOT NULL,
		description VARCHAR(512) NOT NULL DEFAULT '',
		diamonds INT NOT NULL DEFAULT 0,
		bonus_diamonds INT NOT NULL DEFAULT 0,
		price_fen INT NOT NULL DEFAULT 0,
		icon_url VARCHAR(1024) NOT NULL DEFAULT '',
		sort_order SMALLINT NOT NULL DEFAULT 0,
		active TINYINT(1) NOT NULL DEFAULT 1,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		updated_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (product_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_payment_orders (
		out_trade_no VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		user_id BIGINT NOT NULL,
		product_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		product_name VARCHAR(128) NOT NULL DEFAULT '',
		diamonds INT NOT NULL,
		bonus_diamonds INT NOT NULL DEFAULT 0,
		amount_fen INT NOT NULL,
		status VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		prepay_id VARCHAR(128) NOT NULL DEFAULT '',
		transaction_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		client_order_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		txn_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin
			GENERATED ALWAYS AS (NULLIF(transaction_id, '')) STORED,
		client_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin
			GENERATED ALWAYS AS (NULLIF(client_order_id, '')) STORED,
		paid_at DATETIME(6) NULL,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		updated_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (out_trade_no)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_item_orders (
		order_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		user_id BIGINT NOT NULL,
		product_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		diamonds INT NOT NULL,
		quantity SMALLINT NOT NULL DEFAULT 1,
		status VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		client_order_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		client_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin
			GENERATED ALWAYS AS (NULLIF(client_order_id, '')) STORED,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		updated_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (order_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_user_items (
		user_id BIGINT NOT NULL,
		product_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		quantity INT NOT NULL DEFAULT 0,
		updated_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (user_id, product_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_competitions (
		competition_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		owner_id BIGINT NOT NULL,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		ended_at DATETIME(6) NULL,
		PRIMARY KEY (competition_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_competition_members (
		competition_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		user_id BIGINT NOT NULL,
		nickname VARCHAR(64) NOT NULL DEFAULT '',
		status VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		applied_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		joined_at DATETIME(6) NULL,
		updated_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (competition_id, user_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_group_codes (
		code VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		group_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		group_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin
			GENERATED ALWAYS AS (NULLIF(group_id, '')) STORED,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (code)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_sessions (
		session_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		room_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		competition_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		game_mode VARCHAR(32) NOT NULL DEFAULT '',
		rounds_total SMALLINT NOT NULL,
		completed_rounds SMALLINT NOT NULL,
		aborted TINYINT(1) NOT NULL DEFAULT 0,
		end_reason VARCHAR(64) NOT NULL DEFAULT '',
		started_at DATETIME(6) NOT NULL,
		finished_at DATETIME(6) NOT NULL,
		PRIMARY KEY (session_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_session_players (
		session_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		seat SMALLINT NOT NULL,
		user_id BIGINT NOT NULL,
		total_delta INT NOT NULL DEFAULT 0,
		rank_no SMALLINT NOT NULL DEFAULT 0,
		PRIMARY KEY (session_id, seat),
		CONSTRAINT fk_daer_session_players_session FOREIGN KEY (session_id)
			REFERENCES daer_sessions (session_id) ON DELETE CASCADE
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_rounds (
		round_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		room_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		session_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		competition_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		game_mode VARCHAR(32) NOT NULL DEFAULT '',
		round_no SMALLINT NOT NULL,
		rounds_total SMALLINT NOT NULL,
		dealer_seat SMALLINT NOT NULL,
		reason VARCHAR(32) NOT NULL DEFAULT '',
		winner_seat SMALLINT NOT NULL DEFAULT -1,
		discarder_seat SMALLINT NOT NULL DEFAULT -1,
		hu_shu SMALLINT NOT NULL DEFAULT 0,
		special VARCHAR(64) NOT NULL DEFAULT '',
		bao_type VARCHAR(32) NOT NULL DEFAULT '',
		final_round TINYINT(1) NOT NULL DEFAULT 0,
		started_at DATETIME(6) NOT NULL,
		finished_at DATETIME(6) NOT NULL,
		actions_count SMALLINT NOT NULL DEFAULT 0,
		settle_json MEDIUMTEXT NULL,
		rules_json TEXT NULL,
		PRIMARY KEY (round_id, finished_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
	PARTITION BY RANGE COLUMNS(finished_at) (
		PARTITION pmax VALUES LESS THAN (MAXVALUE)
	)`,

	`CREATE TABLE IF NOT EXISTS daer_round_players (
		round_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		seat SMALLINT NOT NULL,
		user_id BIGINT NOT NULL,
		delta INT NOT NULL DEFAULT 0,
		match_total INT NOT NULL DEFAULT 0,
		is_winner TINYINT(1) NOT NULL DEFAULT 0,
		finished_at DATETIME(6) NOT NULL,
		PRIMARY KEY (round_id, seat, finished_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
	PARTITION BY RANGE COLUMNS(finished_at) (
		PARTITION pmax VALUES LESS THAN (MAXVALUE)
	)`,

	`CREATE TABLE IF NOT EXISTS daer_round_actions (
		round_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		finished_at DATETIME(6) NOT NULL,
		actions_blob MEDIUMBLOB NOT NULL,
		PRIMARY KEY (round_id, finished_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci
	PARTITION BY RANGE COLUMNS(finished_at) (
		PARTITION pmax VALUES LESS THAN (MAXVALUE)
	)`,

	`CREATE TABLE IF NOT EXISTS daer_metric_buckets (
		bucket_at DATETIME(6) NOT NULL,
		metric VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		sample_count INT NOT NULL DEFAULT 0,
		value_sum DOUBLE NOT NULL DEFAULT 0,
		value_max DOUBLE NOT NULL DEFAULT 0,
		counter_total BIGINT NOT NULL DEFAULT 0,
		PRIMARY KEY (bucket_at, metric)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_anti_cheat_events (
		id BIGINT NOT NULL AUTO_INCREMENT,
		room_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		session_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		user_a VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		user_b VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		score SMALLINT NOT NULL DEFAULT 0,
		level SMALLINT NOT NULL DEFAULT 0,
		reasons JSON NOT NULL DEFAULT (JSON_ARRAY()),
		distance_m DOUBLE NOT NULL DEFAULT 0,
		same_ip TINYINT(1) NOT NULL DEFAULT 0,
		ip_a_masked VARCHAR(64) NOT NULL DEFAULT '',
		ip_b_masked VARCHAR(64) NOT NULL DEFAULT '',
		status SMALLINT NOT NULL DEFAULT 0,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_user_bans (
		id BIGINT NOT NULL AUTO_INCREMENT,
		user_id BIGINT NOT NULL,
		action VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		reason VARCHAR(255) NOT NULL DEFAULT '',
		operator VARCHAR(64) NOT NULL DEFAULT '',
		source_ip VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		expires_at DATETIME(6) NULL,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (id),
		CONSTRAINT fk_daer_user_bans_user FOREIGN KEY (user_id)
			REFERENCES daer_users (user_id) ON DELETE CASCADE
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_voice_messages (
		id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		user_id BIGINT NOT NULL,
		room_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		object_key VARCHAR(255) NOT NULL,
		content_type VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		duration_ms INT NOT NULL DEFAULT 0,
		size_bytes INT NOT NULL DEFAULT 0,
		status VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'pending',
		trace_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		revoke_reason VARCHAR(255) NOT NULL DEFAULT '',
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		expires_at DATETIME(6) NOT NULL,
		checked_at DATETIME(6) NULL,
		deleted_at DATETIME(6) NULL,
		PRIMARY KEY (id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_media_assets (
		id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		asset_type VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		original_name VARCHAR(255) NOT NULL DEFAULT '',
		object_key VARCHAR(1024) NOT NULL,
		storage_kind VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'local',
		content_type VARCHAR(100) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		size_bytes BIGINT NOT NULL,
		width INT NOT NULL DEFAULT 0,
		height INT NOT NULL DEFAULT 0,
		duration_ms BIGINT NOT NULL DEFAULT 0,
		status VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'ready',
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		deleted_at DATETIME(6) NULL,
		PRIMARY KEY (id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_preset_deals (
		id BIGINT NOT NULL AUTO_INCREMENT,
		name VARCHAR(128) NOT NULL,
		source VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'manual',
		source_ref VARCHAR(128) NOT NULL DEFAULT '',
		dealer_seat SMALLINT NOT NULL DEFAULT 0,
		cards JSON NOT NULL,
		note VARCHAR(512) NOT NULL DEFAULT '',
		created_by VARCHAR(64) NOT NULL DEFAULT 'admin',
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		updated_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_round_deals (
		round_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		room_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		dealer_seat SMALLINT NOT NULL DEFAULT 0,
		cards JSON NOT NULL,
		deck_hash VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (round_id)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,

	`CREATE TABLE IF NOT EXISTS daer_history_partitions (
		partition_name VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		parent_table VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		period_start DATETIME(6) NOT NULL,
		period_end DATETIME(6) NOT NULL,
		created_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (partition_name)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`,
}

// mysqlIndexes 通过 information_schema.statistics 判断后创建，兼容 MySQL 无 CREATE INDEX IF NOT EXISTS。
var mysqlIndexes = []indexSpec{
	{"daer_users", "uq_daer_users_openid", `CREATE UNIQUE INDEX uq_daer_users_openid ON daer_users (openid_key)`},
	{"daer_users", "uq_daer_users_device", `CREATE UNIQUE INDEX uq_daer_users_device ON daer_users (device_key)`},
	{"daer_users", "idx_daer_users_last_login", `CREATE INDEX idx_daer_users_last_login ON daer_users (last_login_at DESC)`},
	{"daer_users", "idx_daer_users_bots", `CREATE INDEX idx_daer_users_bots ON daer_users (bot_kind)`},

	{"daer_refresh_tokens", "idx_daer_refresh_tokens_user", `CREATE INDEX idx_daer_refresh_tokens_user ON daer_refresh_tokens (user_id)`},

	{"daer_diamond_ledger", "uq_daer_diamond_ledger_ref", `CREATE UNIQUE INDEX uq_daer_diamond_ledger_ref ON daer_diamond_ledger (reason, ref_key)`},
	{"daer_diamond_ledger", "idx_daer_diamond_ledger_user", `CREATE INDEX idx_daer_diamond_ledger_user ON daer_diamond_ledger (user_id, created_at DESC, ledger_id DESC)`},
	{"daer_diamond_ledger", "idx_daer_diamond_ledger_created", `CREATE INDEX idx_daer_diamond_ledger_created ON daer_diamond_ledger (created_at DESC)`},

	{"daer_payment_orders", "uq_daer_payment_orders_txn", `CREATE UNIQUE INDEX uq_daer_payment_orders_txn ON daer_payment_orders (txn_key)`},
	{"daer_payment_orders", "uq_daer_payment_orders_client", `CREATE UNIQUE INDEX uq_daer_payment_orders_client ON daer_payment_orders (user_id, client_key)`},
	{"daer_payment_orders", "idx_daer_payment_orders_user", `CREATE INDEX idx_daer_payment_orders_user ON daer_payment_orders (user_id, created_at DESC, out_trade_no DESC)`},
	{"daer_payment_orders", "idx_daer_payment_orders_paid_at", `CREATE INDEX idx_daer_payment_orders_paid_at ON daer_payment_orders (paid_at)`},
	{"daer_payment_orders", "idx_daer_payment_orders_user_paid", `CREATE INDEX idx_daer_payment_orders_user_paid ON daer_payment_orders (user_id, paid_at DESC)`},

	{"daer_item_orders", "uq_daer_item_orders_client", `CREATE UNIQUE INDEX uq_daer_item_orders_client ON daer_item_orders (user_id, client_key)`},
	{"daer_item_orders", "idx_daer_item_orders_user", `CREATE INDEX idx_daer_item_orders_user ON daer_item_orders (user_id, created_at DESC)`},

	{"daer_competitions", "idx_daer_competitions_owner", `CREATE INDEX idx_daer_competitions_owner ON daer_competitions (owner_id)`},
	{"daer_competition_members", "idx_daer_competition_members_user", `CREATE INDEX idx_daer_competition_members_user ON daer_competition_members (user_id, status)`},
	{"daer_competition_members", "idx_daer_competition_members_competition", `CREATE INDEX idx_daer_competition_members_competition ON daer_competition_members (competition_id, status)`},

	{"daer_group_codes", "idx_daer_group_codes_group", `CREATE UNIQUE INDEX idx_daer_group_codes_group ON daer_group_codes (group_key)`},

	{"daer_sessions", "idx_daer_sessions_finished", `CREATE INDEX idx_daer_sessions_finished ON daer_sessions (finished_at DESC, session_id DESC)`},
	{"daer_sessions", "idx_daer_sessions_competition", `CREATE INDEX idx_daer_sessions_competition ON daer_sessions (competition_id, finished_at)`},
	{"daer_session_players", "idx_daer_session_players_user", `CREATE INDEX idx_daer_session_players_user ON daer_session_players (user_id, session_id)`},

	{"daer_rounds", "idx_daer_rounds_finished", `CREATE INDEX idx_daer_rounds_finished ON daer_rounds (finished_at DESC, round_id DESC)`},
	{"daer_rounds", "idx_daer_rounds_room", `CREATE INDEX idx_daer_rounds_room ON daer_rounds (room_id, finished_at DESC)`},
	{"daer_rounds", "idx_daer_rounds_competition", `CREATE INDEX idx_daer_rounds_competition ON daer_rounds (competition_id, finished_at)`},
	{"daer_rounds", "idx_daer_rounds_session", `CREATE INDEX idx_daer_rounds_session ON daer_rounds (session_id)`},
	{"daer_round_players", "idx_daer_round_players_user", `CREATE INDEX idx_daer_round_players_user ON daer_round_players (user_id, finished_at DESC)`},

	{"daer_anti_cheat_events", "idx_daer_anti_cheat_events_pair", `CREATE INDEX idx_daer_anti_cheat_events_pair ON daer_anti_cheat_events (user_a, user_b, created_at DESC)`},
	{"daer_anti_cheat_events", "idx_daer_anti_cheat_events_created", `CREATE INDEX idx_daer_anti_cheat_events_created ON daer_anti_cheat_events (created_at DESC)`},

	{"daer_user_bans", "idx_daer_user_bans_user", `CREATE INDEX idx_daer_user_bans_user ON daer_user_bans (user_id, created_at DESC)`},

	{"daer_voice_messages", "idx_daer_voice_messages_user", `CREATE INDEX idx_daer_voice_messages_user ON daer_voice_messages (user_id, created_at DESC)`},
	{"daer_voice_messages", "idx_daer_voice_messages_trace", `CREATE INDEX idx_daer_voice_messages_trace ON daer_voice_messages (trace_id)`},
	{"daer_voice_messages", "idx_daer_voice_messages_expired", `CREATE INDEX idx_daer_voice_messages_expired ON daer_voice_messages (deleted_at, expires_at)`},

	{"daer_media_assets", "idx_daer_media_assets_created", `CREATE INDEX idx_daer_media_assets_created ON daer_media_assets (status, created_at DESC, id)`},
	{"daer_media_assets", "idx_daer_media_assets_type", `CREATE INDEX idx_daer_media_assets_type ON daer_media_assets (asset_type, status, created_at DESC, id)`},

	{"daer_preset_deals", "idx_daer_preset_deals_updated", `CREATE INDEX idx_daer_preset_deals_updated ON daer_preset_deals (updated_at DESC)`},
	{"daer_round_deals", "idx_daer_round_deals_created", `CREATE INDEX idx_daer_round_deals_created ON daer_round_deals (created_at)`},

	{"daer_history_partitions", "idx_daer_history_partitions_parent_end", `CREATE INDEX idx_daer_history_partitions_parent_end ON daer_history_partitions (parent_table, period_end)`},
}

// mysqlColumns 是基线之外追加的列；已建库启动时按 information_schema 补齐，新建库已包含。
var mysqlColumns = []columnSpec{
	{"daer_rounds", "settle_json", `ALTER TABLE daer_rounds ADD COLUMN settle_json MEDIUMTEXT NULL AFTER actions_count`},
	{"daer_rounds", "rules_json", `ALTER TABLE daer_rounds ADD COLUMN rules_json TEXT NULL AFTER settle_json`},
}

// mysqlSeedStatements 写入默认商品；重复执行保持幂等。
var mysqlSeedStatements = []string{
	`INSERT INTO daer_shop_products (
		product_id, kind, name, description, diamonds, bonus_diamonds, price_fen, sort_order, active
	) VALUES
		('diamond_60', 'recharge', '60 钻石', '基础充值', 60, 0, 600, 10, 1),
		('diamond_300', 'recharge', '300 钻石', '赠送 30 钻石', 300, 30, 3000, 20, 1),
		('diamond_680', 'recharge', '680 钻石', '赠送 68 钻石', 680, 68, 6800, 30, 1),
		('diamond_1280', 'recharge', '1280 钻石', '赠送 128 钻石', 1280, 128, 12800, 40, 1),
		('diamond_3280', 'recharge', '3280 钻石', '赠送 328 钻石', 3280, 328, 32800, 50, 1),
		('diamond_6480', 'recharge', '6480 钻石', '赠送 648 钻石', 6480, 648, 64800, 60, 1)
	ON DUPLICATE KEY UPDATE product_id = product_id`,

	`INSERT INTO daer_shop_products (
		product_id, kind, name, description, diamonds, bonus_diamonds, price_fen, sort_order, active
	) VALUES
		('item_rename_card', 'item', '改名卡', '修改一次昵称', 50, 0, 0, 110, 1),
		('item_lucky_charm', 'item', '幸运符', '个人主页展示的幸运装饰', 80, 0, 0, 120, 1),
		('item_avatar_frame', 'item', '头像框', '个人主页展示专属头像框', 120, 0, 0, 130, 1),
		('item_gold_table', 'item', '金桌体验卡', '解锁金色牌桌皮肤（体验）', 200, 0, 0, 140, 1)
	ON DUPLICATE KEY UPDATE product_id = product_id`,
}

// EnsureSchema 在独占连接上串行执行基线 DDL：
// 使用 GET_LOCK 防止多节点并发建表；MySQL 的 DDL 会隐式提交，不能包在事务里。
func EnsureSchema(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire schema connection: %w", err)
	}
	defer conn.Close()

	var acquired sql.NullInt64
	if err = conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 60)`, schemaLockName).Scan(&acquired); err != nil {
		return fmt.Errorf("acquire schema lock: %w", err)
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		return fmt.Errorf("acquire schema lock: timeout")
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `DO RELEASE_LOCK(?)`, schemaLockName)
	}()

	if _, err = conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INT NOT NULL,
		applied_at DATETIME(6) NOT NULL DEFAULT (UTC_TIMESTAMP(6)),
		PRIMARY KEY (version)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	var applied int
	if err = conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, schemaBaselineVersion).Scan(&applied); err != nil {
		return fmt.Errorf("query schema_migrations: %w", err)
	}

	if applied == 0 {
		for _, ddl := range mysqlTables {
			if _, err = conn.ExecContext(ctx, ddl); err != nil {
				return fmt.Errorf("create table: %w", err)
			}
		}
		for _, index := range mysqlIndexes {
			if err = ensureIndex(ctx, conn, index); err != nil {
				return err
			}
		}
		for _, seed := range mysqlSeedStatements {
			if _, err = conn.ExecContext(ctx, seed); err != nil {
				return fmt.Errorf("seed shop products: %w", err)
			}
		}
		if _, err = conn.ExecContext(ctx,
			`INSERT INTO schema_migrations (version) VALUES (?) ON DUPLICATE KEY UPDATE version = version`,
			schemaBaselineVersion); err != nil {
			return fmt.Errorf("record schema migration: %w", err)
		}
	}

	// 追加列对所有库（含已建库）都做一次存在性检查，保证新增字段随版本自动补齐。
	for _, column := range mysqlColumns {
		if err = ensureColumn(ctx, conn, column); err != nil {
			return err
		}
	}

	// 分区必须与 schema 同锁域内建好，避免首启写路径落空。
	if err = withNamedLock(ctx, conn, historyPartitionLockName, func() error {
		return ensurePartitionWindow(ctx, conn, DefaultHistoryRetention(), time.Now())
	}); err != nil {
		return fmt.Errorf("ensure history partitions: %w", err)
	}
	return nil
}

// ensureIndex 根据 information_schema.statistics 判断索引是否存在。
func ensureIndex(ctx context.Context, exec sqlExecer, index indexSpec) error {
	var exists int
	if err := exec.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.statistics
		WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?`,
		index.table, index.name).Scan(&exists); err != nil {
		return fmt.Errorf("inspect index %s: %w", index.name, err)
	}
	if exists > 0 {
		return nil
	}
	if _, err := exec.ExecContext(ctx, index.ddl); err != nil {
		return fmt.Errorf("create index %s: %w", index.name, err)
	}
	return nil
}

// ensureColumn 根据 information_schema.columns 判断列是否存在，缺失时执行 ALTER。
func ensureColumn(ctx context.Context, exec sqlExecer, column columnSpec) error {
	var exists int
	if err := exec.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns
		WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`,
		column.table, column.column).Scan(&exists); err != nil {
		return fmt.Errorf("inspect column %s.%s: %w", column.table, column.column, err)
	}
	if exists > 0 {
		return nil
	}
	if _, err := exec.ExecContext(ctx, column.ddl); err != nil {
		return fmt.Errorf("add column %s.%s: %w", column.table, column.column, err)
	}
	return nil
}

// withNamedLock 在指定连接上持有 MySQL 命名锁执行 fn。
func withNamedLock(ctx context.Context, conn *sql.Conn, name string, fn func() error) error {
	var acquired sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 60)`, name).Scan(&acquired); err != nil {
		return fmt.Errorf("acquire lock %s: %w", name, err)
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		return fmt.Errorf("acquire lock %s: timeout", name)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `DO RELEASE_LOCK(?)`, name)
	}()
	return fn()
}
