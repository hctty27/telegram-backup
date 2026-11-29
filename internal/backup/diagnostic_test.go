package backup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gotd/td/tgerr"
)

func TestTransferDiagnostic(t *testing.T) {
	cases := []struct {
		name string
		err error
		want string
	}{
		{"deadline", fmt.Errorf("secret token: %w", context.DeadlineExceeded), "TIMEOUT:"},
		{"flood", fmt.Errorf("private url: %w", tgerr.New(420, "FLOOD_WAIT_3600")), "TELEGRAM_RATE_LIMIT:"},
		{"auth", tgerr.New(401, "SESSION_REVOKED"), "TELEGRAM_AUTH:"},
		{"reference", tgerr.New(400, "FILE_REFERENCE_EXPIRED"), "TELEGRAM_FILE_REFERENCE:"},
		{"source", fmt.Errorf("secret: %w", errors.New("media missing or changed since discovery")), "SOURCE_MEDIA_CHANGED:"},
		{"unknown", errors.New("https://private.example/?access_token=secret"), "UNKNOWN:"},
		{"unknown rpc", tgerr.New(400, "SECRET_TOKEN"), "TELEGRAM_RPC:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := safeTransferError("download", tc.err)
			if !strings.HasPrefix(got.Error(), "download: "+tc.want) {
				t.Fatalf("unexpected diagnostic %q", got.Error())
			}
			for _, secret := range []string{"secret", "private.example", "access_token", "SECRET_TOKEN"} {
				if strings.Contains(got.Error(), secret) {
					t.Fatal("sensitive error detail exposed")
				}
			}
			if !errors.Is(got, tc.err) {
				t.Fatal("underlying error chain lost")
			}
		})
	}
}
