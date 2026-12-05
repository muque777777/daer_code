package payment

import (
	"bytes"
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 微信支付 v3 相关错误。
var (
	// ErrConfigMissing 表示商户号等必要配置缺失。
	ErrConfigMissing = errors.New("wechat pay config missing")
	// ErrSignatureInvalid 表示回调验签失败。
	ErrSignatureInvalid = errors.New("wechat pay signature invalid")
	// ErrNotifyInvalid 表示回调内容不合法（事件类型、金额主体或解密失败）。
	ErrNotifyInvalid = errors.New("wechat pay notify invalid")
)

const (
	defaultBaseURL = "https://api.mch.weixin.qq.com"
	jsapiPath      = "/v3/pay/transactions/jsapi"
	queryPath      = "/v3/pay/transactions/out-trade-no"
	// notifyMaxSkew 是回调时间戳允许的最大偏移，避免重放。
	notifyMaxSkew = 5 * time.Minute
)

// Config 是微信支付 v3 客户端配置。
type Config struct {
	AppID           string // 小程序 AppID，与商户号绑定。
	MchID           string // 商户号。
	SerialNo        string // 商户 API 证书序列号。
	APIv3Key        string // API v3 密钥，32 字节。
	PrivateKeyPEM   string // 商户私钥 PEM 内容。
	PlatformCertPEM string // 微信支付平台证书 PEM 内容，用于回调验签。
	NotifyURL       string // 公网 HTTPS 回调地址。
}

// Client 是微信支付 v3 客户端，仅实现小程序 JSAPI 下单与回调验签解密。
type Client struct {
	cfg          Config
	privateKey   *rsa.PrivateKey
	platformCert *x509.Certificate
	httpClient   *http.Client
	baseURL      string
	now          func() time.Time
}

// NewClient 校验配置并构造客户端；缺少必要配置时返回 ErrConfigMissing。
func NewClient(cfg Config) (*Client, error) {
	cfg.AppID = strings.TrimSpace(cfg.AppID)
	cfg.MchID = strings.TrimSpace(cfg.MchID)
	cfg.SerialNo = strings.TrimSpace(cfg.SerialNo)
	cfg.APIv3Key = strings.TrimSpace(cfg.APIv3Key)
	cfg.NotifyURL = strings.TrimSpace(cfg.NotifyURL)

	if cfg.MchID == "" {
		return nil, ErrConfigMissing
	}
	if cfg.AppID == "" || cfg.SerialNo == "" || cfg.NotifyURL == "" {
		return nil, fmt.Errorf("%w: appid/serial_no/notify_url required", ErrConfigMissing)
	}
	if len(cfg.APIv3Key) != 32 {
		return nil, fmt.Errorf("%w: api v3 key must be 32 bytes", ErrConfigMissing)
	}

	privateKey, err := parsePrivateKey(cfg.PrivateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse wechat pay private key: %w", err)
	}
	platformCert, err := parseCertificate(cfg.PlatformCertPEM)
	if err != nil {
		return nil, fmt.Errorf("parse wechat pay platform certificate: %w", err)
	}

	return &Client{
		cfg:          cfg,
		privateKey:   privateKey,
		platformCert: platformCert,
		httpClient:   &http.Client{Timeout: 10 * time.Second},
		baseURL:      defaultBaseURL,
		now:          time.Now,
	}, nil
}

// Configured 返回客户端是否可用。
func (c *Client) Configured() bool {
	return c != nil && c.cfg.MchID != ""
}

// JSAPIOrder 是 JSAPI 下单参数。
type JSAPIOrder struct {
	Description string
	OutTradeNo  string
	AmountFen   int64
	OpenID      string
}

// PayParams 是 wx.requestPayment 所需参数。
type PayParams struct {
	TimeStamp string
	NonceStr  string
	Package   string
	SignType  string
	PaySign   string
}

// JSAPIResult 是 JSAPI 下单结果：预支付 ID 与小程序支付参数。
type JSAPIResult struct {
	PrepayID string
	Params   PayParams
}

// CreateJSAPI 调用微信支付 v3 JSAPI 下单并生成小程序支付参数。
func (c *Client) CreateJSAPI(ctx context.Context, order JSAPIOrder) (*JSAPIResult, error) {
	if !c.Configured() {
		return nil, ErrConfigMissing
	}
	if order.OutTradeNo == "" || order.OpenID == "" || order.AmountFen <= 0 {
		return nil, fmt.Errorf("%w: invalid jsapi order", ErrNotifyInvalid)
	}

	body := map[string]interface{}{
		"appid":        c.cfg.AppID,
		"mchid":        c.cfg.MchID,
		"description":  order.Description,
		"out_trade_no": order.OutTradeNo,
		"notify_url":   c.cfg.NotifyURL,
		"amount": map[string]interface{}{
			"total":    order.AmountFen,
			"currency": "CNY",
		},
		"payer": map[string]interface{}{"openid": order.OpenID},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	timestamp := strconv.FormatInt(c.now().Unix(), 10)
	nonce := randomNonce()
	signature, err := c.sign(http.MethodPost + "\n" + jsapiPath + "\n" + timestamp + "\n" + nonce + "\n" + string(raw) + "\n")
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+jsapiPath, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf(
		`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",signature="%s",timestamp="%s",serial_no="%s"`,
		c.cfg.MchID, nonce, signature, timestamp, c.cfg.SerialNo))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wechat pay jsapi request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read wechat pay response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wechat pay jsapi status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var result struct {
		PrepayID string `json:"prepay_id"`
	}
	if err = json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("decode wechat pay response: %w", err)
	}
	if result.PrepayID == "" {
		return nil, fmt.Errorf("wechat pay response missing prepay_id")
	}

	payTimeStamp := strconv.FormatInt(c.now().Unix(), 10)
	payNonce := randomNonce()
	pkg := "prepay_id=" + result.PrepayID
	paySign, err := c.sign(c.cfg.AppID + "\n" + payTimeStamp + "\n" + payNonce + "\n" + pkg + "\n")
	if err != nil {
		return nil, err
	}

	return &JSAPIResult{
		PrepayID: result.PrepayID,
		Params: PayParams{
			TimeStamp: payTimeStamp,
			NonceStr:  payNonce,
			Package:   pkg,
			SignType:  "RSA",
			PaySign:   paySign,
		},
	}, nil
}

