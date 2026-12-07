package meta

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestServer(t *testing.T, wx *fakeWechat) (*httptest.Server, *fakeWechat) {
	t.Helper()
	svc, _, _, _ := newTestService(wx)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := httptest.NewServer(NewServer(svc, logger).Handler())
	t.Cleanup(server.Close)
	return server, wx
}

func doJSON(t *testing.T, method, url, body, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, payload
}

func TestHealth(t *testing.T) {
	server, _ := newTestServer(t, &fakeWechat{})

	resp, body := doJSON(t, http.MethodGet, server.URL+"/api/v1/health", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	var result map[string]string
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if result["status"] != "ok" {
		t.Fatalf("status field = %q", result["status"])
	}
}

func TestWechatLoginHTTP(t *testing.T) {
	server, _ := newTestServer(t, &fakeWechat{configured: true, openID: "openid-1", unionID: "union-1"})

	resp, body := doJSON(t, http.MethodPost, server.URL+"/api/v1/auth/wechat",
		`{"code":"code-1","nickname":"小明"}`, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}

	var result LoginResult
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if result.UserID == "" || result.AccessToken == "" || result.RefreshToken == "" || result.SessionID == "" {
		t.Fatalf("incomplete login result: %+v", result)
	}
	if !result.Created {
		t.Fatal("created = false, want true")
	}
}

func TestWechatLoginRejectsBadJSON(t *testing.T) {
	server, _ := newTestServer(t, &fakeWechat{configured: true})

	resp, body := doJSON(t, http.MethodPost, server.URL+"/api/v1/auth/wechat", `{"code":`, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "INVALID_ARGUMENT") {
		t.Fatalf("body = %s", body)
	}
}

func TestWSTicketHTTP(t *testing.T) {
	server, _ := newTestServer(t, &fakeWechat{})

	resp, body := doJSON(t, http.MethodPost, server.URL+"/api/v1/auth/device",
		`{"device_id":"device-12345678"}`, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("device login status = %d, body = %s", resp.StatusCode, body)
	}
	var login LoginResult
	if err := json.Unmarshal(body, &login); err != nil {
		t.Fatalf("decode login: %v", err)
	}

	resp, body = doJSON(t, http.MethodPost, server.URL+"/api/v1/ws-ticket", `{}`, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", resp.StatusCode)
	}

	resp, body = doJSON(t, http.MethodPost, server.URL+"/api/v1/ws-ticket", `{}`, login.AccessToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ticket status = %d, body = %s", resp.StatusCode, body)
	}
	var ticket TicketResult
	if err := json.Unmarshal(body, &ticket); err != nil {
		t.Fatalf("decode ticket: %v", err)
	}
	if ticket.Ticket == "" || ticket.ExpiresIn != 60 {
		t.Fatalf("ticket result = %+v", ticket)
	}
}

func TestDeviceLoginDisabledHTTP(t *testing.T) {
	// 默认 newTestService 允许设备登录，这里单独构造禁用配置的服务。
	disabled := NewService(Deps{
		Users:        newFakeUsers(),
		Refresh:      newFakeRefresh(),
		Tickets:      &fakeTickets{},
		Wechat:       &fakeWechat{},
		Signer:       NewSigner([]byte("test-secret-test-secret-test-secret"), 0),
		RefreshTTL:   0,
		TicketTTL:    0,
		DeviceLogin:  false,
		SingleDevice: true,
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	httpServer := httptest.NewServer(NewServer(disabled, logger).Handler())
	t.Cleanup(httpServer.Close)

	resp, body := doJSON(t, http.MethodPost, httpServer.URL+"/api/v1/auth/device", `{"device_id":"device-12345678"}`, "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
}

func TestRateLimit(t *testing.T) {
	server, _ := newTestServer(t, &fakeWechat{})

	var status int
	var retryAfter string
	for i := 0; i < authRateLimit+1; i++ {
		resp, _ := doJSON(t, http.MethodPost, server.URL+"/api/v1/auth/device", `{"device_id":"device-rate-limit"}`, "")
		status = resp.StatusCode
		retryAfter = resp.Header.Get("Retry-After")
	}
	if status != http.StatusTooManyRequests {
		t.Fatalf("last status = %d, want 429", status)
	}
	if retryAfter == "" {
		t.Fatal("429 response should carry Retry-After header")
	}
}
