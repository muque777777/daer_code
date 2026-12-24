package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/testcfg"
	"github.com/muque777777/daer_code/pkg/database"
)

// TestConfigStore 提供测试比赛标记与测试房发牌配置；由 internal/testcfg.Store 实现。
type TestConfigStore interface {
	ListCompetitions(ctx context.Context) ([]string, error)
	AddCompetition(ctx context.Context, competitionID string) error
	RemoveCompetition(ctx context.Context, competitionID string) error
	ListTestRooms(ctx context.Context, competitionID string) ([]string, error)
	RemoveTestRoom(ctx context.Context, competitionID, roomID string) error
	GetDeal(ctx context.Context, roomID string) (*testcfg.DealConfig, error)
	SetDeal(ctx context.Context, roomID string, cfg testcfg.DealConfig) error
	DeleteDeal(ctx context.Context, roomID string) error
	ListDealLog(ctx context.Context, roomID string, limit int) ([]testcfg.DealLogEntry, error)
}

// PresetStore 提供预设手牌与开局牌堆读写；由 pkg/database.Store 实现。
type PresetStore interface {
	CreatePresetDeal(ctx context.Context, preset database.PresetDeal) (database.PresetDeal, error)
	UpdatePresetDeal(ctx context.Context, preset database.PresetDeal) error
	DeletePresetDeal(ctx context.Context, id int64) error
	GetPresetDeal(ctx context.Context, id int64) (database.PresetDeal, error)
	ListPresetDeals(ctx context.Context, keyword string, page, pageSize int) ([]database.PresetDeal, int, error)
	SaveRoundDeal(ctx context.Context, deal database.RoundDeal) error
	GetRoundDeal(ctx context.Context, roundID string) (database.RoundDeal, error)
}

// SnapshotLoader 读取房间快照原始 JSON；由 cache.RoomSnapshotStore 实现。
type SnapshotLoader interface {
	Load(ctx context.Context, roomID string) ([]byte, error)
}

// registerTestDealRoutes 注册测试比赛与预设手牌相关接口；存储未配置时返回 503。
func (s *Server) registerTestDealRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/test-competitions", s.auth(withQueryTimeout(s.handleTestCompetitions)))
	mux.HandleFunc("POST /api/test-competitions", s.auth(withQueryTimeout(s.handleAddTestCompetition)))
	mux.HandleFunc("DELETE /api/test-competitions/{id}", s.auth(withQueryTimeout(s.handleRemoveTestCompetition)))
	mux.HandleFunc("GET /api/test-competitions/{id}/rooms", s.auth(withQueryTimeout(s.handleTestRooms)))
	mux.HandleFunc("GET /api/test-rooms/{id}/deal", s.auth(withQueryTimeout(s.handleGetTestDeal)))
	mux.HandleFunc("PUT /api/test-rooms/{id}/deal", s.auth(withQueryTimeout(s.handleSetTestDeal)))
	mux.HandleFunc("DELETE /api/test-rooms/{id}/deal", s.auth(withQueryTimeout(s.handleDeleteTestDeal)))
	mux.HandleFunc("GET /api/test-rooms/{id}/deal/log", s.auth(withQueryTimeout(s.handleTestDealLog)))
	mux.HandleFunc("GET /api/test-rooms/{id}/deal-source", s.auth(withQueryTimeout(s.handleTestDealSource)))
	mux.HandleFunc("GET /api/round-deals/{id}", s.auth(withQueryTimeout(s.handleRoundDeal)))
	mux.HandleFunc("GET /api/preset-deals", s.auth(withQueryTimeout(s.handlePresetDeals)))
	mux.HandleFunc("POST /api/preset-deals", s.auth(withQueryTimeout(s.handleCreatePresetDeal)))
	mux.HandleFunc("GET /api/preset-deals/{id}", s.auth(withQueryTimeout(s.handlePresetDealDetail)))
	mux.HandleFunc("PUT /api/preset-deals/{id}", s.auth(withQueryTimeout(s.handleUpdatePresetDeal)))
	mux.HandleFunc("DELETE /api/preset-deals/{id}", s.auth(withQueryTimeout(s.handleDeletePresetDeal)))
	mux.HandleFunc("POST /api/preset-deals/import-round", s.auth(withQueryTimeout(s.handleImportRoundDeal)))
	mux.HandleFunc("POST /api/preset-deals/validate", s.auth(withQueryTimeout(s.handleValidateDeal)))
}

