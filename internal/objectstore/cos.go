package objectstore

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tencentyun/cos-go-sdk-v5"
)

// COSConfig 是腾讯云对象存储的连接参数。
type COSConfig struct {
	SecretID  string
	SecretKey string
	Bucket    string // 形如 daer-1250000000。
	Region    string // 形如 ap-guangzhou。
	// Endpoint 可选，自定义访问域名；为空时使用 {bucket}.cos.{region}.myqcloud.com。
	Endpoint string
	// Timeout 是单次 COS 请求超时；零值使用 15 秒，视频素材可设置更长。
	Timeout time.Duration
}

// Configured 返回 COS 连接参数是否完整。
func (c COSConfig) Configured() bool {
	return strings.TrimSpace(c.SecretID) != "" && strings.TrimSpace(c.SecretKey) != "" &&
		strings.TrimSpace(c.Bucket) != "" && strings.TrimSpace(c.Region) != ""
}

// COSStore 使用腾讯云 COS 官方 Go SDK 保存对象。
type COSStore struct {
	client    *cos.Client
	secretID  string
	secretKey string
}

// NewCOSStore 创建 COS 存储实现。
func NewCOSStore(cfg COSConfig) (*COSStore, error) {
	if !cfg.Configured() {
		return nil, fmt.Errorf("objectstore: complete cos secret id/key, bucket and region are required")
	}

	var bucketURL *url.URL
	var err error
	if cfg.Endpoint != "" {
		bucketURL, err = url.Parse(cfg.Endpoint)
	} else {
		bucketURL, err = cos.NewBucketURL(cfg.Bucket, cfg.Region, true)
	}
	if err != nil {
		return nil, fmt.Errorf("objectstore: build cos bucket url: %w", err)
	}

	client := cos.NewClient(&cos.BaseURL{BucketURL: bucketURL}, &http.Client{
		Timeout: requestTimeout(cfg.Timeout),
		Transport: &cos.AuthorizationTransport{
			SecretID:  cfg.SecretID,
			SecretKey: cfg.SecretKey,
		},
	})
	return &COSStore{client: client, secretID: cfg.SecretID, secretKey: cfg.SecretKey}, nil
}

func requestTimeout(configured time.Duration) time.Duration {
	if configured > 0 {
		return configured
	}
	return 15 * time.Second
}

func (s *COSStore) Name() string { return "cos" }

func (s *COSStore) Put(ctx context.Context, key string, data io.Reader, size int64, contentType string) error {
	if data == nil || size < 0 {
		return fmt.Errorf("objectstore: content and non-negative size are required")
	}
	opt := &cos.ObjectPutOptions{
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentType:   contentType,
			ContentLength: size,
			CacheControl:  "no-store",
		},
	}
	if _, err := s.client.Object.Put(ctx, key, data, opt); err != nil {
		return fmt.Errorf("objectstore: cos put %s: %w", key, err)
	}
	return nil
}

// Open COS 不提供本地读取；下载通过 302 跳转到预签名地址。
func (s *COSStore) Open(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, ErrNotSupported
}

func (s *COSStore) Delete(ctx context.Context, key string) error {
	if _, err := s.client.Object.Delete(ctx, key); err != nil {
		return fmt.Errorf("objectstore: cos delete %s: %w", key, err)
	}
	return nil
}

func (s *COSStore) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = time.Hour
	}
	signed, err := s.client.Object.GetPresignedURL(ctx, http.MethodGet, key,
		s.secretID, s.secretKey, ttl, nil)
	if err != nil {
		return "", fmt.Errorf("objectstore: cos presign %s: %w", key, err)
	}
	return signed.String(), nil
}
