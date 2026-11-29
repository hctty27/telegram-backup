package storage

import (
	"errors"
	"math/rand/v2"
	"strings"
	"time"
)

// FaultCode contains only application-authored values, never rclone output.
type FaultCode string

const (
	RateLimited FaultCode = "DRIVE_RATE_LIMIT"
	Authorization FaultCode = "DRIVE_AUTHORIZATION"
	QuotaExceeded FaultCode = "DRIVE_QUOTA"
	NetworkFailure FaultCode = "DRIVE_NETWORK"
)

type ProviderError struct { Code FaultCode }
func (e *ProviderError) Error() string { return string(e.Code) }

type BackoffError struct {
	Code FaultCode
	Wait time.Duration
}
func (e *BackoffError) Error() string { return string(e.Code) + ": storage cooldown active" }

// rclone logs may contain credentials and filenames. Recognize only a bounded
// set of provider-specific markers; discard all original messages.
func classifyProviderMessage(msg string) FaultCode {
	msg = strings.ToLower(msg)
	if strings.Contains(msg, "googleapi: error 429") ||
		(strings.Contains(msg, "googleapi: error 403") &&
		 (strings.Contains(msg, "ratelimitexceeded") || strings.Contains(msg, "userratelimitexceeded") || strings.Contains(msg, "dailylimitexceeded"))) {
		return RateLimited
	}
	if strings.Contains(msg, "googleapi: error 401") ||
		(strings.Contains(msg, "oauth2:") && strings.Contains(msg, "invalid_grant")) {
		return Authorization
	}
	if strings.Contains(msg, "googleapi: error 403") && strings.Contains(msg, "storagequotaexceeded") {
		return QuotaExceeded
	}
	// Require transport-specific markers; a generic file error or HTTP 403
	// is not sufficient evidence of a shared network outage.
	if strings.Contains(msg, "dial tcp") && (strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "connection refused") || strings.Contains(msg, "no such host")) ||
		strings.Contains(msg, "tls handshake timeout") ||
		strings.Contains(msg, "googleapi: error 502") ||
		strings.Contains(msg, "googleapi: error 503") ||
		strings.Contains(msg, "googleapi: error 504") {
		return NetworkFailure
	}
	return ""
}

func providerFailure(code FaultCode, fallback string) error {
	if code != "" { return &ProviderError{Code:code} }
	return errors.New(fallback)
}

func cooldownFor(code FaultCode) time.Duration {
	switch code {
	case RateLimited, NetworkFailure: return time.Minute
	case Authorization, QuotaExceeded: return 15*time.Minute
	default: return 0
	}
}

// A non-empty prior cooldown code means the next serialized provider operation
// is a recovery probe. A known network failure then reopens immediately.
func networkFailureCount(previous int, probing bool) int {
	if probing { return 3 }
	return min(3, previous+1)
}

// Recovery backoff increases only after repeated failed provider probes.
// Jitter desynchronizes independent remotes; never reduce the base delay.
// Authorization and quota retain the separate fixed recovery interval.
func recoveryDelay(code FaultCode, level int) time.Duration {
 base:=cooldownFor(code)
 if code!=RateLimited&&code!=NetworkFailure{return base}
 level=max(0,min(5,level))
 delay:=min(15*time.Minute,base*time.Duration(1<<level))
 return min(15*time.Minute,delay+time.Duration(rand.Int64N(int64(delay/10)+1)))
}
