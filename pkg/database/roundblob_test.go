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
	var codec string
	if err = db.QueryRowContext(ctx, `SELECT octet_length(actions_blob), actions_codec, actions_count
		FROM daer_rounds WHERE round_id = $1`, roundID).Scan(&blobLen, &codec, &actionCount); err != nil {
		t.Fatalf("query blob: %v", err)
	}
	if blobLen == 0 || codec != roundActionCodecName || actionCount != len(actions) {
		t.Fatalf("blob 写入异常: len=%d codec=%q count=%d", blobLen, codec, actionCount)
	}

	detail, err := store.GetRound(ctx, roundID, testUserID)
	if err != nil {
		t.Fatalf("get round: %v", err)
	}
	if !reflect.DeepEqual(detail.Actions, actions) {
		t.Fatalf("读取动作不一致:\n got=%+v\nwant=%+v", detail.Actions, actions)
	}

	// 旧表应已被迁移删除。
	var legacyTable bool
	if err = db.QueryRowContext(ctx, `SELECT to_regclass('daer_round_actions') IS NOT NULL`).Scan(&legacyTable); err != nil {
		t.Fatalf("check legacy table: %v", err)
	}
	if legacyTable {
		t.Fatal("daer_round_actions 应已被删除")
	}
}
