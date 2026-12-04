package payment

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

type testKeys struct {
	merchantKey     *rsa.PrivateKey
	merchantPEM     []byte
	platformKey     *rsa.PrivateKey
	platformCertPEM []byte
	platformSerial  string
}

func newTestKeys(t *testing.T) testKeys {
	t.Helper()
	merchant, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate merchant key: %v", err)
	}
	platform, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate platform key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(0x1234abcd),
		Subject:      pkix.Name{CommonName: "wechat pay platform"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &platform.PublicKey, platform)
	if err != nil {
		t.Fatalf("create platform certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse platform certificate: %v", err)
	}
	return testKeys{
		merchantKey:     merchant,
		merchantPEM:     pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(merchant)}),
		platformKey:     platform,
		platformCertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		platformSerial:  cert.SerialNumber.Text(16),
	}
}

func testConfig(keys testKeys) Config {
	return Config{
		AppID:           "wx-test-app",
		MchID:           "mch-test",
		SerialNo:        "merchant-serial",
		APIv3Key:        "0123456789abcdef0123456789abcdef",
		PrivateKeyPEM:   string(keys.merchantPEM),
		PlatformCertPEM: string(keys.platformCertPEM),
		NotifyURL:       "https://example.com/daer/pay/notify",
	}
}

func TestNewClientRequiresConfig(t *testing.T) {
	if _, err := NewClient(Config{}); err == nil {
		t.Fatal("缺少商户号时应返回错误")
	}
	if _, err := NewClient(Config{MchID: "mch", AppID: "app", SerialNo: "s", APIv3Key: "short", NotifyURL: "https://x"}); err == nil {
		t.Fatal("API v3 密钥长度非法时应返回错误")
	}
}

func TestCreateJSAPI(t *testing.T) {
	keys := newTestKeys(t)
	var gotBody map[string]interface{}
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"prepay_id":"wx-prepay-1"}`))
	}))
	defer server.Close()

	client, err := NewClient(testConfig(keys))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.baseURL = server.URL

	result, err := client.CreateJSAPI(context.Background(), JSAPIOrder{
		Description: "60 钻石",
		OutTradeNo:  "D20260101000000abcdef01",
		AmountFen:   600,
		OpenID:      "openid-1",
	})
	if err != nil {
		t.Fatalf("CreateJSAPI: %v", err)
	}
	if result.PrepayID != "wx-prepay-1" || result.Params.Package != "prepay_id=wx-prepay-1" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Params.SignType != "RSA" || result.Params.PaySign == "" || result.Params.TimeStamp == "" || result.Params.NonceStr == "" {
		t.Fatalf("unexpected pay params: %+v", result.Params)
	}
	if gotBody["out_trade_no"] != "D20260101000000abcdef01" {
		t.Fatalf("unexpected body: %v", gotBody)
	}
	amount, _ := gotBody["amount"].(map[string]interface{})
	if amount["total"] != float64(600) {
		t.Fatalf("unexpected amount: %v", gotBody["amount"])
	}
	if !hasPrefix(gotAuth, "WECHATPAY2-SHA256-RSA2048 ") {
		t.Fatalf("unexpected authorization: %s", gotAuth)
	}

	// 校验 JSAPI 二次签名。
	message := testConfig(keys).AppID + "\n" + result.Params.TimeStamp + "\n" + result.Params.NonceStr + "\n" + result.Params.Package + "\n"
	digest := sha256.Sum256([]byte(message))
	sig, err := base64.StdEncoding.DecodeString(result.Params.PaySign)
	if err != nil {
		t.Fatalf("decode pay sign: %v", err)
	}
	if err = rsa.VerifyPKCS1v15(&keys.merchantKey.PublicKey, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("verify pay sign: %v", err)
	}
}

func TestParseNotifySuccess(t *testing.T) {
	keys := newTestKeys(t)
	cfg := testConfig(keys)
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	headers, body := buildNotify(t, keys, cfg, time.Now())
	notify, err := client.ParseNotify(context.Background(), headers, body)
	if err != nil {
		t.Fatalf("ParseNotify: %v", err)
	}
	if notify.OutTradeNo != "D-order-1" || notify.TransactionID != "wx-txn-1" || notify.AmountFen != 600 {
		t.Fatalf("unexpected notify: %+v", notify)
	}
}

func TestParseNotifyRejectsTamperedBody(t *testing.T) {
	keys := newTestKeys(t)
	cfg := testConfig(keys)
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	headers, body := buildNotify(t, keys, cfg, time.Now())
	tampered := append([]byte{}, body...)
	tampered[len(tampered)-2] ^= 0x01
	if _, err = client.ParseNotify(context.Background(), headers, tampered); err == nil {
		t.Fatal("篡改 body 后应验签失败")
	}
}

func TestParseNotifyRejectsExpiredTimestamp(t *testing.T) {
	keys := newTestKeys(t)
	cfg := testConfig(keys)
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	headers, body := buildNotify(t, keys, cfg, time.Now().Add(-10*time.Minute))
	if _, err = client.ParseNotify(context.Background(), headers, body); err == nil {
		t.Fatal("过期回调应被拒绝")
	}
}

func buildNotify(t *testing.T, keys testKeys, cfg Config, ts time.Time) (http.Header, []byte) {
	t.Helper()
	const nonce = "notify-nonce"
	const associatedData = "transaction"
	plaintext, err := json.Marshal(map[string]interface{}{
		"appid":          cfg.AppID,
		"mchid":          cfg.MchID,
		"out_trade_no":   "D-order-1",
		"transaction_id": "wx-txn-1",
		"trade_state":    "SUCCESS",
		"amount":         map[string]interface{}{"total": 600, "currency": "CNY"},
	})
	if err != nil {
		t.Fatalf("marshal transaction: %v", err)
	}

	block, err := aes.NewCipher([]byte(cfg.APIv3Key))
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("new gcm: %v", err)
	}
	ciphertext := gcm.Seal(nil, []byte(nonce), plaintext, []byte(associatedData))

	body, err := json.Marshal(map[string]interface{}{
		"id":         "evt-1",
		"event_type": "TRANSACTION.SUCCESS",
		"resource": map[string]interface{}{
			"algorithm":       "AEAD_AES_256_GCM",
			"ciphertext":      base64.StdEncoding.EncodeToString(ciphertext),
			"associated_data": associatedData,
			"nonce":           nonce,
			"original_type":   "transaction",
		},
	})
	if err != nil {
		t.Fatalf("marshal notify: %v", err)
	}

	timestamp := strconv.FormatInt(ts.Unix(), 10)
	digest := sha256.Sum256([]byte(timestamp + "\n" + nonce + "\n" + string(body) + "\n"))
	sig, err := rsa.SignPKCS1v15(rand.Reader, keys.platformKey, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign notify: %v", err)
	}

	headers := http.Header{}
	headers.Set("Wechatpay-Timestamp", timestamp)
	headers.Set("Wechatpay-Nonce", nonce)
	headers.Set("Wechatpay-Signature", base64.StdEncoding.EncodeToString(sig))
	headers.Set("Wechatpay-Serial", keys.platformSerial)
	return headers, body
}

func hasPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
