package api

import (
 "encoding/base64"
 "net/http"
 "net/http/httptest"
 "testing"
 "time"
)

func TestAdminCookieAndCSRF(t *testing.T) {
 t.Setenv("TGB_ADMIN_COOKIE_SECURE","true")
 t.Setenv("TGB_ADMIN_SESSION_DAYS","30")
 a,err:=newAdminAuth(nil,"test-token-at-least-thirty-two-characters")
 if err!=nil{t.Fatal(err)}
 w:=httptest.NewRecorder()
 value:=base64.RawURLEncoding.EncodeToString(make([]byte,32))
 a.setCookie(w,value,2592000,time.Now().Add(a.ttl))
 cookies:=w.Result().Cookies()
 if len(cookies)!=1{t.Fatal(cookies)}
 c:=cookies[0]
 if !c.HttpOnly||!c.Secure||c.SameSite!=http.SameSiteStrictMode||c.Path!="/api"||c.MaxAge!=2592000{t.Fatalf("unsafe cookie: %v",c)}
 r:=httptest.NewRequest("POST","/api/auth/login",nil)
 r.AddCookie(c)
 if _,ok:=sessionDigest(r);!ok{t.Fatal("invalid digest")}
 if browserMutation(r){t.Fatal("missing CSRF header accepted")}
 r.Header.Set(csrfHeader,"1")
 r.Header.Set("Sec-Fetch-Site","cross-site")
 if browserMutation(r){t.Fatal("cross-site accepted")}
 r.Header.Set("Sec-Fetch-Site","same-origin")
 if !browserMutation(r){t.Fatal("same-origin rejected")}
 for i:=0;i<11;i++{w=httptest.NewRecorder();allowed:=a.allowLogin(w);if i<10&&!allowed{t.Fatal("early rate limit")};if i==10&&(allowed||w.Code!=429){t.Fatal("missing login rate limit")}}
}
