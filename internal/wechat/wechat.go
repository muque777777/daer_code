package wechat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultEndpoint           = "https://api.weixin.qq.com/sns/jscode2session"
	defaultTokenEndpoint      = "https://api.weixin.qq.com/cgi-bin/token"
	defaultMediaCheckEndpoint = "https://api.weixin.qq.com/wxa/media_check_async"
)

// ErrConfigMissing 表示微信 AppID / AppSecret 未配置。
var ErrConfigMissing = errors.New("wechat appid/appsecret not configured")

// ErrUnavailable 表示调用微信接口失败（网络错误、响应异常等）。
// 该错误不携带底层请求 URL 与查询串，避免 AppSecret 等敏感参数随错误信息外泄。
var ErrUnavailable = errors.New("wechat api unavailable")

// Session 是 jscode2session 返回的会话信息。
type Session struct {
	OpenID     string
	UnionID    string
	SessionKey string
}

// APIError 是微信接口返回的业务错误。
type APIError struct {
	ErrCode int
	ErrMsg  string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("wechat api error %d: %s", e.ErrCode, e.ErrMsg)
}

// IsInvalidCode 判断错误是否为 code 无效/已使用。
func IsInvalidCode(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrCode {
	case 40029, 40163, 41008:
		return true
	default:
		return false
	}
}

// IsAPIError 判断错误是否来自微信接口的业务返回。
func IsAPIError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr)
}

// IsConfigError 判断错误是否为 AppID / AppSecret 配置错误。
func IsConfigError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrCode {
	case 40013, 40125, 41004:
		return true
	default:
		return false
	}
}

// Client 调用微信小程序服务端接口。
type Client struct {
	appID              string
	appSecret          string
	endpoint           string
	tokenEndpoint      string
	mediaCheckEndpoint string
	httpClient         *http.Client

	tokenMu        sync.Mutex
	token          string
	tokenExpiresAt time.Time
}

func NewClient(appID, appSecret string) *Client {
	return &Client{
		appID:              strings.TrimSpace(appID),
		appSecret:          strings.TrimSpace(appSecret),
		endpoint:           defaultEndpoint,
		tokenEndpoint:      defaultTokenEndpoint,
		mediaCheckEndpoint: defaultMediaCheckEndpoint,
		httpClient:         &http.Client{Timeout: 5 * time.Second},
	}
}

// Configured 返回 AppID / AppSecret 是否已配置。
func (c *Client) Configured() bool {
	return c.appID != "" && c.appSecret != ""
}

// Code2Session 用 wx.login 的 code 换取 openid / session_key。
func (c *Client) Code2Session(ctx context.Context, code string) (*Session, error) {
	if !c.Configured() {
		return nil, ErrConfigMissing
	}

	query := url.Values{}
	query.Set("appid", c.appID)
	query.Set("secret", c.appSecret)
	query.Set("js_code", code)
	query.Set("grant_type", "authorization_code")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"?"+query.Encode(), nil)
	if err != nil {
		// 底层错误可能包含完整 URL（含 secret），统一替换为不含敏感参数的哨兵错误。
		return nil, fmt.Errorf("build wechat request: %w", ErrUnavailable)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// url.Error 会携带完整请求地址与查询串，禁止直接返回给上层。
		return nil, fmt.Errorf("request wechat api: %w", ErrUnavailable)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read wechat response: %w", ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wechat api http status %d: %w", resp.StatusCode, ErrUnavailable)
	}

	var result struct {
		OpenID     string `json:"openid"`
		UnionID    string `json:"unionid"`
		SessionKey string `json:"session_key"`
		ErrCode    int    `json:"errcode"`
		ErrMsg     string `json:"errmsg"`
	}
	if err = json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode wechat response: %w", ErrUnavailable)
	}
	if result.ErrCode != 0 {
		return nil, &APIError{ErrCode: result.ErrCode, ErrMsg: result.ErrMsg}
	}
	if result.OpenID == "" {
		return nil, fmt.Errorf("wechat response missing openid: %w", ErrUnavailable)
	}

	return &Session{
		OpenID:     result.OpenID,
		UnionID:    result.UnionID,
		SessionKey: result.SessionKey,
	}, nil
}
