package voice

import (
	"bytes"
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
	Bucket    string // 形如 daer-voice-1250000000
	Region    string // 形如 ap-guangzhou
	// Endpoint 可选，自定义访问域名；为空时使用 {bucket}.cos.{region}.myqcloud.com。
	Endpoint string
}

// COSStore 使用腾讯云 COS 官方 Go SDK 保存语音音频。
type COSStore struct {
	client    *cos.Client
	secretID  string
	secretKey string
}

// NewCOSStore 创建 COS 存储实现。
func NewCOSStore(cfg COSConfig) (*COSStore, error) {
	if strings.TrimSpace(cfg.SecretID) == "" || strings.TrimSpace(cfg.SecretKey) == "" {
		return nil, fmt.Errorf("voice: cos secret id/key is required")
	}
	if strings.TrimSpace(cfg.Bucket) == "" || strings.TrimSpace(cfg.Region) == "" {
		return nil, fmt.Errorf("voice: cos bucket/region is required")
	}

	var bucketURL *url.URL
	var err error
	if cfg.Endpoint != "" {
		bucketURL, err = url.Parse(cfg.Endpoint)
	} else {
		bucketURL, err = cos.NewBucketURL(cfg.Bucket, cfg.Region, true)
	}
	if err != nil {
		return nil, fmt.Errorf("voice: build cos bucket url: %w", err)
	}

	client := cos.NewClient(&cos.BaseURL{BucketURL: bucketURL}, &http.Client{
		Timeout: 15 * time.Second,
		Transport: &cos.AuthorizationTransport{
			SecretID:  cfg.SecretID,
			SecretKey: cfg.SecretKey,
		},
	})
	return &COSStore{client: client, secretID: cfg.SecretID, secretKey: cfg.SecretKey}, nil
}

func (s *COSStore) Name() string { return "cos" }

func (s *COSStore) Put(ctx context.Context, key string, data []byte, contentType string) error {
	opt := &cos.ObjectPutOptions{
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentType: contentType,
			// 语音文件只在 24 小时内被访问，禁止 CDN/浏览器长时间缓存。
			CacheControl: "no-store",
		},
	}
	if _, err := s.client.Object.Put(ctx, key, bytes.NewReader(data), opt); err != nil {
		return fmt.Errorf("voice: cos put %s: %w", key, err)
	}
	return nil
}

// Open COS 不提供本地读取；播放通过 302 跳转到预签名地址。
func (s *COSStore) Open(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, ErrNotSupported
}

func (s *COSStore) Delete(ctx context.Context, key string) error {
	if _, err := s.client.Object.Delete(ctx, key); err != nil {
		return fmt.Errorf("voice: cos delete %s: %w", key, err)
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
		return "", fmt.Errorf("voice: cos presign %s: %w", key, err)
	}
	return signed.String(), nil
}
