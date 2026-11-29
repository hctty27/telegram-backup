package backup

import (
	"context"
	"errors"
	"fmt"
 "io"
	"strings"
	"testing"

	"github.com/gotd/td/tgerr"
 tgservice "github.com/hctty27/telegram-backup/internal/telegram"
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
        {"invalid file", tgerr.New(400, "FILE_ID_INVALID"), "TELEGRAM_MEDIA_INVALID: FILE_ID_INVALID"},
        {"invalid location", tgerr.New(400, "LOCATION_INVALID"), "TELEGRAM_MEDIA_INVALID: LOCATION_INVALID"},
        {"invalid message", tgerr.New(400, "MSG_ID_INVALID"), "TELEGRAM_MEDIA_INVALID: MSG_ID_INVALID"},
        {"invalid message long", tgerr.New(400, "MESSAGE_ID_INVALID"), "TELEGRAM_MEDIA_INVALID: MESSAGE_ID_INVALID"},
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

func TestRequiresOperator(t *testing.T) {
 cases:=[]struct{stage string;err error;want bool}{
  {"download",fmt.Errorf("wrapped: %w",tgservice.ErrSourceMediaChanged),true},
  {"download",errors.Join(tgservice.ErrSourceMediaChanged,io.ErrShortWrite),true},
  {"download",tgerr.New(406,"CHANNEL_PRIVATE"),true},
  {"download",tgerr.New(403,"CHAT_FORBIDDEN"),true},
  {"download",tgerr.New(400,"FILE_REFERENCE_EXPIRED"),false},
  {"download",tgerr.New(400,"FILE_REFERENCE_INVALID"),false},
  {"download",tgerr.New(420,"FLOOD_WAIT_60"),false},
  {"download",tgerr.New(401,"SESSION_REVOKED"),false},
  {"download",tgerr.New(400,"MSG_ID_INVALID"),false},
  {"download",context.DeadlineExceeded,false},
  {"download",errors.New("media missing or changed since discovery"),false},
  {"upload",tgservice.ErrSourceMediaChanged,false},
 }
 for _,tc:=range cases{if got:=requiresOperator(tc.stage,tc.err);got!=tc.want{t.Errorf("%s %v: got %v want %v",tc.stage,tc.err,got,tc.want)}}
}
