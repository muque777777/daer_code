package room

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/muque777777/daer_code/internal/protocol"
)

// Conn 是房间 actor 向下行推送事件所需的最小连接能力。
// 由网关的会话实现；房间层不关心底层是 WebSocket 还是测试替身。
type Conn interface {
	UserID() string
	SessionID() string
	// SendFrame 把一条已编码的帧放入连接发送队列；实现必须是并发安全的且尽量非阻塞。
	SendFrame(kind protocol.Kind, epoch uint16, seq uint32, payload []byte) error
}

// connID 返回连接级 ID，用于区分同一登录会话的多条连接。
// 未实现 ConnID 的测试替身退回登录级 sessionID。
func connID(conn Conn) string {
	if c, ok := conn.(interface{ ConnID() string }); ok {
		if id := c.ConnID(); id != "" {
			return id
		}
	}
	return conn.SessionID()
}

// connNickname 读取连接携带的昵称；未实现该方法的连接返回空串。
func connNickname(conn Conn) string {
	if n, ok := conn.(interface{ Nickname() string }); ok {
		return n.Nickname()
	}
	return ""
}

// connAvatar 读取连接携带的头像 URL；未实现该方法的连接返回空串。
func connAvatar(conn Conn) string {
	if a, ok := conn.(interface{ Avatar() string }); ok {
		return a.Avatar()
	}
	return ""
}

// connClientIP 读取连接携带的客户端 IP；未实现该方法的连接返回空串。
func connClientIP(conn Conn) string {
	if c, ok := conn.(interface{ ClientIP() string }); ok {
		return c.ClientIP()
	}
	return ""
}

// newRoundID 生成一局唯一的 ID，用于历史落库与结算关联。
func newRoundID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(buf[:])
}
