package telegram

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"testing"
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
