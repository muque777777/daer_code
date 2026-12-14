package voice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrNotSupported 表示当前存储实现不支持该操作。
var ErrNotSupported = errors.New("voice: operation not supported")

// ObjectStore 是语音音频的对象存储抽象。
// 本地目录用于开发联调；生产使用 COS。
type ObjectStore interface {
	// Put 保存音频对象。
	Put(ctx context.Context, key string, data []byte, contentType string) error
	// Open 返回本地可读对象；不支持本地读取的实现返回 ErrNotSupported。
	Open(ctx context.Context, key string) (io.ReadCloser, int64, error)
	// Delete 删除对象；对象不存在时返回 nil。
	Delete(ctx context.Context, key string) error
	// PresignGet 返回带时效的公网下载地址；不支持预签名的实现返回空串。
	PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error)
	// Name 返回实现名称，用于日志与健康检查。
	Name() string
}

// LocalStore 把音频保存在本地目录，仅用于开发联调与单机部署。
type LocalStore struct {
	root string
}

// NewLocalStore 创建本地目录存储；目录不存在时自动创建。
func NewLocalStore(root string) (*LocalStore, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("voice: local store root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("voice: resolve local store root: %w", err)
	}
	if err = os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("voice: create local store root: %w", err)
	}
	return &LocalStore{root: abs}, nil
}

func (s *LocalStore) Name() string { return "local" }

// path 把对象 key 解析为受 root 约束的绝对路径，拒绝路径穿越。
func (s *LocalStore) path(key string) (string, error) {
	clean := filepath.Clean(strings.TrimPrefix(key, "/"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("voice: invalid object key %q", key)
	}
	full := filepath.Join(s.root, clean)
	if !strings.HasPrefix(full, s.root+string(filepath.Separator)) {
		return "", fmt.Errorf("voice: object key escapes root %q", key)
	}
	return full, nil
}

func (s *LocalStore) Put(_ context.Context, key string, data []byte, _ string) error {
	full, err := s.path(key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return fmt.Errorf("voice: create object dir: %w", err)
	}
	// 先写临时文件再重命名，避免读到的对象只写了一半。
	tmp := full + ".tmp"
	if err = os.WriteFile(tmp, data, 0o640); err != nil {
		return fmt.Errorf("voice: write object: %w", err)
	}
	if err = os.Rename(tmp, full); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("voice: commit object: %w", err)
	}
	return nil
}

func (s *LocalStore) Open(_ context.Context, key string) (io.ReadCloser, int64, error) {
	full, err := s.path(key)
	if err != nil {
		return nil, 0, err
	}
	file, err := os.Open(full)
	if err != nil {
		return nil, 0, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, err
	}
	return file, info.Size(), nil
}

func (s *LocalStore) Delete(_ context.Context, key string) error {
	full, err := s.path(key)
	if err != nil {
		return err
	}
	if err = os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("voice: delete object: %w", err)
	}
	return nil
}

// PresignGet 本地存储不支持预签名，播放由 HTTP 层代理读取。
func (s *LocalStore) PresignGet(context.Context, string, time.Duration) (string, error) {
	return "", nil
}
