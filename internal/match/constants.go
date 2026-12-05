package match

import (
	"time"

	daerapi "github.com/muque777777/daer_code/api"
)

// 房间生命周期与 op/event 编号统一在此定义，避免散落在各文件形成魔法数。
const (
	tickRate          = 5
	minPlayersToStart = 3
	// emptyRoomTimeoutTicks 空房间持续多少个 tick 后结束（tickRate=5，即 5 分钟）。
	emptyRoomTimeoutTicks = tickRate * 300
	// inactivityTimeout 房间内无任何有效行动多久后自动解散。
	inactivityTimeout = 30 * time.Minute
	// roomCodeLookupTimeout 查询房号绑定关系时的超时。
	roomCodeLookupTimeout = 3 * time.Second

	dealerSeat = 0

	opReady            = int64(daerapi.RoomOpCode_ROOM_OP_READY)
	opLocationConfirm  = int64(daerapi.RoomOpCode_ROOM_OP_LOCATION_CONFIRM)
	eventState         = int64(daerapi.RoomEventCode_ROOM_EVENT_STATE)
	eventGameStart     = int64(daerapi.RoomEventCode_ROOM_EVENT_GAME_START)
	eventLocationAlert = int64(daerapi.RoomEventCode_ROOM_EVENT_LOCATION_CONFLICT)
	eventSnapshot      = int64(daerapi.RoomEventCode_ROOM_EVENT_SNAPSHOT)

	opGameDiscard     = int64(daerapi.GameOpCode_GAME_OP_DISCARD)
	opGameSelfDrawWin = int64(daerapi.GameOpCode_GAME_OP_SELF_DRAW_WIN)
	opGameDeclareQuad = int64(daerapi.GameOpCode_GAME_OP_DECLARE_QUAD)
	opGameClaimHu     = int64(daerapi.GameOpCode_GAME_OP_CLAIM_HU)
	opGameClaimPeng   = int64(daerapi.GameOpCode_GAME_OP_CLAIM_PENG)
	opGameClaimChi    = int64(daerapi.GameOpCode_GAME_OP_CLAIM_CHI)
	opGamePass        = int64(daerapi.GameOpCode_GAME_OP_PASS)
	opGameClaimZhao   = int64(daerapi.GameOpCode_GAME_OP_CLAIM_ZHAO)
	opGameDeclareBao  = int64(daerapi.GameOpCode_GAME_OP_DECLARE_BAO)
	opGameVoice       = int64(daerapi.GameOpCode_GAME_OP_VOICE)

	eventGameState  = int64(daerapi.GameEventCode_GAME_EVENT_STATE)
	eventGameResult = int64(daerapi.GameEventCode_GAME_EVENT_RESULT)
	eventGameVoice  = int64(daerapi.GameEventCode_GAME_EVENT_VOICE)

	// signalTerminate 是服务端内部信号：要求 match 在下一个 tick 结束（如建房绑定房号失败）。
	signalTerminate = "terminate"

	// roundReasonAborted 表示一局因全员掉线或房间解散而中断，没有产生结算结果。
	roundReasonAborted = "aborted"
)

// 局历史异步落库相关参数。
const (
	// maxHistorySaveAttempts 单局历史落库的最大重试次数，超过后放弃并记录明确告警。
	maxHistorySaveAttempts = 5
	// historyRetryBaseDelay 首次重试等待时长，之后按指数退避（1s、2s、4s、8s）。
	historyRetryBaseDelay = time.Second
	// historyBacklogWarnAge 待落库任务超过该等待时长后才输出积压告警，避免正常抖动刷日志。
	historyBacklogWarnAge = 30 * time.Second
	// historyBacklogWarnInterval 积压告警的最小输出间隔。
	historyBacklogWarnInterval = time.Minute
	// historyQueueSize 落库任务队列与结果队列的缓冲长度。
	historyQueueSize = 16
	// historySaveTimeout 单局落库的超时时间。
	historySaveTimeout = 5 * time.Second
	// historyDrainTimeout 房间终止时等待落库排空的最长时间。
	historyDrainTimeout = 2 * time.Second
	// historyDrainPollInterval 排空落库时的轮询间隔。
	historyDrainPollInterval = 20 * time.Millisecond
)
