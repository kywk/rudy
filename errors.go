package rudy

import "time"

// ErrorKind 可直接用於 errors.Is。分類描述本次操作，不代表任務狀態。
type ErrorKind uint8

const (
	InvalidConfig ErrorKind = iota + 1
	InvalidRequest
	AuthenticationFailed
	PermissionDenied
	EndpointDenied
	UnsupportedCapability
	RateLimited
	QuotaExceeded
	Timeout
	Unavailable
	InvalidResponse
	VerificationFailed
	UnknownOutcome
)

var kindNames = [...]string{
	InvalidConfig:         "InvalidConfig",
	InvalidRequest:        "InvalidRequest",
	AuthenticationFailed:  "AuthenticationFailed",
	PermissionDenied:      "PermissionDenied",
	EndpointDenied:        "EndpointDenied",
	UnsupportedCapability: "UnsupportedCapability",
	RateLimited:           "RateLimited",
	QuotaExceeded:         "QuotaExceeded",
	Timeout:               "Timeout",
	Unavailable:           "Unavailable",
	InvalidResponse:       "InvalidResponse",
	VerificationFailed:    "VerificationFailed",
	UnknownOutcome:        "UnknownOutcome",
}

func (k ErrorKind) Error() string {
	if k == 0 || int(k) >= len(kindNames) {
		return "unclassified"
	}
	return kindNames[k]
}

// Error 供 errors.As 取得來源資訊。只填入去敏後的代碼與識別碼。
type Error struct {
	Kind       ErrorKind
	HTTPStatus int
	SourceCode string
	TraceID    string
	RetryAfter *time.Duration // nil 表示來源沒有提供建議。
	Reason     string         // 去敏原因，不得填入原始回應或底層錯誤全文。
}

// Error 僅輸出固定分類，避免將來源資料寫入日誌。
func (e *Error) Error() string { return "rudy: " + e.Kind.Error() }
func (e *Error) Unwrap() error { return e.Kind }
