package api
import (
 "context"
 "encoding/json"
 "github.com/hctty27/telegram-backup/internal/buildinfo"
 "net/http"
 "net/http/httptest"
 "os"
 "strings"
 "testing"
 "testing/fstest"
 "github.com/jackc/pgx/v5/pgxpool"
)
func TestDashboardAuthentication(t *testing.T){
 // A pool is lazy; rejected requests must not attempt network I/O.
 pool,err:=pgxpool.New(context.Background(),"postgres://unused:unused@127.0.0.1:1/unused")
 if err!=nil{t.Fatal(err)};defer pool.Close()
 assets:=fstest.MapFS{"index.html":&fstest.MapFile{Data:[]byte("test dashboard")}}
 for _,token:=range []string{"","1234567"}{
  if _,err:=NewDashboardRouter(pool,token,assets);err==nil{t.Fatal("accepted short token")}
 }
 for _,token:=range []string{"12345678","123456789012","test-token-at-least-thirty-two-characters"}{
  if _,err:=NewDashboardRouter(pool,token,assets);err!=nil{t.Fatalf("rejected token length %d: %v",len(token),err)}
 }
 r,err:=NewDashboardRouter(pool,"12345678",assets)
 if err!=nil{t.Fatal(err)}
 for _,url:=range []string{"/api/version","/api/overview","/api/accounts","/api/chats","/api/tasks","/api/tasks/1/source","/api/archive","/api/storage"}{
  req:=httptest.NewRequest(http.MethodGet,url,nil)
  w:=httptest.NewRecorder();r.ServeHTTP(w,req)
  if w.Code!=http.StatusUnauthorized{t.Fatalf("%s: %d",url,w.Code)}
 }
 w:=httptest.NewRecorder();r.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/health",nil))
 if w.Code!=http.StatusOK{t.Fatal(w.Code)}
}

func TestVersionAuthentication(t *testing.T){
 pool,err:=pgxpool.New(context.Background(),"postgres://unused:unused@127.0.0.1:1/unused")
 if err!=nil{t.Fatal(err)};defer pool.Close()
 const token="12345678"
 r,err:=NewDashboardRouter(pool,token,fstest.MapFS{"index.html":&fstest.MapFile{Data:[]byte("dashboard")}})
 if err!=nil{t.Fatal(err)}
 req:=httptest.NewRequest(http.MethodGet,"/api/version",nil);req.Header.Set("Authorization","Bearer "+token)
 w:=httptest.NewRecorder();r.ServeHTTP(w,req)
 var info buildinfo.Info
 if w.Code!=http.StatusOK||json.Unmarshal(w.Body.Bytes(),&info)!=nil||info!=buildinfo.Current(){t.Fatalf("unexpected version: %d %s",w.Code,w.Body.String())}
 if w.Header().Get("Cache-Control")!="no-store"{t.Fatal("version must not be cached")}
}

func TestMediaPageBounds(t *testing.T){
 for _,tc:=range []struct{limit,offset string;wantLimit,wantOffset int64;valid bool}{
  {"","",25,0,true},{"50","100",50,100,true},{"100","500",100,500,true},
  {"0","",0,0,false},{"101","",0,0,false},{"25","-1",0,0,false},{"abc","0",0,0,false},
 }{
  limit,offset,err:=mediaPageBounds(tc.limit,tc.offset)
  if (err==nil)!=tc.valid||tc.valid&&(limit!=tc.wantLimit||offset!=tc.wantOffset){t.Fatalf("pagination %+v: %d %d %v",tc,limit,offset,err)}
 }
}

