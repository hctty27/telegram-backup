package storage

import (
	"errors"
	"strings"
	"time"
)

// FaultCode contains only application-authored values, never rclone output.
type FaultCode string

const (
	RateLimited FaultCode = "DRIVE_RATE_LIMIT"
	Authorization FaultCode = "DRIVE_AUTHORIZATION"
	QuotaExceeded FaultCode = "DRIVE_QUOTA"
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
	return ""
}

func providerFailure(code FaultCode, fallback string) error {
	if code != "" { return &ProviderError{Code:code} }
	return errors.New(fallback)
}

func cooldownFor(code FaultCode) time.Duration {
	switch code {
	case RateLimited: return time.Minute
	case Authorization, QuotaExceeded: return 15*time.Minute
	default: return 0
	}
}
