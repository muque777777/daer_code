package match

import (
	"errors"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"google.golang.org/protobuf/proto"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
	"github.com/muque777777/daer_code/internal/protoconv"
)

// errInvalidGameMessage 表示消息体解析失败；只记录已有日志，不补发状态。
var errInvalidGameMessage = errors.New("invalid game message")

// gameOpHandler 处理单个行牌 op。
type gameOpHandler func(m *RoomMatch, logger runtime.Logger, dispatcher runtime.MatchDispatcher, room *roomState, p *player, data []byte) error

// gameOpHandlers 是行牌 op 的分发表；新增动作只需登记一行。
var gameOpHandlers = map[int64]gameOpHandler{
	opGameDiscard: func(_ *RoomMatch, logger runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, data []byte) error {
		req := &daerapi.DiscardRequest{}
		if err := proto.Unmarshal(data, req); err != nil {
			logger.Warn("invalid discard message from seat %d: %v", p.Seat, err)
			return errInvalidGameMessage
		}
		return room.Engine.Discard(p.Seat, protoconv.CardFromProto(req.GetCard()))
	},
	opGameSelfDrawWin: func(_ *RoomMatch, _ runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, _ []byte) error {
		return room.Engine.SelfDrawWin(p.Seat)
	},
	opGameDeclareQuad: func(_ *RoomMatch, logger runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, data []byte) error {
		req := &daerapi.DeclareQuadRequest{}
		if err := proto.Unmarshal(data, req); err != nil {
			logger.Warn("invalid declare quad message from seat %d: %v", p.Seat, err)
			return errInvalidGameMessage
		}
		return room.Engine.DeclareQuad(p.Seat, protoconv.CardFromProto(req.GetCard()))
	},
	opGameClaimHu: func(_ *RoomMatch, _ runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, _ []byte) error {
		return room.Engine.ClaimHu(p.Seat)
	},
	opGameClaimZhao: func(_ *RoomMatch, _ runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, _ []byte) error {
		return room.Engine.ClaimZhao(p.Seat)
	},
	opGameClaimPeng: func(_ *RoomMatch, _ runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, _ []byte) error {
		return room.Engine.ClaimPeng(p.Seat)
	},
	opGameClaimChi: func(_ *RoomMatch, logger runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, data []byte) error {
		req := &daerapi.ClaimChiRequest{}
		if err := proto.Unmarshal(data, req); err != nil || len(req.GetCards()) != 2 {
			logger.Warn("invalid claim chi message from seat %d", p.Seat)
			return errInvalidGameMessage
		}
		compare := make([]game.Card, 0, len(req.GetCompareCards()))
		for _, card := range req.GetCompareCards() {
			compare = append(compare, protoconv.CardFromProto(card))
		}
		return room.Engine.ClaimChiWithCompare(p.Seat, [2]game.Card{
			protoconv.CardFromProto(req.GetCards()[0]),
			protoconv.CardFromProto(req.GetCards()[1]),
		}, compare)
	},
	opGamePass: func(_ *RoomMatch, _ runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, _ []byte) error {
		return room.Engine.Pass(p.Seat)
	},
	// 兼容旧客户端：翻牌不可保留，按“过牌”处理，随后必须打出翻牌。
	opGameKeepDraw: func(_ *RoomMatch, _ runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, _ []byte) error {
		return room.Engine.Pass(p.Seat)
	},
	opGameDeclareBao: func(_ *RoomMatch, _ runtime.Logger, _ runtime.MatchDispatcher, room *roomState, p *player, _ []byte) error {
		return room.Engine.DeclareBao(p.Seat)
	},
}

// handleGameMessage 处理行牌动作。
func (m *RoomMatch) handleGameMessage(logger runtime.Logger, dispatcher runtime.MatchDispatcher, room *roomState, p *player, opCode int64, data []byte) {
	if room.Engine == nil {
		return
	}
	handler, ok := gameOpHandlers[opCode]
	if !ok {
		return
	}

	err := handler(m, logger, dispatcher, room, p, data)
	if err != nil {
		if errors.Is(err, errInvalidGameMessage) {
			return
		}
		logger.Warn("game action seat %d op %d failed: %v", p.Seat, opCode, err)
		// 非法动作不改变牌局，但补发当前状态让该客户端重新同步，避免整局卡死。
		m.sendGameStateTo(dispatcher, logger, room, p)
		return
	}
	room.lastActionAt = time.Now()
	m.afterGameAction(dispatcher, logger, room)
}
