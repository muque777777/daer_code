package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ErrPresetNotFound 表示预设手牌不存在。
var ErrPresetNotFound = errors.New("preset deal not found")

// ErrRoundDealNotFound 表示该牌局没有记录初始牌堆。
var ErrRoundDealNotFound = errors.New("round deal not found")

// PresetDeal 是后台保存的预设手牌；Cards 为 80 张牌，前 60 张按庄家/下家/上家各 20 张，
// 后 20 张为牌墙（wall[0] 先摸）。
type PresetDeal struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	Source     string          `json:"source"`
	SourceRef  string          `json:"source_ref"`
	DealerSeat int             `json:"dealer_seat"`
	Cards      json.RawMessage `json:"cards"`
	Note       string          `json:"note"`
	CreatedBy  string          `json:"created_by"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// RoundDeal 记录一局开局时的完整牌堆，供后台按 round_id 复用。
type RoundDeal struct {
	RoundID    string          `json:"round_id"`
	RoomID     string          `json:"room_id"`
	DealerSeat int             `json:"dealer_seat"`
	Cards      json.RawMessage `json:"cards"`
	DeckHash   string          `json:"deck_hash"`
	CreatedAt  time.Time       `json:"created_at"`
}

// CreatePresetDeal 保存一条预设手牌。
func (s *Store) CreatePresetDeal(ctx context.Context, preset PresetDeal) (PresetDeal, error) {
	if len(preset.Cards) == 0 {
		preset.Cards = json.RawMessage("[]")
	}
	if preset.Source == "" {
		preset.Source = "manual"
	}
	if preset.CreatedBy == "" {
		preset.CreatedBy = "admin"
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO daer_preset_deals (name, source, source_ref, dealer_seat, cards, note, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		preset.Name, preset.Source, preset.SourceRef, preset.DealerSeat, string(preset.Cards), preset.Note, preset.CreatedBy)
	if err != nil {
		return PresetDeal{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return PresetDeal{}, err
	}
	if err = s.db.QueryRowContext(ctx, `SELECT created_at, updated_at
		FROM daer_preset_deals WHERE id = ?`, id).Scan(&preset.CreatedAt, &preset.UpdatedAt); err != nil {
		return PresetDeal{}, err
	}
	preset.ID = id
	return preset, nil
}

// UpdatePresetDeal 覆盖预设的名称、庄家、牌堆与备注。
func (s *Store) UpdatePresetDeal(ctx context.Context, preset PresetDeal) error {
	if len(preset.Cards) == 0 {
		preset.Cards = json.RawMessage("[]")
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE daer_preset_deals
		SET name = ?, dealer_seat = ?, cards = ?, note = ?, updated_at = UTC_TIMESTAMP(6)
		WHERE id = ?`,
		preset.Name, preset.DealerSeat, string(preset.Cards), preset.Note, preset.ID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// MySQL 对内容未变化的 UPDATE 返回 0，需要区分“不存在”与“无变化”。
		var exists bool
		if err = s.db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM daer_preset_deals WHERE id = ?)`, preset.ID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrPresetNotFound
		}
	}
	return nil
}

// DeletePresetDeal 删除预设。
func (s *Store) DeletePresetDeal(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM daer_preset_deals WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrPresetNotFound
	}
	return nil
}

// GetPresetDeal 按 ID 查询预设。
func (s *Store) GetPresetDeal(ctx context.Context, id int64) (PresetDeal, error) {
	var preset PresetDeal
	var cards []byte
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, source, source_ref, dealer_seat, cards, note, created_by, created_at, updated_at
		FROM daer_preset_deals WHERE id = ?`, id,
	).Scan(&preset.ID, &preset.Name, &preset.Source, &preset.SourceRef, &preset.DealerSeat,
		&cards, &preset.Note, &preset.CreatedBy, &preset.CreatedAt, &preset.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return PresetDeal{}, ErrPresetNotFound
	}
	if err != nil {
		return PresetDeal{}, err
	}
	preset.Cards = json.RawMessage(cards)
	return preset, nil
}

// ListPresetDeals 分页查询预设，keyword 匹配名称或备注。
func (s *Store) ListPresetDeals(ctx context.Context, keyword string, page, pageSize int) ([]PresetDeal, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 20
	}
	keyword = strings.TrimSpace(keyword)
	where := ""
	args := []any{}
	if keyword != "" {
		where = " WHERE name LIKE ? OR note LIKE ?"
		args = append(args, "%"+keyword+"%", "%"+keyword+"%")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM daer_preset_deals`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, pageSize, (page-1)*pageSize)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, source, source_ref, dealer_seat, cards, note, created_by, created_at, updated_at
		FROM daer_preset_deals`+where+`
		ORDER BY updated_at DESC, id DESC
		LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]PresetDeal, 0, pageSize)
	for rows.Next() {
		var preset PresetDeal
		var cards []byte
		if err := rows.Scan(&preset.ID, &preset.Name, &preset.Source, &preset.SourceRef, &preset.DealerSeat,
			&cards, &preset.Note, &preset.CreatedBy, &preset.CreatedAt, &preset.UpdatedAt); err != nil {
			return nil, 0, err
		}
		preset.Cards = json.RawMessage(cards)
		items = append(items, preset)
	}
	return items, total, rows.Err()
}

// SaveRoundDeal 记录一局开局牌堆；同一局重复写入时忽略。
func (s *Store) SaveRoundDeal(ctx context.Context, deal RoundDeal) error {
	if len(deal.Cards) == 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO daer_round_deals (round_id, room_id, dealer_seat, cards, deck_hash)
		VALUES (?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE round_id = round_id`,
		deal.RoundID, deal.RoomID, deal.DealerSeat, string(deal.Cards), deal.DeckHash)
	return err
}

// GetRoundDeal 按牌局 ID 查询开局牌堆。
func (s *Store) GetRoundDeal(ctx context.Context, roundID string) (RoundDeal, error) {
	var deal RoundDeal
	var cards []byte
	err := s.db.QueryRowContext(ctx, `
		SELECT round_id, room_id, dealer_seat, cards, deck_hash, created_at
		FROM daer_round_deals WHERE round_id = ?`, roundID,
	).Scan(&deal.RoundID, &deal.RoomID, &deal.DealerSeat, &cards, &deal.DeckHash, &deal.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return RoundDeal{}, ErrRoundDealNotFound
	}
	if err != nil {
		return RoundDeal{}, err
	}
	deal.Cards = json.RawMessage(cards)
	return deal, nil
}
