package telegram

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/gotd/td/tgerr"
)

func TestSharedNetworkFailure(t *testing.T) {
	cases := []struct {
		name string
		err error
		want bool
	}{
		{"success", nil, false},
		{"cancelled", context.Canceled, false},
		{"generic deadline", context.DeadlineExceeded, false},
		{"media missing", errors.New("media missing or changed since discovery"), false},
		{"disk full", &os.PathError{Op:"write", Path:"file", Err:syscall.ENOSPC}, false},
		{"connection reset", fmt.Errorf("wrapped: %w", &net.OpError{Op:"read",Net:"tcp",Err:syscall.ECONNRESET}), true},
		{"connection refused", &net.OpError{Op:"dial",Net:"tcp",Err:syscall.ECONNREFUSED}, true},
		{"DNS", &net.OpError{Op:"dial",Net:"tcp",Err:&net.DNSError{Err:"lookup failed"}}, true},
		{"network timeout", &net.OpError{Op:"read",Net:"tcp",Err:context.DeadlineExceeded}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name,func(t *testing.T){
			if got := sharedNetworkFailure(tc.err); got != tc.want {
				t.Fatalf("sharedNetworkFailure=%v want %v",got,tc.want)
			}
		})
	}
}

func TestAuthorizationLost(t *testing.T) {
	for _,name:=range []string{"AUTH_KEY_UNREGISTERED","AUTH_KEY_INVALID","AUTH_KEY_DUPLICATED","SESSION_REVOKED","SESSION_EXPIRED","USER_DEACTIVATED"} {
		if !authorizationLost(fmt.Errorf("wrapped: %w",tgerr.New(401,name))){t.Fatalf("not classified: %s",name)}
	}
	for _,err:=range []error{nil,context.Canceled,tgerr.New(400,"FILE_REFERENCE_EXPIRED"),tgerr.New(403,"CHANNEL_PRIVATE"),tgerr.New(420,"FLOOD_WAIT_60"),tgerr.New(400,"SESSION_PASSWORD_NEEDED")} {
		if authorizationLost(err){t.Fatalf("incorrect account-wide authorization gate: %v",err)}
	}
	if !authorizationLost(errAuthorizationRequired){t.Fatal("unauthorized account not classified")}
	if e:=authBackoff();!e.Auth||e.Network||e.Wait<=0{t.Fatal("invalid auth backoff")}
}
