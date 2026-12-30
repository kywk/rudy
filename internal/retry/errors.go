package retry

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kywk/rudy"
)

// Rejected 只列可確認來源未執行的狀態碼，其餘一律視為結果不明。
func Rejected(status int) bool {
	return status/100 == 4 && status != http.StatusRequestTimeout || status == http.StatusNotImplemented
}

// HTTP 只接收協定層抽出的非機密代碼和追蹤識別碼，不接收本文或完整標頭。
func HTTP(status int, code, trace, retryAfter string) *rudy.Error {
	var kind rudy.ErrorKind
	switch {
	case status == 401:
		kind = rudy.AuthenticationFailed
	case status == 403:
		kind = rudy.PermissionDenied
	case status == 402 || code == "insufficient_quota" || code == "quota_exceeded":
		kind = rudy.QuotaExceeded
	case status == 408 || status == 504:
		kind = rudy.Timeout
	case status == 429:
		kind = rudy.RateLimited
	case status == 501:
		kind = rudy.UnsupportedCapability
	case status == 500 || status == 502 || status == 503:
		kind = rudy.Unavailable
	case status >= 400 && status < 500:
		kind = rudy.InvalidRequest
	default:
		kind = rudy.InvalidResponse
	}
	return &rudy.Error{Kind: kind, HTTPStatus: status, SourceCode: identifier(code), TraceID: identifier(trace), RetryAfter: parseDelay(retryAfter), Reason: "HTTP " + kind.Error()}
}

var validID = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,127}$`)

func identifier(s string) string {
	if !validID.MatchString(s) || strings.HasPrefix(s, "sk-") || strings.HasPrefix(s, "eyJ") {
		return ""
	}
	return s
}

func parseDelay(raw string) *time.Duration {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	if date, err := http.ParseTime(s); err == nil {
		d := max(time.Until(date), 0)
		return &d
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return nil
		}
	}
	seconds, err := strconv.ParseUint(s, 10, 64)
	// 過大的合法秒數不可當成沒有提示而提早重送。
	d := time.Duration(math.MaxInt64)
	if err == nil && seconds <= uint64(math.MaxInt64/time.Second) {
		d = time.Duration(seconds) * time.Second
	}
	return &d
}

// Classify 不保留 SDK 錯誤鏈、網址或自由文字。協定層可先標註 Rudy 類別。
func Classify(err error) error {
	if err == nil {
		return nil
	}
	var detail *rudy.Error
	var kind rudy.ErrorKind
	var network net.Error
	var cert *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	switch {
	case errors.As(err, &detail):
		clean := *detail
		clean.SourceCode = identifier(clean.SourceCode)
		clean.TraceID = identifier(clean.TraceID)
		clean.Reason = clean.Kind.Error()
		if clean.RetryAfter != nil {
			d := *clean.RetryAfter
			clean.RetryAfter = &d
		}
		var result error = &clean
		if clean.Kind == rudy.Timeout && errors.Is(err, context.DeadlineExceeded) {
			result = errors.Join(result, context.DeadlineExceeded)
		}
		if clean.Kind != rudy.UnknownOutcome && errors.Is(err, rudy.UnknownOutcome) {
			result = errors.Join(result, rudy.UnknownOutcome)
		}
		return result
	case errors.As(err, &kind):
		return &rudy.Error{Kind: kind, Reason: kind.Error()}
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return errors.Join(&rudy.Error{Kind: rudy.Timeout, Reason: "deadline exceeded"}, context.DeadlineExceeded)
	case errors.As(err, &cert) || errors.As(err, &authority) || errors.As(err, &hostname) || errors.As(err, &invalid):
		kind = rudy.InvalidConfig
	case errors.As(err, &network):
		if network.Timeout() {
			kind = rudy.Timeout
		} else {
			kind = rudy.Unavailable
		}
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		kind = rudy.Unavailable
	default:
		kind = rudy.InvalidResponse
	}
	return &rudy.Error{Kind: kind, Reason: kind.Error()}
}
