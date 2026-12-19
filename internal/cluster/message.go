package cluster

import (
	"errors"

	daerapi "github.com/muque777777/daer_code/api"
)

// 跨节点指令类型。
const (
	OpCreate          = "create"
	OpCreateMatch     = "create_match"
	OpJoin            = "join"
	OpLeave           = "leave"
	OpChangeTable     = "change_table"
	OpSetTrustee      = "set_trustee"
	OpReady           = "ready"
	OpDissolve        = "dissolve"
	OpVoteDissolve    = "vote_dissolve"
	OpVoteKick        = "vote_kick"
	OpLocationConfirm = "location_confirm"
	OpResync          = "resync"
	OpGame            = "game"
	OpDisconnect      = "disconnect"
	OpAck             = "ack"
	OpUserRoom        = "user_room"
	// OpProfileUpdate 把资料变更后的展示昵称同步到房间属主节点。
	OpProfileUpdate = "profile_update"
)

// Command 是网关节点转发给房间属主节点的指令。
type Command struct {
	ID        string
	From      string
	UserID    string
	SessionID string
	// ConnID 是连接级标识，用于断线回调区分同一登录会话的多条连接。
	ConnID string
	// Nickname 是票据携带的展示昵称；房间属主节点据此渲染成员，避免再查库。
	Nickname string
	// AvatarURL 是票据携带的展示头像 URL，房间属主节点据此渲染成员。
	AvatarURL string
	// ClientMsgID 是客户端幂等键，房间层按房间去重。
	ClientMsgID string
	RoomID      string
	// Lat/Lng 是加入房间时的可选坐标，用于服务端位置相近校验。
	Lat float64
	Lng float64
	// JoinSource/InviterNickname 仅 OpJoin 使用：进房来源与邀请人昵称，随 RoomState 广播。
	JoinSource      daerapi.JoinSource
	InviterNickname string
	// ClientIP 是网关握手时解析的客户端 IP，用于风控提示；跨节点透传。
	ClientIP string
	Op       string
	Ready    bool
	Agree    bool
	Epoch    uint32
	Seq      uint32
	Game     []byte
	// Create 是 proto 编码的 CreateRoomRequest，仅 OpCreate 使用。
	Create []byte
	// Match 是 proto 编码的 MatchRoomRequest，仅 OpCreateMatch 使用。
	Match []byte
	// TrusteeEnabled / TrusteeMode 仅 OpSetTrustee 使用。
	TrusteeEnabled bool
	TrusteeMode    string
	// TargetUserID 是踢人投票的目标玩家，仅 OpVoteKick 使用。
	TargetUserID string
}

// Frame 是房间属主节点发回成员所在网关节点的下行帧。
type Frame struct {
	SessionID string
	Kind      uint8
	Epoch     uint16
	Seq       uint32
	Payload   []byte
}

// CodedError 携带稳定的协议错误码，可跨节点传输。
type CodedError struct {
	ErrorCode int32
	Message   string
}

func (e *CodedError) Error() string { return e.Message }

func (e *CodedError) Code() int32 { return e.ErrorCode }

// codeOf 提取跨节点错误码；未知错误统一视为内部错误。
func codeOf(err error) int32 {
	var coded *CodedError
	if errors.As(err, &coded) {
		return coded.ErrorCode
	}
	return int32(daerapi.ErrorCode_ERROR_CODE_INTERNAL)
}

const (
	msgCommand = "cmd"
	msgReply   = "reply"
	msgFrame   = "frame"
)

// envelope 是节点间 JSON 消息的线格式；payload 走 []byte 的 base64 编码。
type envelope struct {
	Type      string  `json:"type"`
	ID        string  `json:"id,omitempty"`
	From      string  `json:"from,omitempty"`
	UserID    string  `json:"user_id,omitempty"`
	SessionID string  `json:"session_id,omitempty"`
	ConnID    string  `json:"conn_id,omitempty"`
	Nickname  string  `json:"nickname,omitempty"`
	AvatarURL string  `json:"avatar_url,omitempty"`
	ClientMsg string  `json:"client_msg_id,omitempty"`
	RoomID    string  `json:"room_id,omitempty"`
	Lat       float64 `json:"lat,omitempty"`
	Lng       float64 `json:"lng,omitempty"`
	// JoinSource / InviterNickname 仅跨节点进房指令使用。
	JoinSource      int32  `json:"join_source,omitempty"`
	InviterNickname string `json:"inviter_nickname,omitempty"`
	ClientIP        string `json:"client_ip,omitempty"`
	Op              string `json:"op,omitempty"`
	Ready           bool   `json:"ready,omitempty"`
	Agree           bool   `json:"agree,omitempty"`
	Epoch           uint32 `json:"epoch,omitempty"`
	Seq             uint32 `json:"seq,omitempty"`
	Game            []byte `json:"game,omitempty"`
	Create          []byte `json:"create,omitempty"`
	Match           []byte `json:"match,omitempty"`
	// TrusteeEnabled / TrusteeMode 仅跨节点托管指令使用。
	TrusteeEnabled bool   `json:"trustee_enabled,omitempty"`
	TrusteeMode    string `json:"trustee_mode,omitempty"`
	// TargetUserID 仅跨节点踢人投票指令使用。
	TargetUserID string `json:"target_user_id,omitempty"`
	Kind         uint8  `json:"kind,omitempty"`
	FrameEpoch   uint16 `json:"frame_epoch,omitempty"`
	FrameSeq     uint32 `json:"frame_seq,omitempty"`
	Payload      []byte `json:"payload,omitempty"`
	Code         int32  `json:"code,omitempty"`
	Error        string `json:"error,omitempty"`
	// Timestamp 是发送时间（Unix 秒），接收方据此限制消息新鲜度，抵御重放。
	Timestamp int64 `json:"timestamp,omitempty"`
	// Signature 是 HMAC-SHA256(secret, 除 signature 外的完整消息)，
	// 防止能访问 Redis 的第三方伪造跨节点指令。
	Signature string `json:"signature,omitempty"`
}
