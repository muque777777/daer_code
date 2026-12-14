package wechat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// AccessToken 获取接口调用凭证，带进程内缓存并在过期前 5 分钟刷新。
func (c *Client) AccessToken(ctx context.Context) (string, error) {
	if !c.Configured() {
		return "", ErrConfigMissing
	}

	c.tokenMu.Lock()
	if c.token != "" && time.Now().Before(c.tokenExpiresAt) {
		token := c.token
		c.tokenMu.Unlock()
		return token, nil
	}
	c.tokenMu.Unlock()

	return c.refreshAccessToken(ctx)
}

func (c *Client) refreshAccessToken(ctx context.Context) (string, error) {
	query := url.Values{}
	query.Set("grant_type", "client_credential")
	query.Set("appid", c.appID)
	query.Set("secret", c.appSecret)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.tokenEndpoint+"?"+query.Encode(), nil)
	if err != nil {
		return "", fmt.Errorf("build access token request: %w", ErrUnavailable)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request access token: %w", ErrUnavailable)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read access token response: %w", ErrUnavailable)
	}
	var result struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		ErrCode     int    `json:"errcode"`
		ErrMsg      string `json:"errmsg"`
	}
	if err = json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("decode access token response: %w", ErrUnavailable)
	}
	if result.ErrCode != 0 {
		return "", &APIError{ErrCode: result.ErrCode, ErrMsg: result.ErrMsg}
	}
	if result.AccessToken == "" {
		return "", fmt.Errorf("empty access token: %w", ErrUnavailable)
	}

	ttl := time.Duration(result.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 2 * time.Hour
	}
	if ttl > 5*time.Minute {
		ttl -= 5 * time.Minute
	}

	c.tokenMu.Lock()
	c.token = result.AccessToken
	c.tokenExpiresAt = time.Now().Add(ttl)
	c.tokenMu.Unlock()
	return result.AccessToken, nil
}

// MediaCheckAsync 提交异步内容安全审核，返回 trace_id 用于匹配回调。
// mediaType: 1 图片 / 2 音频；scene: 1 资料 / 2 评论 / 3 论坛 / 4 社交日志。
func (c *Client) MediaCheckAsync(ctx context.Context, mediaURL string, mediaType int32, openID string) (string, error) {
	if !c.Configured() {
		return "", ErrConfigMissing
	}
	if strings.TrimSpace(mediaURL) == "" {
		return "", fmt.Errorf("media url is required")
	}

	token, err := c.AccessToken(ctx)
	if err != nil {
		return "", err
	}

	payload, err := json.Marshal(map[string]any{
		"media_url":  mediaURL,
		"media_type": mediaType,
		"version":    2,
		"scene":      4,
		"openid":     openID,
	})
	if err != nil {
		return "", fmt.Errorf("encode media check request: %w", err)
	}

	endpoint := c.mediaCheckEndpoint + "?access_token=" + url.QueryEscape(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build media check request: %w", ErrUnavailable)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request media check: %w", ErrUnavailable)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("read media check response: %w", ErrUnavailable)
	}
	var result struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
		TraceID string `json:"trace_id"`
	}
	if err = json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("decode media check response: %w", ErrUnavailable)
	}
	if result.ErrCode != 0 {
		return "", &APIError{ErrCode: result.ErrCode, ErrMsg: result.ErrMsg}
	}
	if result.TraceID == "" {
		return "", fmt.Errorf("empty media check trace_id: %w", ErrUnavailable)
	}
	return result.TraceID, nil
}
