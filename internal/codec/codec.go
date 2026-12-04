package codec

import (
	"encoding/base64"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"
)

// Decode 把 Nakama RPC 的字符串 payload 按 base64 解码并反序列化为 protobuf 消息。
// 兼容带/不带 padding 的标准 base64 以及 URL-safe base64；空 payload 视为空消息。
func Decode(payload string, msg proto.Message) error {
	payload = strings.TrimSpace(payload)
	var raw []byte
	if payload != "" {
		decoded, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(payload)
		}
		if err != nil {
			decoded, err = base64.URLEncoding.DecodeString(payload)
		}
		if err != nil {
			decoded, err = base64.RawURLEncoding.DecodeString(payload)
		}
		if err != nil {
			return fmt.Errorf("payload is not valid base64: %w", err)
		}
		raw = decoded
	}

	if err := proto.Unmarshal(raw, msg); err != nil {
		return fmt.Errorf("payload is not valid protobuf: %w", err)
	}
	return nil
}

// Encode 把 protobuf 消息序列化并编码为 base64 字符串，作为 RPC 响应 payload。
func Encode(msg proto.Message) (string, error) {
	raw, err := proto.Marshal(msg)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}
