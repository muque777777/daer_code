package database

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// openTestDB 连接真实 MySQL；未设置 DAER_TEST_DATABASE_URL 时跳过集成测试。
func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("DAER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DAER_TEST_DATABASE_URL 未设置，跳过数据库集成测试")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// TestRoundActionsBlobPersistence 需要真实 MySQL：
//
//	DAER_TEST_DATABASE_URL='daer:localdb@tcp(127.0.0.1:3306)/daer?charset=utf8mb4&parseTime=true&loc=UTC&time_zone=%27%2B00%3A00%27&transaction_isolation=%27READ-COMMITTED%27' go test ./pkg/database -run TestRoundActionsBlobPersistence
func TestRoundActionsBlobPersistence(t *testing.T) {
	db := openTestDB(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := EnsureSchema(ctx, db); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}
	store := New(db)

	roundID := fmt.Sprintf("test-blob-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM daer_round_actions WHERE round_id = ?`, roundID)
		_, _ = db.Exec(`DELETE FROM daer_round_players WHERE round_id = ?`, roundID)
		_, _ = db.Exec(`DELETE FROM daer_rounds WHERE round_id = ?`, roundID)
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
	if err := store.SaveRound(ctx, rec, []RoundPlayer{{Seat: 0, UserID: testUserID, Delta: 10, MatchTotal: 10}}, actions); err != nil {
		t.Fatalf("save round: %v", err)
	}

	var blobLen, actionCount int
	if err := db.QueryRowContext(ctx, `SELECT LENGTH(a.actions_blob), r.actions_count
		FROM daer_round_actions a
		JOIN daer_rounds r ON r.round_id = a.round_id AND r.finished_at = a.finished_at
		WHERE a.round_id = ?`, roundID).Scan(&blobLen, &actionCount); err != nil {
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
	if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_history_partitions
		WHERE parent_table IN ('daer_rounds', 'daer_round_players', 'daer_round_actions')`).Scan(&partitions); err != nil {
		t.Fatalf("query partitions: %v", err)
	}
	if partitions == 0 {
		t.Fatal("分区元数据为空")
	}
}

// TestHistoryPartitionRetention 验证超过保留期的分区会被维护任务删除。
func TestHistoryPartitionRetention(t *testing.T) {
	db := openTestDB(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := EnsureSchema(ctx, db); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}

	const name = "daer_round_actions_p20200101"
	cleanup := func() {
		_, _ = db.Exec(`ALTER TABLE daer_round_actions DROP PARTITION ` + name)
		_, _ = db.Exec(`DELETE FROM daer_history_partitions WHERE partition_name = ?`, name)
	}
	cleanup()
	defer cleanup()

	// 在高端分裂 pmax 造一个真实分区，再用元数据把它的保留期标记为已过期。
	boundary := time.Now().AddDate(0, 0, 10).UTC().Format("2006-01-02 15:04:05")
	if _, err := db.ExecContext(ctx, `ALTER TABLE daer_round_actions REORGANIZE PARTITION pmax INTO (
		PARTITION `+name+` VALUES LESS THAN ('`+boundary+`'),
		PARTITION pmax VALUES LESS THAN (MAXVALUE))`); err != nil {
		t.Fatalf("create old partition: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO daer_history_partitions
		(partition_name, parent_table, period_start, period_end)
		VALUES (?, 'daer_round_actions', '2020-01-01 00:00:00', '2020-01-02 00:00:00')`, name); err != nil {
		t.Fatalf("insert partition meta: %v", err)
	}

	store := New(db)
	if err := store.EnsureHistoryPartitions(ctx, time.Now()); err != nil {
		t.Fatalf("ensure partitions: %v", err)
	}

	var exists int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.partitions
		WHERE table_schema = DATABASE() AND table_name = 'daer_round_actions' AND partition_name = ?`,
		name).Scan(&exists); err != nil {
		t.Fatalf("check old partition: %v", err)
	}
	if exists != 0 {
		t.Fatal("超过保留期的分区未被删除")
	}
	var metaCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_history_partitions WHERE partition_name = ?`, name).Scan(&metaCount); err != nil {
		t.Fatalf("check old partition meta: %v", err)
	}
	if metaCount != 0 {
		t.Fatal("过期分区的元数据未被清理")
	}
}
