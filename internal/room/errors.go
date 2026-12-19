package room

import (
	"errors"

	daerapi "github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/game"
)

// 房间层错误。网关按 Code 转换为 WireError，不把原始错误文本暴露给客户端。
var (
	ErrRoomNotFound  = errors.New("room not found")
	ErrRoomDissolved = errors.New("room has been dissolved")
	ErrRoomFull      = errors.New("room is full")
	ErrAlreadyInRoom = errors.New("already in another room")
	ErrNotInRoom     = errors.New("not in any room")
	ErrRoomStarted   = errors.New("room already started")
	ErrRoomNotReady  = errors.New("room is not in a round")
	ErrNotOwner      = errors.New("only owner can dissolve the room")
	// ErrCannotLeaveDuringRound 表示行牌中禁止主动退出房间。
	ErrCannotLeaveDuringRound = errors.New("cannot leave during a round")
	// ErrDissolveVoteRequired 表示行牌中房主不能单方面解散，需要在线玩家投票。
	ErrDissolveVoteRequired = errors.New("dissolve requires an online vote")
	// ErrVoteCooldown 表示两轮解散投票之间的 10 秒冷却尚未结束。
	ErrVoteCooldown = errors.New("dissolve vote is cooling down")
	ErrRoomClosed   = errors.New("room actor is closed")
	// ErrDuplicateRequest 表示同一 client_msg_id 在去重窗口内被重复提交，指令未重复执行。
	ErrDuplicateRequest = errors.New("duplicate request")
	// ErrRoomBusy 表示 actor 命令队列超时（协程异常或命令卡死），客户端可稍后重试。
	ErrRoomBusy     = errors.New("room actor is busy")
	ErrUnsupported  = errors.New("unsupported command")
	ErrInvalidRules = errors.New("invalid room rules")
	// ErrCompetitionRequired 表示建房者不是指定比赛的有效成员。
	ErrCompetitionRequired = errors.New("competition membership required")
	// ErrMatchUnavailable 表示匹配池（Redis）不可用，普通房间不受影响。
	ErrMatchUnavailable = errors.New("matchmaking unavailable")
	// ErrBotsUnavailable 表示机器人池不可用或账号不足，训练房创建失败。
	ErrBotsUnavailable = errors.New("bot accounts unavailable")
	// ErrCannotChangeTable 表示当前不是场间等待阶段，不能换桌。
	ErrCannotChangeTable = errors.New("cannot change table now")
	// ErrInvalidTrusteeMode 表示托管模式不是 normal/smart。
	ErrInvalidTrusteeMode = errors.New("invalid trustee mode")
	// ErrCannotKickOwner 表示投票踢人不能以房主为目标。
	ErrCannotKickOwner = errors.New("cannot kick room owner")
	// ErrKickVotePending 表示已有针对其他目标的踢人投票进行中。
	ErrKickVotePending = errors.New("another kick vote is pending")
	// ErrKickVoteUnavailable 表示当前不能发起或参与踢人投票（非等待阶段、目标非法等）。
	ErrKickVoteUnavailable = errors.New("kick vote unavailable")
	// ErrKickedFromRoom 表示玩家已被本房间投票踢出，房间解散前不能再次加入。
	ErrKickedFromRoom = errors.New("kicked from room")
)

// Code 把房间层与引擎错误映射为稳定的协议错误码。
func Code(err error) daerapi.ErrorCode {
	switch {
	case err == nil:
		return daerapi.ErrorCode_ERROR_CODE_UNSPECIFIED
	case errors.Is(err, ErrRoomNotFound):
		return daerapi.ErrorCode_ERROR_CODE_ROOM_NOT_FOUND
	case errors.Is(err, ErrRoomDissolved):
		return daerapi.ErrorCode_ERROR_CODE_ROOM_DISSOLVED
	case errors.Is(err, ErrRoomFull):
		return daerapi.ErrorCode_ERROR_CODE_ROOM_FULL
	case errors.Is(err, ErrAlreadyInRoom):
		return daerapi.ErrorCode_ERROR_CODE_ALREADY_IN_ROOM
	case errors.Is(err, ErrNotInRoom), errors.Is(err, ErrRoomStarted), errors.Is(err, ErrRoomNotReady),
		errors.Is(err, ErrKickVotePending), errors.Is(err, ErrKickVoteUnavailable):
		return daerapi.ErrorCode_ERROR_CODE_ROOM_NOT_READY
	case errors.Is(err, ErrCannotLeaveDuringRound):
		return daerapi.ErrorCode_ERROR_CODE_CANNOT_LEAVE_DURING_ROUND
	case errors.Is(err, ErrDissolveVoteRequired):
		return daerapi.ErrorCode_ERROR_CODE_DISSOLVE_VOTE_REQUIRED
	case errors.Is(err, ErrVoteCooldown):
		return daerapi.ErrorCode_ERROR_CODE_DISSOLVE_VOTE_COOLDOWN
	case errors.Is(err, ErrNotOwner):
		return daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION
	case errors.Is(err, ErrRoomBusy), errors.Is(err, ErrMatchUnavailable), errors.Is(err, ErrBotsUnavailable):
		return daerapi.ErrorCode_ERROR_CODE_SERVER_BUSY
	case errors.Is(err, ErrDuplicateRequest):
		return daerapi.ErrorCode_ERROR_CODE_DUPLICATE_REQUEST
	case errors.Is(err, game.ErrNotYourTurn):
		return daerapi.ErrorCode_ERROR_CODE_NOT_YOUR_TURN
	case errors.Is(err, game.ErrCardNotFound), errors.Is(err, game.ErrInvalidCard):
		return daerapi.ErrorCode_ERROR_CODE_INVALID_CARD
	case errors.Is(err, ErrUnsupported), errors.Is(err, ErrInvalidRules), errors.Is(err, ErrCompetitionRequired),
		errors.Is(err, ErrCannotChangeTable), errors.Is(err, ErrInvalidTrusteeMode),
		errors.Is(err, ErrCannotKickOwner), errors.Is(err, ErrKickedFromRoom):
		return daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION
	case errors.Is(err, game.ErrWrongPhase), errors.Is(err, game.ErrCannotWin),
		errors.Is(err, game.ErrCannotClaim), errors.Is(err, game.ErrGameFinished),
		errors.Is(err, game.ErrMustClaim), errors.Is(err, game.ErrMustCompare),
		errors.Is(err, game.ErrMustDeclareQuad), errors.Is(err, game.ErrCannotBreakKan),
		errors.Is(err, game.ErrMustDiscardDraw), errors.Is(err, game.ErrCannotBao):
		return daerapi.ErrorCode_ERROR_CODE_ILLEGAL_ACTION
	default:
		return daerapi.ErrorCode_ERROR_CODE_INTERNAL
	}
}
