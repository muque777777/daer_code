package voice

import "github.com/muque777777/daer_code/internal/objectstore"

// 保留语音包原有 COS 配置与构造函数，供现有启动链路使用。
type COSConfig = objectstore.COSConfig
type COSStore = objectstore.COSStore

func NewCOSStore(cfg COSConfig) (*COSStore, error) {
	return objectstore.NewCOSStore(cfg)
}
