package protocol_test

import (
	"fmt"

	"google.golang.org/protobuf/proto"

	"github.com/muque777777/daer_code/api"
	"github.com/muque777777/daer_code/internal/protocol"
)

// ExampleEncodeFrame 固定一帧 Hello 的完整字节，作为协议文档示例与布局回归测试。
func ExampleEncodeFrame() {
	payload, err := proto.Marshal(&api.Control{
		Body: &api.Control_Hello{
			Hello: &api.Hello{ProtocolVersion: 1, ClientVersion: "1.0.0"},
		},
	})
	if err != nil {
		panic(err)
	}

	frame, err := protocol.EncodeFrame(protocol.Header{
		Version: protocol.Version,
		Kind:    protocol.KindControl,
		Seq:     1,
	}, payload)
	if err != nil {
		panic(err)
	}

	fmt.Printf("% x\n", frame)
	// Output:
	// 13 01 01 00 00 00 00 00 01 0a 09 08 01 12 05 31 2e 30 2e 30
}
