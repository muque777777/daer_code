package database

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestRoundActionsBlobPersistence 需要真实 PostgreSQL：
//
//	DAER_TEST_DATABASE_URL='postgres://postgres:localdb@127.0.0.1:5432/daer?sslmode=disable' go test ./pkg/database -run TestRoundActionsBlobPersistence
func TestRoundActionsBlobPersistence(t *testing.T) {
	dsn := os.Getenv("DAER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DAER_TEST_DATABASE_URL 未设置，跳过数据库集成测试")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err = EnsureSchema(ctx, db); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}
	store := New(db)

	roundID := fmt.Sprintf("test-blob-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM daer_round_actions WHERE round_id = $1`, roundID)
		_, _ = db.Exec(`DELETE FROM daer_round_players WHERE round_id = $1`, roundID)
		_, _ = db.Exec(`DELETE FROM daer_rounds WHERE round_id = $1`, roundID)
	})

	actions := []RoundAction{
		{Seq: 1, Type: "deal", Seat: -1, SourceSeat: -1, CardsJSON: `[{"suit":1,"rank":2}]`},
		{Seq: 2, Type: "discard", Seat: 0, SourceSeat: 0, CardsJSON: `[{"suit":2,"rank":7}]`, Detail: "出牌"},
		{Seq: 3, Type: "peng", Seat: 1, SourceSeat: 0, CardsJSON: `[{"suit":1,"rank":9}]`, Detail: "碰"},
	}
	const testUserID = "10000001"
	rec := RoundRecord{
		RoundID: roundID, RoomID: "room-test", GameMode: "classic", RoundNo: 1, RoundsTotal: 1,
		DealerSeat: 0, WinnerSeat: 0, StartedAt: time.Now().Add(-time.Minute), FinishedAt: time.Now(),
	}
	if err = store.SaveRound(ctx, rec, []RoundPlayer{{Seat: 0, UserID: testUserID, Nickname: "甲", Delta: 10, MatchTotal: 10}}, actions); err != nil {
		t.Fatalf("save round: %v", err)
	}

	var blobLen, actionCount int
	if err = db.QueryRowContext(ctx, `SELECT octet_length(a.actions_blob), r.actions_count
		FROM daer_round_actions a
		JOIN daer_rounds r ON r.round_id = a.round_id AND r.finished_at = a.finished_at
		WHERE a.round_id = $1`, roundID).Scan(&blobLen, &actionCount); err != nil {
		t.Fatalf("query blob: %v", err)
	}
	if blobLen == 0 || actionCount != len(actions) {
		t.Fatalf("blob 写入异常: len=%d count=%d", blobLen, actionCount)
	}

	detail, err := store.GetRound(ctx, roundID, testUserID)
	if err != nil {
		t.Fatalf("get round: %v", err)
	}
	if !reflect.DeepEqual(detail.Actions, actions) {
		t.Fatalf("读取动作不一致:\n got=%+v\nwant=%+v", detail.Actions, actions)
	}

	// 当前时间所在分区应已登记。
	var partitions int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM daer_history_partitions
		WHERE parent_table IN ('daer_rounds', 'daer_round_players', 'daer_round_actions')`).Scan(&partitions); err != nil {
		t.Fatalf("query partitions: %v", err)
	}
	if partitions == 0 {
		t.Fatal("分区元数据为空")
	}
}

// TestHistoryPartitionRetention 验证超过保留期的分区会被维护任务删除。
func TestHistoryPartitionRetention(t *testing.T) {
	dsn := os.Getenv("DAER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DAER_TEST_DATABASE_URL 未设置，跳过数据库集成测试")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err = EnsureSchema(ctx, db); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}

	const name = "daer_round_actions_p20200101"
	cleanup := func() {
		_, _ = db.Exec(`DROP TABLE IF EXISTS ` + name)
		_, _ = db.Exec(`DELETE FROM daer_history_partitions WHERE partition_name = $1`, name)
	}
	cleanup()
	defer cleanup()

	if _, err = db.ExecContext(ctx, `CREATE TABLE `+name+` PARTITION OF daer_round_actions
		FOR VALUES FROM ('2020-01-01 00:00:00+08:00') TO ('2020-01-02 00:00:00+08:00')`); err != nil {
		t.Fatalf("create old partition: %v", err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO daer_history_partitions
		(partition_name, parent_table, period_start, period_end)
		VALUES ($1, 'daer_round_actions', '2020-01-01 00:00:00+08:00', '2020-01-02 00:00:00+08:00')`, name); err != nil {
		t.Fatalf("insert partition meta: %v", err)
	}

	store := New(db)
	if err = store.EnsureHistoryPartitions(ctx, time.Now()); err != nil {
		t.Fatalf("ensure partitions: %v", err)
	}

	var exists bool
	if err = db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
		t.Fatalf("check old partition: %v", err)
	}
	if exists {
		t.Fatal("超过保留期的分区未被删除")
	}
	var metaCount int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM daer_history_partitions WHERE partition_name = $1`, name).Scan(&metaCount); err != nil {
		t.Fatalf("check old partition meta: %v", err)
	}
	if metaCount != 0 {
		t.Fatal("过期分区的元数据未被清理")
	}
}
