package apperr

import "fmt"

// 业务错误码，会作为 RPC 错误信息的前缀返回给客户端: "<CODE>: <detail>"。
const (
	CodeInvalidArgument   = "INVALID_ARGUMENT"
	CodeUnauthenticated   = "UNAUTHENTICATED"
	CodeInternal          = "INTERNAL"
	CodeUserBanned        = "USER_BANNED"
	CodeWechatConfig      = "WECHAT_CONFIG_MISSING"
	CodeWechatCodeInvalid = "WECHAT_CODE_INVALID"
	CodeWechatAPIError    = "WECHAT_API_ERROR"
	CodeWechatUnavailable = "WECHAT_API_UNAVAILABLE"

	CodeRoomNotFound     = "ROOM_NOT_FOUND"
	CodeRoomFull         = "ROOM_FULL"
	CodeRoomStarted      = "ROOM_ALREADY_STARTED"
	CodeRoomUnavailable  = "ROOM_UNAVAILABLE"
	CodePermissionDenied = "PERMISSION_DENIED"

	CodeCompetitionNotFound       = "COMPETITION_NOT_FOUND"
	CodeCompetitionForbidden      = "COMPETITION_FORBIDDEN"
	CodeCompetitionMemberRequired = "COMPETITION_MEMBER_REQUIRED"

	CodeRoundNotFound = "ROUND_NOT_FOUND"

	CodeShopProductNotFound = "SHOP_PRODUCT_NOT_FOUND"
	CodeShopOrderNotFound   = "SHOP_ORDER_NOT_FOUND"
	// CodeShopInsufficientDiamonds 表示钻石余额不足。
	CodeShopInsufficientDiamonds = "SHOP_INSUFFICIENT_DIAMONDS"

	CodePaymentConfigMissing = "PAYMENT_CONFIG_MISSING"
	CodePaymentUnavailable   = "PAYMENT_UNAVAILABLE"
	CodePaymentOpenIDMissing = "PAYMENT_OPENID_MISSING"
	CodePaymentOrderState    = "PAYMENT_ORDER_STATE_CONFLICT"

	CodeRateLimited = "RATE_LIMITED"

	CodeVoiceNotFound    = "VOICE_NOT_FOUND"
	CodeVoiceUnavailable = "VOICE_UNAVAILABLE"
)

// Error 是带业务错误码的错误。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string {
	return e.Code + ": " + e.Message
}

// New 构造一个业务错误。
func New(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Errorf 构造一个带格式化详情的业务错误。
func Errorf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}
