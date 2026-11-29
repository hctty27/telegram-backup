package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestProviderDiagnostics(t *testing.T) {
	cases := []struct{ message string; code FaultCode }{
		{"googleapi: Error 403: Rate Limit Exceeded, rateLimitExceeded", RateLimited},
		{"googleapi: Error 429: Too Many Requests", RateLimited},
		{"googleapi: Error 401: Unauthorized", Authorization},
		{"oauth2: cannot fetch token: invalid_grant", Authorization},
		{"googleapi: Error 403: Storage quota exceeded, storageQuotaExceeded", QuotaExceeded},
		{"googleapi: Error 403: Forbidden", ""},
		{"googleapi: Error 503: Backend unavailable", NetworkFailure},
		{"dial tcp 192.0.2.1:443: i/o timeout", NetworkFailure},
		{"TLS handshake timeout", NetworkFailure},
		{"file name contains timeout", ""},
		{"unrelated path rateLimitExceeded", ""},
	}
	for _, tc := range cases {
		if got := classifyProviderMessage(tc.message); got != tc.code {
			t.Errorf("classification: got %q want %q", got, tc.code)
		}
	}
	if cooldownFor(RateLimited) != time.Minute || cooldownFor(NetworkFailure) != time.Minute || cooldownFor(Authorization) != 15*time.Minute || cooldownFor(QuotaExceeded) != 15*time.Minute || cooldownFor("") != 0 {
		t.Fatal("unexpected cooldown policy")
	}
}

func TestProviderLogSafety(t *testing.T) {
	w := &statsWriter{}
	_, _ = w.Write([]byte(`{"level":"error","msg":"googleapi: Error 429: Too Many Requests, secret-token-123"}`))
	err := w.failure(context.Background(), "cloud upload failed")
	var provider *ProviderError
	if !errors.As(err, &provider) || provider.Code != RateLimited || strings.Contains(err.Error(), "secret-token-123") {
		t.Fatalf("unexpected safe error: %v", err)
	}
	w = &statsWriter{}
	_, _ = w.Write([]byte(strings.Repeat("x", 70<<10) + "\n"))
	_, _ = w.Write([]byte("{\"level\":\"error\",\"msg\":\"oauth2: invalid_grant\"}\n"))
	if err := w.failure(context.Background(), "upload failed"); !errors.As(err, &provider) || provider.Code != Authorization {
		t.Fatalf("expected authorization classification: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(w.failure(ctx, "upload failed"), context.Canceled) {
		t.Fatal("cancellation must take precedence")
	}
}

func TestNetworkFailureThreshold(t *testing.T) {
	count := 0
	for i := 1; i <= 3; i++ {
		count = networkFailureCount(count, false)
		if count != i { t.Fatalf("failure %d: count=%d", i, count) }
	}
	if networkFailureCount(count, false) != 3 { t.Fatal("counter must saturate") }
	if networkFailureCount(0, true) != 3 { t.Fatal("failed recovery probe must reopen immediately") }
}

func TestRecoveryDelayBounds(t *testing.T) {
 for _,code:=range []FaultCode{RateLimited,NetworkFailure}{
  for level:=0;level<=7;level++{
   base:=min(15*time.Minute,time.Minute*time.Duration(1<<min(5,level)))
   upper:=min(15*time.Minute,base+base/10)
   for i:=0;i<50;i++{
    got:=recoveryDelay(code,level)
    if got<base||got>upper{t.Fatalf("%s level %d: %s outside [%s,%s]",code,level,got,base,upper)}
   }
  }
 }
 for _,code:=range []FaultCode{Authorization,QuotaExceeded}{
  if got:=recoveryDelay(code,5);got!=15*time.Minute{t.Fatalf("%s: %s",code,got)}
 }
 if got:=recoveryDelay("",3);got!=0{t.Fatalf("unexpected unknown fault delay: %s",got)}
}
