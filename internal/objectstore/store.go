// Package objectstore 提供本地目录与腾讯云 COS 的通用对象存储能力。
package objectstore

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
var ErrNotSupported = errors.New("objectstore: operation not supported")

// ObjectStore 是业务文件的对象存储抽象。
// 本地目录用于开发联调与单机部署；COS 用于生产对象存储。
type ObjectStore interface {
	// Put 流式保存对象，size 必须是内容的准确字节数。
	Put(ctx context.Context, key string, data io.Reader, size int64, contentType string) error
	// Open 返回可读对象；本地实现返回的文件同时支持 io.Seeker。
	Open(ctx context.Context, key string) (io.ReadCloser, int64, error)
	// Delete 删除对象；对象不存在时返回 nil。
	Delete(ctx context.Context, key string) error
	// PresignGet 返回带时效的下载地址；不支持预签名的实现返回空串。
	PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error)
	// Name 返回实现名称，用于元数据、日志与健康检查。
	Name() string
}

// LocalStore 把对象保存在本地目录。
type LocalStore struct {
	root string
}

// NewLocalStore 创建本地目录存储；目录不存在时自动创建。
func NewLocalStore(root string) (*LocalStore, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("objectstore: local store root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("objectstore: resolve local store root: %w", err)
	}
	if err = os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("objectstore: create local store root: %w", err)
	}
	return &LocalStore{root: abs}, nil
}

func (s *LocalStore) Name() string { return "local" }

// path 把对象 key 解析为受 root 约束的绝对路径，拒绝路径穿越。
func (s *LocalStore) path(key string) (string, error) {
	clean := filepath.Clean(strings.TrimPrefix(key, "/"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("objectstore: invalid object key %q", key)
	}
	full := filepath.Join(s.root, clean)
	if !strings.HasPrefix(full, s.root+string(filepath.Separator)) {
		return "", fmt.Errorf("objectstore: object key escapes root %q", key)
	}
	return full, nil
}

// Put 先写临时文件再重命名，避免读取到只写了一半的对象。
func (s *LocalStore) Put(ctx context.Context, key string, data io.Reader, size int64, _ string) error {
	if data == nil || size < 0 {
		return fmt.Errorf("objectstore: content and non-negative size are required")
	}
	full, err := s.path(key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return fmt.Errorf("objectstore: create object dir: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(full), ".upload-*.tmp")
	if err != nil {
		return fmt.Errorf("objectstore: create temporary object: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		_ = tmp.Close()
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if err = tmp.Chmod(0o640); err != nil {
		return fmt.Errorf("objectstore: set object permissions: %w", err)
	}

	reader := &contextReader{ctx: ctx, reader: io.LimitReader(data, size+1)}
	written, err := io.Copy(tmp, reader)
	if err != nil {
		return fmt.Errorf("objectstore: write object: %w", err)
	}
	if written != size {
		return fmt.Errorf("objectstore: content size mismatch: wrote %d, expected %d", written, size)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("objectstore: close object: %w", err)
	}
	if err = os.Rename(tmpName, full); err != nil {
		return fmt.Errorf("objectstore: commit object: %w", err)
	}
	committed = true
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
		return fmt.Errorf("objectstore: delete object: %w", err)
	}
	return nil
}

// PresignGet 本地存储不支持预签名，内容由业务 HTTP 层代理读取。
func (s *LocalStore) PresignGet(context.Context, string, time.Duration) (string, error) {
	return "", nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	default:
		return r.reader.Read(p)
	}
}
