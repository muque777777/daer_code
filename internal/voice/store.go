package voice

import "github.com/muque777777/daer_code/internal/objectstore"

// 保留语音包原有类型与构造函数，实际实现由公共对象存储包提供。
type ObjectStore = objectstore.ObjectStore
type LocalStore = objectstore.LocalStore

var ErrNotSupported = objectstore.ErrNotSupported

func NewLocalStore(root string) (*LocalStore, error) {
	return objectstore.NewLocalStore(root)
}