func TestMediaPaginationDatabase(t *testing.T){
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 pool,err:=pgxpool.New(context.Background(),url);if err!=nil{t.Fatal(err)};defer pool.Close()
 handler:=mediaPageQuery(pool,`SELECT f.id::text, 'file-'||f.id AS filename,'example group' AS chat_title,
 CASE WHEN f.id%2=0 THEN 'completed' ELSE 'failed' END AS state FROM generate_series(1,125) AS f(id)`)
 // Exercise the shared record query independently of media column names.
 groups:=recordPageQuery(pool,`SELECT id::text,'group-'||id AS title,id%2=0 AS enabled FROM generate_series(1,125) AS g(id)`,"title","enabled::text")
 w:=httptest.NewRecorder();groups.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/chats?limit=25&search=group-1&state=true",nil))
 var result struct{Rows []struct{ID string `json:"id"`};Total int}
 if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&result)!=nil||result.Total!=18||len(result.Rows)!=18||result.Rows[0].ID!="124"{t.Fatalf("group filtering: %d %s",w.Code,w.Body.String())}
 w=httptest.NewRecorder();groups.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/chats?limit=25&offset=100",nil))
 if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&result)!=nil||result.Total!=125||len(result.Rows)!=25||result.Rows[0].ID!="25"{t.Fatalf("group pagination: %d %s",w.Code,w.Body.String())}
 w=httptest.NewRecorder();groups.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/chats",nil))
 var legacy []struct{ID string `json:"id"`}
 if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&legacy)!=nil||len(legacy)!=100||legacy[0].ID!="125"{t.Fatalf("legacy group response: %d %s",w.Code,w.Body.String())}
 type row struct{ID string `json:"id"`}
 for _,tc:=range []struct{query,first string;total,n int}{
  {"limit=25&offset=100","25",125,25},
  {"limit=25&search=file-1&state=failed","125",19,19},
  {"limit=25&search=example%20group&state=completed","124",62,25},
  {"limit=25&offset=200","",125,0},
 }{
  w:=httptest.NewRecorder();handler.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/api/tasks?"+tc.query,nil))
  var result struct{Rows []row `json:"rows"`;Total int `json:"total"`}
  if w.Code!=200||json.Unmarshal(w.Body.Bytes(),&result)!=nil{t.Fatalf("query %s: %d %s",tc.query,w.Code,w.Body.String())}
  if result.Total!=tc.total||len(result.Rows)!=tc.n||(tc.n>0&&result.Rows[0].ID!=tc.first){t.Fatalf("query %s: %+v",tc.query,result)}
 }
}


func TestApplicationStaticRoutes(t *testing.T) {
 pool,err:=pgxpool.New(context.Background(),"postgres://unused:unused@127.0.0.1:1/unused")
 if err!=nil{t.Fatal(err)}
 defer pool.Close()

 admin:=fstest.MapFS{
  "index.html":&fstest.MapFile{Data:[]byte("<html>admin shell</html>")},
  "assets/app.js":&fstest.MapFile{Data:[]byte("console.log('admin bundle')")},
 }
 site:=fstest.MapFS{
  "index.html":&fstest.MapFile{Data:[]byte("<html>public homepage</html>")},
  "privacy.html":&fstest.MapFile{Data:[]byte("<html>privacy policy</html>")},
  "robots.txt":&fstest.MapFile{Data:[]byte("User-agent: *\nAllow: /\nDisallow: /admin\nDisallow: /api/\n")},
 }
 handler,err:=NewApplicationRouter(pool,"12345678",admin,site)
 if err!=nil{t.Fatal(err)}

 cases:=[]struct{
  path string
  status int
  body string
  header string
  headerValue string
 }{
  {"/",http.StatusOK,"public homepage","Content-Security-Policy","default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"},
  {"/privacy",http.StatusOK,"privacy policy","Content-Type","text/html; charset=utf-8"},
  {"/privacy/",http.StatusOK,"privacy policy","Content-Type","text/html; charset=utf-8"},
  {"/robots.txt",http.StatusOK,"Disallow: /admin","Cache-Control","public, max-age=3600"},
  {"/admin/",http.StatusOK,"admin shell","Cache-Control","no-store"},
  {"/admin/overview",http.StatusOK,"admin shell","Cache-Control","no-store"},
  {"/admin/assets/app.js",http.StatusOK,"admin bundle","Cache-Control","public, max-age=31536000, immutable"},
  {"/admin/assets/missing.js",http.StatusNotFound,"404","X-Content-Type-Options","nosniff"},
  {"/unknown-page",http.StatusNotFound,"404","",""},
  {"/api/overview",http.StatusUnauthorized,"","",""},
 }
 for _,tc:=range cases{
  t.Run(tc.path,func(t *testing.T){
   w:=httptest.NewRecorder()
   handler.ServeHTTP(w,httptest.NewRequest(http.MethodGet,tc.path,nil))
   if w.Code!=tc.status{t.Fatalf("status=%d want=%d body=%s",w.Code,tc.status,w.Body.String())}
   if tc.body!=""&&!strings.Contains(w.Body.String(),tc.body){t.Fatalf("body %q does not contain %q",w.Body.String(),tc.body)}
   if tc.header!=""&&w.Header().Get(tc.header)!=tc.headerValue{t.Fatalf("%s=%q want %q",tc.header,w.Header().Get(tc.header),tc.headerValue)}
  })
 }

 w:=httptest.NewRecorder()
 handler.ServeHTTP(w,httptest.NewRequest(http.MethodGet,"/admin",nil))
 if w.Code!=http.StatusPermanentRedirect||w.Header().Get("Location")!="/admin/"{t.Fatalf("admin redirect: %d %q",w.Code,w.Header().Get("Location"))}

 w=httptest.NewRecorder()
 handler.ServeHTTP(w,httptest.NewRequest(http.MethodHead,"/privacy",nil))
 if w.Code!=http.StatusOK||w.Body.Len()!=0{t.Fatalf("privacy HEAD: %d body=%q",w.Code,w.Body.String())}
}
