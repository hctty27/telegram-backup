package api

import (
 "context"
 "crypto/rand"
 "crypto/sha256"
 "crypto/subtle"
 "encoding/base64"
 "errors"
 "net/http"
 "os"
 "strconv"
 "strings"
 "sync"
 "time"

 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgxpool"
)

const adminCookie = "tgb_admin_session"
const csrfHeader = "X-TGB-Request"

type adminAuth struct {
 pool *pgxpool.Pool
 adminHash [32]byte
 ttl time.Duration
 secure bool
 mu sync.Mutex
 window time.Time
 failures int
}

func newAdminAuth(pool *pgxpool.Pool, token string) (*adminAuth,error) {
 days:=30
 if v:=os.Getenv("TGB_ADMIN_SESSION_DAYS");v!="" {
  n,err:=strconv.Atoi(v);if err!=nil||n<1||n>90{return nil,errors.New("invalid TGB_ADMIN_SESSION_DAYS")};days=n
 }
 secure:=true
 if v:=os.Getenv("TGB_ADMIN_COOKIE_SECURE");v!="" {
  if v!="true"&&v!="false"{return nil,errors.New("invalid TGB_ADMIN_COOKIE_SECURE")};secure=v=="true"
 }
 return &adminAuth{pool:pool,adminHash:sha256.Sum256([]byte(token)),ttl:time.Duration(days)*24*time.Hour,secure:secure},nil
}

func (a *adminAuth) bearer(r *http.Request) bool {
 h:=r.Header.Get("Authorization")
 got:=sha256.Sum256([]byte(strings.TrimPrefix(h,"Bearer ")))
 return strings.HasPrefix(h,"Bearer ")&&subtle.ConstantTimeCompare(got[:],a.adminHash[:])==1
}

// Non-simple custom header, no CORS grants, SameSite=Strict and Fetch Metadata
// protect browser mutations. Explicit bearer clients remain independent of cookies.
func browserMutation(r *http.Request) bool {
 site:=r.Header.Get("Sec-Fetch-Site")
 return r.Header.Get(csrfHeader)=="1"&&site!="cross-site"&&site!="same-site"
}
func sessionDigest(r *http.Request) ([32]byte,bool) {
 c,err:=r.Cookie(adminCookie);if err!=nil{return [32]byte{},false}
 raw,err:=base64.RawURLEncoding.DecodeString(c.Value)
 if err!=nil||len(raw)!=32{return [32]byte{},false}
 return sha256.Sum256(raw),true
}
func (a *adminAuth) setCookie(w http.ResponseWriter,value string,maxAge int,expires time.Time) {
 http.SetCookie(w,&http.Cookie{Name:adminCookie,Value:value,Path:"/api",HttpOnly:true,Secure:a.secure,SameSite:http.SameSiteStrictMode,MaxAge:maxAge,Expires:expires})
}
func (a *adminAuth) clearCookie(w http.ResponseWriter) {
 a.setCookie(w,"",-1,time.Unix(1,0))
}
func (a *adminAuth) require(next http.Handler) http.Handler {
 return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  w.Header().Set("Cache-Control","no-store")
  if r.Header.Get("Authorization")!="" {
   if !a.bearer(r){http.Error(w,"unauthorized",401);return}
   next.ServeHTTP(w,r);return
  }
  digest,ok:=sessionDigest(r)
  if !ok{http.Error(w,"unauthorized",401);return}
  if r.Method!="GET"&&r.Method!="HEAD"&&!browserMutation(r){http.Error(w,"forbidden",403);return}
  ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second)
  var valid bool
  err:=a.pool.QueryRow(ctx,"SELECT true FROM admin_sessions WHERE session_hash=$1 AND admin_hash=$2 AND expires_at>now()",digest[:],a.adminHash[:]).Scan(&valid)
  cancel()
  if errors.Is(err,pgx.ErrNoRows){a.clearCookie(w);http.Error(w,"unauthorized",401);return}
  if err!=nil{http.Error(w,"session store unavailable",503);return}
  next.ServeHTTP(w,r)
 })
}

// Bound login attempts globally without trusting proxy-supplied IP headers.
// One self-hosted instance shares this limit across browsers.
func (a *adminAuth) allowLogin(w http.ResponseWriter) bool {
 a.mu.Lock()
 defer a.mu.Unlock()
 now:=time.Now()
 if now.Sub(a.window)>=time.Minute{a.window=now;a.failures=0}
 if a.failures>=10{w.Header().Set("Retry-After","60");http.Error(w,"too many login attempts",429);return false}
 a.failures++
 return true
}
func (a *adminAuth) login(w http.ResponseWriter,r *http.Request) {
 w.Header().Set("Cache-Control","no-store")
 if !browserMutation(r){http.Error(w,"forbidden",403);return}
 if !a.allowLogin(w){return}
 if !a.bearer(r){http.Error(w,"unauthorized",401);return}
 var raw [32]byte
 if _,err:=rand.Read(raw[:]);err!=nil{http.Error(w,"session generation failed",500);return}
 digest:=sha256.Sum256(raw[:])
 expiry:=time.Now().UTC().Add(a.ttl)
 ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
 tx,err:=a.pool.Begin(ctx);if err!=nil{http.Error(w,"session store unavailable",503);return}
 defer tx.Rollback(ctx)
 if _,err=tx.Exec(ctx,"DELETE FROM admin_sessions WHERE expires_at<=now() OR admin_hash<>$1",a.adminHash[:]);err!=nil{http.Error(w,"session store unavailable",503);return}
 if previous,ok:=sessionDigest(r);ok{
  if _,err=tx.Exec(ctx,"DELETE FROM admin_sessions WHERE session_hash=$1 AND admin_hash=$2",previous[:],a.adminHash[:]);err!=nil{http.Error(w,"session store unavailable",503);return}
 }
 if _,err=tx.Exec(ctx,"INSERT INTO admin_sessions(session_hash,admin_hash,expires_at) VALUES($1,$2,$3)",digest[:],a.adminHash[:],expiry);err!=nil{http.Error(w,"session store unavailable",503);return}
 if err=tx.Commit(ctx);err!=nil{http.Error(w,"session store unavailable",503);return}
 a.setCookie(w,base64.RawURLEncoding.EncodeToString(raw[:]),int(a.ttl/time.Second),expiry)
 w.WriteHeader(http.StatusNoContent)
}
func (a *adminAuth) logout(w http.ResponseWriter,r *http.Request) {
 w.Header().Set("Cache-Control","no-store")
 if !browserMutation(r){http.Error(w,"forbidden",403);return}
 if digest,ok:=sessionDigest(r);ok{
  ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
  if _,err:=a.pool.Exec(ctx,"DELETE FROM admin_sessions WHERE session_hash=$1 AND admin_hash=$2",digest[:],a.adminHash[:]);err!=nil{http.Error(w,"session store unavailable",503);return}
 }
 a.clearCookie(w);w.WriteHeader(http.StatusNoContent)
}