type testCompetitionView struct {
	CompetitionID string   `json:"competition_id"`
	Rooms         []string `json:"rooms"`
}

func (s *Server) handleTestCompetitions(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	ids, err := s.cfg.TestConfig.ListCompetitions(r.Context())
	if err != nil {
		s.logError("list test competitions", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	views := make([]testCompetitionView, 0, len(ids))
	for _, id := range ids {
		rooms, listErr := s.cfg.TestConfig.ListTestRooms(r.Context(), id)
		if listErr != nil {
			s.logError("list test rooms", listErr)
			rooms = nil
		}
		if rooms == nil {
			rooms = []string{}
		}
		views = append(views, testCompetitionView{CompetitionID: id, Rooms: rooms})
	}
	writeJSON(w, http.StatusOK, map[string]any{"competitions": views})
}

func (s *Server) handleAddTestCompetition(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	var payload struct {
		CompetitionID string `json:"competition_id"`
	}
	if err := decodeJSON(r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	competitionID := strings.TrimSpace(payload.CompetitionID)
	if competitionID == "" {
		writeError(w, http.StatusBadRequest, "competition_id is required")
		return
	}
	if err := s.cfg.TestConfig.AddCompetition(r.Context(), competitionID); err != nil {
		s.logError("add test competition", err)
		writeError(w, http.StatusInternalServerError, "save failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"competition_id": competitionID})
}

func (s *Server) handleRemoveTestCompetition(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	competitionID := strings.TrimSpace(r.PathValue("id"))
	if competitionID == "" {
		writeError(w, http.StatusBadRequest, "competition id is required")
		return
	}
	// 顺带清理该比赛下房间的发牌配置与登记，避免重新添加后残留旧配置。
	if rooms, err := s.cfg.TestConfig.ListTestRooms(r.Context(), competitionID); err == nil {
		for _, roomID := range rooms {
			_ = s.cfg.TestConfig.DeleteDeal(r.Context(), roomID)
			_ = s.cfg.TestConfig.RemoveTestRoom(r.Context(), competitionID, roomID)
		}
	}
	if err := s.cfg.TestConfig.RemoveCompetition(r.Context(), competitionID); err != nil {
		s.logError("remove test competition", err)
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"competition_id": competitionID})
}

type testRoomView struct {
	RoomID  string              `json:"room_id"`
	Deal    *testcfg.DealConfig `json:"deal"`
	RoundID string              `json:"round_id"`
	Status  string              `json:"status"`
	Round   int                 `json:"round"`
	IsTest  bool                `json:"is_test"`
}

func (s *Server) handleTestRooms(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	competitionID := strings.TrimSpace(r.PathValue("id"))
	roomIDs, err := s.cfg.TestConfig.ListTestRooms(r.Context(), competitionID)
	if err != nil {
		s.logError("list test rooms", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	views := make([]testRoomView, 0, len(roomIDs))
	for _, roomID := range roomIDs {
		view := testRoomView{RoomID: roomID}
		if cfg, dealErr := s.cfg.TestConfig.GetDeal(r.Context(), roomID); dealErr == nil {
			view.Deal = cfg
		} else {
			s.logError("get test deal", dealErr)
		}
		view.RoundID, view.Status, view.Round, view.IsTest = s.roomSnapshotInfo(r.Context(), roomID)
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"competition_id": competitionID, "rooms": views})
}

// roomSnapshotInfo 从房间快照中读取当前局号与房间状态；快照不可用时返回零值。
func (s *Server) roomSnapshotInfo(ctx context.Context, roomID string) (string, string, int, bool) {
	if s.cfg.Snapshots == nil {
		return "", "", 0, false
	}
	data, err := s.cfg.Snapshots.Load(ctx, roomID)
	if err != nil || len(data) == 0 {
		return "", "", 0, false
	}
	var decoded struct {
		Status  string `json:"Status"`
		Round   int    `json:"Round"`
		RoundID string `json:"RoundID"`
		IsTest  bool   `json:"IsTest"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return "", "", 0, false
	}
	return decoded.RoundID, decoded.Status, decoded.Round, decoded.IsTest
}

func (s *Server) handleGetTestDeal(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	roomID := strings.TrimSpace(r.PathValue("id"))
	cfg, err := s.cfg.TestConfig.GetDeal(r.Context(), roomID)
	if err != nil {
		s.logError("get test deal", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"room_id":      roomID,
		"deal":         cfg,
		"preset_names": game.DemoPresets,
	})
}

type testDealPayload struct {
	Mode   string          `json:"mode"`
	Preset string          `json:"preset"`
	Cards  json.RawMessage `json:"cards"`
	Rotate bool            `json:"rotate"`
}

func (s *Server) handleSetTestDeal(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	roomID := strings.TrimSpace(r.PathValue("id"))
	var payload testDealPayload
	if err := decodeJSON(r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	cfg := testcfg.DealConfig{
		Mode: payload.Mode, Preset: strings.TrimSpace(payload.Preset),
		Cards: payload.Cards, Rotate: payload.Rotate,
		UpdatedAt: time.Now(), Operator: "admin",
	}
	switch cfg.Mode {
	case "preset":
		if _, ok := game.DemoDeck(cfg.Preset, 0); !ok {
			writeError(w, http.StatusBadRequest, "unknown preset")
			return
		}
		cfg.Cards = nil
	case "custom":
		if _, err := game.DeckFromJSON(cfg.Cards); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "mode must be preset or custom")
		return
	}
	if err := s.cfg.TestConfig.SetDeal(r.Context(), roomID, cfg); err != nil {
		s.logError("set test deal", err)
		writeError(w, http.StatusInternalServerError, "save failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"room_id": roomID, "deal": cfg})
}

func (s *Server) handleDeleteTestDeal(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	roomID := strings.TrimSpace(r.PathValue("id"))
	if err := s.cfg.TestConfig.DeleteDeal(r.Context(), roomID); err != nil {
		s.logError("delete test deal", err)
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"room_id": roomID})
}

func (s *Server) handleTestDealLog(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	roomID := strings.TrimSpace(r.PathValue("id"))
	entries, err := s.cfg.TestConfig.ListDealLog(r.Context(), roomID, intQuery(r, "limit", 20))
	if err != nil {
		s.logError("list test deal log", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if entries == nil {
		entries = []testcfg.DealLogEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"room_id": roomID, "entries": entries})
}

// handleTestDealSource 返回房间当前局的 round_id 与开局牌堆，供后台“使用现有手牌”。
func (s *Server) handleTestDealSource(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TestConfig == nil || s.cfg.Presets == nil {
		writeError(w, http.StatusServiceUnavailable, "test config store unavailable")
		return
	}
	roomID := strings.TrimSpace(r.PathValue("id"))
	roundID, status, round, isTest := s.roomSnapshotInfo(r.Context(), roomID)
	if roundID == "" {
		writeError(w, http.StatusNotFound, "当前房间没有进行中或最近一局的牌局记录")
		return
	}
	deal, err := s.cfg.Presets.GetRoundDeal(r.Context(), roundID)
	if err != nil {
		if errors.Is(err, database.ErrRoundDealNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{
				"room_id": roomID, "round_id": roundID, "status": status,
				"round": round, "is_test": isTest, "deal": nil,
				"message": "该局没有记录初始牌堆",
			})
			return
		}
		s.logError("get round deal", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"room_id": roomID, "round_id": roundID, "status": status,
		"round": round, "is_test": isTest, "deal": deal,
	})
}

// roundDealHand 是详情页中单个座位的初始手牌。
type roundDealHand struct {
	Seat  int         `json:"seat"`
	Cards []game.Card `json:"cards"`
}

// roundDealView 是详情页中的开局发牌视图：三家初始手牌与牌墙摸牌顺序。
type roundDealView struct {
	Available bool            `json:"available"`
	Hands     []roundDealHand `json:"hands"`
	Wall      []game.Card     `json:"wall"`
	DeckHash  string          `json:"deck_hash"`
}

// roundDealOf 读取并拆分本局发牌记录；没有记录时返回 nil，记录损坏时 available=false。
func (s *Server) roundDealOf(ctx context.Context, roundID string) *roundDealView {
	if s.cfg.Presets == nil {
		return nil
	}
	record, err := s.cfg.Presets.GetRoundDeal(ctx, roundID)
	if errors.Is(err, database.ErrRoundDealNotFound) {
		return nil
	}
	if err != nil {
		s.logError("get round deal", err)
		return nil
	}
	view := &roundDealView{DeckHash: record.DeckHash}
	relative, err := game.DeckFromJSON(record.Cards)
	if err != nil {
		return view
	}
	hands, wall, ok := game.SplitRoundDeal(relative, record.DealerSeat)
	if !ok {
		return view
	}
	view.Available = true
	view.Wall = wall
	for seat := 0; seat < 3; seat++ {
		view.Hands = append(view.Hands, roundDealHand{Seat: seat, Cards: hands[seat]})
	}
	return view
}

func (s *Server) handleRoundDeal(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Presets == nil {
		writeError(w, http.StatusServiceUnavailable, "preset store unavailable")
		return
	}
	roundID := strings.TrimSpace(r.PathValue("id"))
	deal, err := s.cfg.Presets.GetRoundDeal(r.Context(), roundID)
	if err != nil {
		if errors.Is(err, database.ErrRoundDealNotFound) {
			writeError(w, http.StatusNotFound, "该牌局没有记录初始牌堆（仅上线后新开的牌局可复用）")
			return
		}
		s.logError("get round deal", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	writeJSON(w, http.StatusOK, deal)
}

func (s *Server) handlePresetDeals(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Presets == nil {
		writeError(w, http.StatusServiceUnavailable, "preset store unavailable")
		return
	}
	page, pageSize := pageQuery(r)
	presets, total, err := s.cfg.Presets.ListPresetDeals(r.Context(), r.URL.Query().Get("q"), page, pageSize)
	if err != nil {
		s.logError("list preset deals", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	if presets == nil {
		presets = []database.PresetDeal{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"presets": presets, "total": total, "page": page, "page_size": pageSize,
	})
}

type presetDealPayload struct {
	Name       string          `json:"name"`
	Note       string          `json:"note"`
	DealerSeat int             `json:"dealer_seat"`
	Cards      json.RawMessage `json:"cards"`
	SourceRef  string          `json:"source_ref"`
}

func (s *Server) handleCreatePresetDeal(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Presets == nil {
		writeError(w, http.StatusServiceUnavailable, "preset store unavailable")
		return
	}
	var payload presetDealPayload
	if err := decodeJSON(r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	preset, err := s.buildPreset(payload, "manual", payload.SourceRef)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.cfg.Presets.CreatePresetDeal(r.Context(), preset)
	if err != nil {
		s.logError("create preset deal", err)
		writeError(w, http.StatusInternalServerError, "save failed")
		return
	}
	writeJSON(w, http.StatusOK, created)
}

func (s *Server) handleUpdatePresetDeal(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Presets == nil {
		writeError(w, http.StatusServiceUnavailable, "preset store unavailable")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid preset id")
		return
	}
	var payload presetDealPayload
	if err := decodeJSON(r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	preset, err := s.buildPreset(payload, "", "")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	preset.ID = id
	if err := s.cfg.Presets.UpdatePresetDeal(r.Context(), preset); err != nil {
		if errors.Is(err, database.ErrPresetNotFound) {
			writeError(w, http.StatusNotFound, "preset not found")
			return
		}
		s.logError("update preset deal", err)
		writeError(w, http.StatusInternalServerError, "save failed")
		return
	}
	writeJSON(w, http.StatusOK, preset)
}

func (s *Server) handleDeletePresetDeal(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Presets == nil {
		writeError(w, http.StatusServiceUnavailable, "preset store unavailable")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid preset id")
		return
	}
	if err := s.cfg.Presets.DeletePresetDeal(r.Context(), id); err != nil {
		if errors.Is(err, database.ErrPresetNotFound) {
			writeError(w, http.StatusNotFound, "preset not found")
			return
		}
		s.logError("delete preset deal", err)
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"id": id})
}

func (s *Server) handlePresetDealDetail(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Presets == nil {
		writeError(w, http.StatusServiceUnavailable, "preset store unavailable")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid preset id")
		return
	}
	preset, err := s.cfg.Presets.GetPresetDeal(r.Context(), id)
	if err != nil {
		if errors.Is(err, database.ErrPresetNotFound) {
			writeError(w, http.StatusNotFound, "preset not found")
			return
		}
		s.logError("get preset deal", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	writeJSON(w, http.StatusOK, preset)
}

// handleImportRoundDeal 把某局实际发出的牌堆保存为预设。
func (s *Server) handleImportRoundDeal(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Presets == nil {
		writeError(w, http.StatusServiceUnavailable, "preset store unavailable")
		return
	}
	var payload struct {
		RoundID string `json:"round_id"`
		Name    string `json:"name"`
		Note    string `json:"note"`
	}
	if err := decodeJSON(r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	roundID := strings.TrimSpace(payload.RoundID)
	if roundID == "" {
		writeError(w, http.StatusBadRequest, "round_id is required")
		return
	}
	deal, err := s.cfg.Presets.GetRoundDeal(r.Context(), roundID)
	if err != nil {
		if errors.Is(err, database.ErrRoundDealNotFound) {
			writeError(w, http.StatusNotFound, "该牌局没有记录初始牌堆（仅上线后新开的牌局可复用）")
			return
		}
		s.logError("get round deal", err)
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	name := strings.TrimSpace(payload.Name)
	if name == "" {
		name = "牌局 " + roundID
	}
	// round_deals 已按「庄家/下家/上家」相对排列存储，预设不再记录具体庄家。
	preset, err := s.buildPreset(presetDealPayload{
		Name: name, Note: payload.Note, DealerSeat: 0, Cards: deal.Cards,
	}, "round", roundID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	created, err := s.cfg.Presets.CreatePresetDeal(r.Context(), preset)
	if err != nil {
		s.logError("import round deal", err)
		writeError(w, http.StatusInternalServerError, "save failed")
		return
	}
	writeJSON(w, http.StatusOK, created)
}

// handleValidateDeal 校验并规范化 80 张牌堆，返回三家手牌、牌墙与摘要。
func (s *Server) handleValidateDeal(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Preset     string          `json:"preset"`
		Cards      json.RawMessage `json:"cards"`
		DealerSeat int             `json:"dealer_seat"`
		Rotate     bool            `json:"rotate"`
	}
	if err := decodeJSON(r, &payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var cards []game.Card
	if payload.Preset != "" {
		var ok bool
		cards, ok = game.DemoDeck(payload.Preset, payload.DealerSeat)
		if !ok {
			writeError(w, http.StatusBadRequest, "unknown preset")
			return
		}
	} else {
		var err error
		cards, err = game.DeckFromJSON(payload.Cards)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if payload.Rotate {
			cards = game.RotateDeck(cards, payload.DealerSeat)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cards":     cards,
		"hands":     [][]game.Card{cards[0:20], cards[20:40], cards[40:60]},
		"wall":      cards[60:],
		"deck_hash": game.DeckHash(cards),
		"presets":   game.DemoPresets,
	})
}

func (s *Server) buildPreset(payload presetDealPayload, source, sourceRef string) (database.PresetDeal, error) {
	name := strings.TrimSpace(payload.Name)
	if name == "" {
		return database.PresetDeal{}, errors.New("name is required")
	}
	cards, err := game.DeckFromJSON(payload.Cards)
	if err != nil {
		return database.PresetDeal{}, err
	}
	encoded, err := json.Marshal(cards)
	if err != nil {
		return database.PresetDeal{}, err
	}
	return database.PresetDeal{
		Name: name, Source: source, SourceRef: sourceRef,
		DealerSeat: payload.DealerSeat, Cards: encoded, Note: strings.TrimSpace(payload.Note),
		CreatedBy: "admin",
	}, nil
}

// decodeJSON 解析请求体并限制大小，避免后台被超大请求拖垮。
func decodeJSON(r *http.Request, value any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(value)
}