// OrderQuery 是微信支付查单结果。
type OrderQuery struct {
	OutTradeNo    string // 商户订单号。
	TransactionID string // 微信支付订单号；未支付时为空。
	TradeState    string // SUCCESS / NOTPAY / CLOSED / REVOKED / USERPAYING / PAYERROR / REFUND。
	AmountFen     int64  // 订单总金额（分）。
}

// QueryOrder 调用微信支付 v3 查单接口，用于支付回调丢失后的主动补偿。
func (c *Client) QueryOrder(ctx context.Context, outTradeNo string) (*OrderQuery, error) {
	if !c.Configured() {
		return nil, ErrConfigMissing
	}
	if strings.TrimSpace(outTradeNo) == "" {
		return nil, fmt.Errorf("%w: empty out_trade_no", ErrNotifyInvalid)
	}

	path := queryPath + "/" + url.PathEscape(outTradeNo) + "?mchid=" + c.cfg.MchID
	timestamp := strconv.FormatInt(c.now().Unix(), 10)
	nonce := randomNonce()
	signature, err := c.sign(http.MethodGet + "\n" + path + "\n" + timestamp + "\n" + nonce + "\n\n")
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", fmt.Sprintf(
		`WECHATPAY2-SHA256-RSA2048 mchid="%s",nonce_str="%s",signature="%s",timestamp="%s",serial_no="%s"`,
		c.cfg.MchID, nonce, signature, timestamp, c.cfg.SerialNo))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wechat pay query order: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read wechat pay response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wechat pay query status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var result struct {
		AppID         string `json:"appid"`
		MchID         string `json:"mchid"`
		OutTradeNo    string `json:"out_trade_no"`
		TransactionID string `json:"transaction_id"`
		TradeState    string `json:"trade_state"`
		Amount        struct {
			Total    int64  `json:"total"`
			Currency string `json:"currency"`
		} `json:"amount"`
	}
	if err = json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("decode wechat pay response: %w", err)
	}
	if result.AppID != c.cfg.AppID || result.MchID != c.cfg.MchID {
		return nil, fmt.Errorf("%w: query appid/mchid mismatch", ErrNotifyInvalid)
	}
	if result.OutTradeNo != outTradeNo || result.TradeState == "" {
		return nil, fmt.Errorf("%w: query order mismatch", ErrNotifyInvalid)
	}
	if currency := result.Amount.Currency; currency != "" && currency != "CNY" {
		return nil, fmt.Errorf("%w: unsupported currency %s", ErrNotifyInvalid, currency)
	}
	return &OrderQuery{
		OutTradeNo:    result.OutTradeNo,
		TransactionID: result.TransactionID,
		TradeState:    result.TradeState,
		AmountFen:     result.Amount.Total,
	}, nil
}

// PaidNotify 是验签解密后的支付成功通知。
type PaidNotify struct {
	OutTradeNo    string
	TransactionID string
	AppID         string
	MchID         string
	AmountFen     int64
}

