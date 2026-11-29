package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/gotd/td/tgerr"
	"github.com/hctty27/telegram-backup/internal/monitor"
	"github.com/hctty27/telegram-backup/internal/storage"
	tgservice "github.com/hctty27/telegram-backup/internal/telegram"
	"github.com/riverqueue/river"
)

// transferDiagnostic is safe to persist and display. Never interpolate arbitrary
// SDK errors, URLs, paths, credentials or RPC messages into its text.
func transferDiagnostic(err error) string {
	var cloudBackoff *storage.BackoffError
	if errors.As(err, &cloudBackoff) {
		return fmt.Sprintf("%s: wait %s", cloudBackoff.Code, cloudBackoff.Wait)
	}
	var cloudFault *storage.ProviderError
	if errors.As(err, &cloudFault) {
		return string(cloudFault.Code)
	}
	var backoff *tgservice.BackoffError
	if errors.As(err, &backoff) {
		if backoff.Auth { return "TELEGRAM_AUTH: reauthorization required" }
		if backoff.Network { return fmt.Sprintf("TELEGRAM_NETWORK: wait %s", backoff.Wait) }
		return fmt.Sprintf("TELEGRAM_RATE_LIMIT: wait %s", backoff.Wait)
	}
	if rpc, ok := tgerr.As(err); ok {
		switch rpc.Type {
		case "FLOOD_WAIT", "FLOOD_PREMIUM_WAIT":
			return fmt.Sprintf("TELEGRAM_RATE_LIMIT: %s (%d seconds)", rpc.Type, rpc.Argument)
		case "FILE_REFERENCE_EXPIRED", "FILE_REFERENCE_EMPTY", "FILE_REFERENCE_INVALID":
			return "TELEGRAM_FILE_REFERENCE: file reference is expired or invalid"
		case "AUTH_KEY_UNREGISTERED", "AUTH_KEY_DUPLICATED", "SESSION_REVOKED", "SESSION_EXPIRED":
			return "TELEGRAM_AUTH: authorization is no longer valid"
		case "CHANNEL_PRIVATE", "CHAT_ADMIN_REQUIRED", "CHAT_FORBIDDEN", "USER_BANNED_IN_CHANNEL":
			return "TELEGRAM_ACCESS: access to the requested chat is restricted"
		case "FILE_ID_INVALID", "LOCATION_INVALID", "MSG_ID_INVALID", "MESSAGE_ID_INVALID":
			return "TELEGRAM_MEDIA_INVALID: "+rpc.Type
		default:
			return fmt.Sprintf("TELEGRAM_RPC: server returned RPC code %d (unrecognized error type)", rpc.Code)
		}
	}
	switch {
	case errors.Is(err, monitor.ErrIdle):
		return "TRANSFER_IDLE: no forward transfer progress before idle deadline"
	case errors.Is(err, context.Canceled):
		return "CANCELLED: execution context cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "TIMEOUT: execution deadline exceeded"
	case errors.Is(err, syscall.ENOSPC):
		return "DISK_FULL: no space left on device"
	case errors.Is(err, os.ErrPermission):
		return "PERMISSION: local permission denied"
	case errors.Is(err, os.ErrNotExist):
		return "LOCAL_FILE_MISSING: required local file not found"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.EPIPE):
		return "NETWORK_CONNECTION: connection reset, refused or broken"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "UNEXPECTED_EOF: transfer ended prematurely"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "NETWORK_TIMEOUT: network request timed out"
		}
		return "NETWORK_ERROR: network operation failed"
	}
	if errors.Is(err,tgservice.ErrSourceMediaChanged){return "SOURCE_MEDIA_CHANGED: media is missing or changed since discovery"}
	// Only exact, application-authored messages may be emitted, never arbitrary
	// error strings (including wrapper messages).
	for current := err; current != nil; current = errors.Unwrap(current) {
		switch current.Error() {
		case "media data center unavailable":
			return "TELEGRAM_MEDIA_DC: media data center unavailable"
		case "media missing or changed since discovery":
			return "SOURCE_MEDIA_CHANGED: media is missing or changed since discovery"
		case "staged file conflict; operator inspection required":
			return "STAGING_CONFLICT: staged file conflicts with expected metadata"
		case "unexpected staging path", "staged file missing or changed":
			return "STAGING_INVALID: staged file is missing, changed or invalid"
		case "verified size mismatch":
			return "VERIFY_SIZE_MISMATCH: verified size differs from expected size"
		}
	}
	return "UNKNOWN: unclassified failure; raw details withheld to protect credentials"
}

// Record before returning a sanitized error to River. Preserve the original
// cause in-process for errors.Is/As, but do not expose it through Error().
type diagnosticError struct {
	message string
	cause error
}

func (e diagnosticError) Error() string { return e.message }
func (e diagnosticError) Unwrap() error { return e.cause }

func safeTransferError(stage string, err error) error {
	message:=stage + ": " + transferDiagnostic(err)
 if phase:=tgservice.FetchPhase(err);phase!=""{message+=" [rpc="+phase+"]"}
 return diagnosticError{message:message,cause:err}
}

// Stop automatic retries only for well-defined source identity or access
// errors. Operators can retry after restoring access; file references and
// unknown RPC/network errors must remain eligible for normal retry.
func requiresOperator(stage string, err error) bool {
 if stage!="download" { return false }
 if errors.Is(err,tgservice.ErrSourceMediaChanged) { return true }
 return tgerr.Is(err,"CHANNEL_PRIVATE","CHAT_FORBIDDEN","USER_BANNED_IN_CHANNEL")
}

func (e *Engine) recordTransferFailure(ctx context.Context, media int64, stage string, err error) error {
	safe := safeTransferError(stage, err)
	// Shutdown/cancellation must not overwrite administrator cancellation.
	// A bounded detached context permits recording a request timeout.
	if !errors.Is(err, context.Canceled) {
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, dbErr := e.Pool.Exec(recordCtx, `WITH updated AS (
			UPDATE media_files SET last_error=$2,updated_at=now(),
			state=CASE WHEN $3='download' AND state='downloading' THEN 'retry_wait' ELSE state END
			WHERE id=$1 AND cancelled_at IS NULL AND state NOT IN ('completed','cleanup_pending','blocked') RETURNING id
		) INSERT INTO transfer_error_history(media_id,stage,diagnostic) SELECT id,$3,$2 FROM updated`,
			media, safe.Error(), stage)
		if dbErr != nil {
			// A failed diagnostic write must not turn a known cooldown into
			// an ordinary failed attempt. The Telegram service owns the
			// persisted account deadline independently of this record.
			var backoff *tgservice.BackoffError
			if errors.As(err, &backoff) {
				return river.JobSnooze(backoff.Wait)
			}
			var cloudBackoff *storage.BackoffError
			if errors.As(err, &cloudBackoff) { return river.JobSnooze(cloudBackoff.Wait) }
			return diagnosticError{message: safe.Error() + "; could not persist diagnostic", cause: err}
		}
	}
	var backoff *tgservice.BackoffError
	if errors.As(err, &backoff) {
		return river.JobSnooze(backoff.Wait)
	}
	var cloudBackoff *storage.BackoffError
	if errors.As(err, &cloudBackoff) { return river.JobSnooze(cloudBackoff.Wait) }
 // The failure is recorded first. Do not set cancelled_at: this is a
 // recoverable operator-action failure, not an administrator cancellation.
 // The existing terminal-job retry path can reactivate this same task.
 if requiresOperator(stage,err) { return river.JobCancel(safe) }
	return safe
}
