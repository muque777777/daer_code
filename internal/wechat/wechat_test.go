package wechat

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type failingRoundTripper struct{}

func (failingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	// 模拟 http.Client.Do 返回的 url.Error，其中包含完整的请求地址与查询串。
	return nil, &url.Error{Op: req.Method, URL: req.URL.String(), Err: errors.New("dial tcp: i/o timeout")}
}

func TestCode2SessionTransportErrorHidesSecret(t *testing.T) {
	client := NewClient("wx-app-id", "wx-super-secret")
	client.httpClient = &http.Client{Transport: failingRoundTripper{}}

	_, err := client.Code2Session(context.Background(), "login-code")
	if err == nil {
		t.Fatal("请求失败时应返回错误")
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("错误应可识别为 ErrUnavailable，实际 %v", err)
	}
	for _, sensitive := range []string{"wx-super-secret", "secret=", "login-code"} {
		if strings.Contains(err.Error(), sensitive) {
			t.Fatalf("错误信息泄漏敏感参数 %q: %v", sensitive, err)
		}
	}
}