// ParseNotify 校验回调签名并解密 resource，返回支付结果。
// 非支付成功事件或内容不合法时返回 ErrNotifyInvalid。
func (c *Client) ParseNotify(ctx context.Context, headers http.Header, body []byte) (*PaidNotify, error) {
	if !c.Configured() {
		return nil, ErrConfigMissing
	}

	timestamp := headers.Get("Wechatpay-Timestamp")
	nonce := headers.Get("Wechatpay-Nonce")
	signature := headers.Get("Wechatpay-Signature")
	serial := headers.Get("Wechatpay-Serial")
	if timestamp == "" || nonce == "" || signature == "" || serial == "" {
		return nil, fmt.Errorf("%w: missing wechatpay headers", ErrSignatureInvalid)
	}

	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid timestamp", ErrSignatureInvalid)
	}
	if skew := c.now().Sub(time.Unix(ts, 0)); skew > notifyMaxSkew || skew < -notifyMaxSkew {
		return nil, fmt.Errorf("%w: timestamp out of range", ErrSignatureInvalid)
	}
	if !strings.EqualFold(serial, c.platformCert.SerialNumber.Text(16)) {
		return nil, fmt.Errorf("%w: unknown platform certificate serial", ErrSignatureInvalid)
	}

	digest := sha256.Sum256([]byte(timestamp + "\n" + nonce + "\n" + string(body) + "\n"))
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return nil, fmt.Errorf("%w: signature is not base64", ErrSignatureInvalid)
	}
	pub, ok := c.platformCert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%w: platform certificate is not RSA", ErrSignatureInvalid)
	}
	if err = rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return nil, fmt.Errorf("%w: verify failed", ErrSignatureInvalid)
	}

	var envelope struct {
		EventType string `json:"event_type"`
		Resource  struct {
			Algorithm      string `json:"algorithm"`
			Ciphertext     string `json:"ciphertext"`
			AssociatedData string `json:"associated_data"`
			Nonce          string `json:"nonce"`
			OriginalType   string `json:"original_type"`
		} `json:"resource"`
	}
	if err = json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("%w: malformed body", ErrNotifyInvalid)
	}
	if envelope.EventType != "TRANSACTION.SUCCESS" {
		return nil, fmt.Errorf("%w: unsupported event %s", ErrNotifyInvalid, envelope.EventType)
	}
	if envelope.Resource.Algorithm != "AEAD_AES_256_GCM" {
		return nil, fmt.Errorf("%w: unsupported algorithm %s", ErrNotifyInvalid, envelope.Resource.Algorithm)
	}

	plaintext, err := decryptResource(c.cfg.APIv3Key, envelope.Resource.Nonce,
		envelope.Resource.AssociatedData, envelope.Resource.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("%w: decrypt resource: %v", ErrNotifyInvalid, err)
	}

	var txn struct {
		AppID         string `json:"appid"`
		MchID         string `json:"mchid"`
		OutTradeNo    string `json:"out_trade_no"`
		TransactionID string `json:"transaction_id"`
		TradeState    string `json:"trade_state"`
		Amount        struct {
			Total    int64  `json:"total"`
			Currency string `json:"currency"`
		} `json:"amount"`
	}
	if err = json.Unmarshal(plaintext, &txn); err != nil {
		return nil, fmt.Errorf("%w: malformed resource", ErrNotifyInvalid)
	}
	if txn.AppID != c.cfg.AppID || txn.MchID != c.cfg.MchID || txn.TradeState != "SUCCESS" {
		return nil, fmt.Errorf("%w: appid/mchid/trade_state mismatch", ErrNotifyInvalid)
	}
	if txn.OutTradeNo == "" || txn.TransactionID == "" || txn.Amount.Total <= 0 {
		return nil, fmt.Errorf("%w: missing transaction fields", ErrNotifyInvalid)
	}

	return &PaidNotify{
		OutTradeNo:    txn.OutTradeNo,
		TransactionID: txn.TransactionID,
		AppID:         txn.AppID,
		MchID:         txn.MchID,
		AmountFen:     txn.Amount.Total,
	}, nil
}

// sign 使用商户私钥做 RSA-SHA256 签名并返回 Base64。
func (c *Client) sign(message string) (string, error) {
	digest := sha256.Sum256([]byte(message))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// decryptResource 用 API v3 密钥做 AES-256-GCM 解密。
func decryptResource(key, nonce, associatedData, ciphertext string) ([]byte, error) {
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, []byte(nonce), data, []byte(associatedData))
}

// parsePrivateKey 兼容 PKCS#8 与 PKCS#1 两种 PEM。
func parsePrivateKey(pemText string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("pem block not found")
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("private key is not RSA")
		}
		return rsaKey, nil
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

// parseCertificate 解析 PEM 证书。
func parseCertificate(pemText string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("pem block not found")
	}
	return x509.ParseCertificate(block.Bytes)
}

// randomNonce 生成 32 字符随机串，满足微信支付 nonce 要求。
func randomNonce() string {
	buf := make([]byte, 16)
	// crypto/rand.Read 在 Go 1.24+ 保证不返回错误。
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
