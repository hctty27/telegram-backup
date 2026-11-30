package storage

import (
 "bytes"
 "context"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "net/http"
 "os"
 "path/filepath"
 "strings"
 "sync"
 "testing"
 "time"

 "github.com/hctty27/telegram-backup/internal/monitor"
)

type driveRoundTripper func(*http.Request)(*http.Response,error)
func(f driveRoundTripper)RoundTrip(r *http.Request)(*http.Response,error){return f(r)}
func driveResponse(status int,header http.Header,body string)*http.Response{
 if header==nil{header=make(http.Header)}
 return &http.Response{StatusCode:status,Header:header,Body:io.NopCloser(strings.NewReader(body))}
}
func TestDriveParallelTransferHTTP(t *testing.T){
 ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
 entered:=make(chan string,2)
 release:=make(chan struct{})
 var mu sync.Mutex
 var ranges []string
 transport:=driveRoundTripper(func(r *http.Request)(*http.Response,error){
  if r.Header.Get("Authorization")!="Bearer access"{return nil,errors.New("missing token")}
  if r.Method=="POST"{
   var v struct{ID string}
   if err:=json.NewDecoder(r.Body).Decode(&v);err!=nil{return nil,err}
   return driveResponse(200,http.Header{"Location":{"https://www.googleapis.com/upload/drive/v3/files?upload_id="+v.ID}},""),nil
  }
  id:=r.URL.Query().Get("upload_id")
  if r.Method!="PUT"||id==""{return nil,errors.New("unexpected request")}
  mu.Lock();ranges=append(ranges,r.Header.Get("Content-Range"));mu.Unlock()
  if _,err:=io.Copy(io.Discard,r.Body);err!=nil{return nil,err}
  entered<-id
  select{case <-release:case <-r.Context().Done():return nil,r.Context().Err()}
  return driveResponse(200,nil,fmt.Sprintf("{\"id\":%q}",id)),nil
 })
 root:=t.TempDir()
 var ps []preparedUpload
 for i:=0;i<2;i++{
  file:=filepath.Join(root,fmt.Sprintf("%d.bin",i))
  if err:=os.WriteFile(file,[]byte("abc"),0600);err!=nil{t.Fatal(err)}
  p,err:=prepareUpload(ctx,file,"drive",filepath.Base(file));if err!=nil{t.Fatal(err)}
  ps=append(ps,p)
 }
 done:=make(chan error,2)
 for i,p:=range ps{
  go func(i int,p preparedUpload){
   d:=newDriveHTTP(func(context.Context)(string,error){return "access",nil},nil)
   d.client.Transport=transport
   id:=fmt.Sprintf("file-%d",i)
   obj,err:=d.upload(ctx,id,"parent",filepath.Base(p.key),p)
   if err==nil&&obj.ID!=id{err=errors.New("unexpected object")}
   done<-err
  }(i,p)
 }
 seen:=map[string]bool{}
 for i:=0;i<2;i++{select{case id:=<-entered:seen[id]=true;case <-ctx.Done():t.Fatal("two file uploads did not overlap")}}
 close(release)
 if len(seen)!=2{t.Fatal("expected two independently active uploads")}
 for i:=0;i<2;i++{select{case err:=<-done:if err!=nil{t.Fatal(err)};case <-ctx.Done():t.Fatal(ctx.Err())}}
 for _,v:=range ranges{if v!="bytes 0-2/3"{t.Fatalf("unexpected range %q",v)}}
}
func TestDriveChunkAcknowledgementAndEndpoint(t *testing.T){
 for _,c:=range []struct{raw string;offset,end,want int64;ok bool}{
  {"bytes=0-8388607",0,8388608,8388608,true},
  {"bytes=0-1",0,3,2,true},
  {"bytes=0-0",1,3,0,false},
  {"bytes=0-3",0,3,0,false},
  {"",0,3,0,false},
 }{
  n,err:=parseDriveRange(c.raw,c.offset,c.end)
  if (err==nil)!=c.ok||(c.ok&&n!=c.want){t.Fatalf("%+v: %d %v",c,n,err)}
 }
 for _,u:=range []string{"http://www.googleapis.com/upload/drive/v3/files?upload_id=x","https://www.googleapis.com.evil.test/upload/drive/v3/files?upload_id=x","https://www.googleapis.com/other?upload_id=x","https://user@www.googleapis.com/upload/drive/v3/files?upload_id=x","https://www.googleapis.com/upload/drive/v3/files"}{
  if safeDriveURL(u,true){t.Fatalf("unsafe session accepted")}
 }
 if !safeDriveURL("https://www.googleapis.com/upload/drive/v3/files?upload_id=private",true)||validDriveID(".."){t.Fatal("invalid endpoint or id validation")}
}
func TestDrivePartialAcknowledgement(t *testing.T){
 ctx:=context.Background()
 file:=filepath.Join(t.TempDir(),"media.bin")
 data:=bytes.Repeat([]byte("a"),int(driveChunkSize)+1)
 if err:=os.WriteFile(file,data,0600);err!=nil{t.Fatal(err)}
 p,err:=prepareUpload(ctx,file,"drive","media.bin");if err!=nil{t.Fatal(err)}
 var calls int
 d:=newDriveHTTP(func(context.Context)(string,error){return "access",nil},nil)
 d.client.Transport=driveRoundTripper(func(r *http.Request)(*http.Response,error){
  if r.Method=="POST"{return driveResponse(200,http.Header{"Location":{"https://www.googleapis.com/upload/drive/v3/files?upload_id=private"}},""),nil}
  calls++
  body,err:=io.ReadAll(r.Body);if err!=nil{return nil,err}
  if calls==1{
   if len(body)!=int(driveChunkSize)||r.Header.Get("Content-Range")!=fmt.Sprintf("bytes 0-%d/%d",driveChunkSize-1,len(data)){return nil,errors.New("bad first chunk")}
   return driveResponse(308,http.Header{"Range":{fmt.Sprintf("bytes=0-%d",driveChunkSize-1)}},""),nil
  }
  if len(body)!=1||r.Header.Get("Content-Range")!=fmt.Sprintf("bytes %d-%d/%d",driveChunkSize,driveChunkSize,len(data)){return nil,errors.New("bad last chunk")}
  return driveResponse(200,nil,"{\"id\":\"file-id\"}"),nil
 })
 if obj,err:=d.upload(ctx,"file-id","parent","media.bin",p);err!=nil||obj.ID!="file-id"||calls!=2{t.Fatalf("upload: %+v %v calls=%d",obj,err,calls)}
}
func TestDrivePathGateIndependentAndConflict(t *testing.T){
 var g drivePathGate
 first,err:=g.lock(context.Background(),"drive","dir/a");if err!=nil{t.Fatal(err)}
 defer first()
 second,err:=g.lock(context.Background(),"drive","dir/b");if err!=nil{t.Fatal(err)}
 defer second()
 for _,key:=range []string{"dir/a","dir","dir/a/child"}{
  ctx,cancel:=context.WithTimeout(context.Background(),20*time.Millisecond)
  release,err:=g.lock(ctx,"drive",key);cancel()
  if err==nil{release();t.Fatalf("conflicting path acquired: %s",key)}
 }
 first();second()
 if len(g.active)!=0{t.Fatal("path locks not removed")}
}
func TestDriveTokenRefreshAndFaultClassification(t *testing.T){
 cfg:=testDrive();raw,err:=driveINI(cfg);if err!=nil{t.Fatal(err)}
 c,err:=parseDriveCredentials(cfg.Name,raw);if err!=nil{t.Fatal(err)}
 now:=time.Now()
 client:=&http.Client{Transport:driveRoundTripper(func(r *http.Request)(*http.Response,error){
  if r.URL.String()!="https://oauth2.googleapis.com/token"||r.Method!="POST"{return nil,errors.New("unexpected token request")}
  if err:=r.ParseForm();err!=nil{return nil,err}
  if r.Form.Get("refresh_token")!="test-refresh"||r.Form.Get("grant_type")!="refresh_token"{return nil,errors.New("unexpected refresh form")}
  return driveResponse(200,nil,"{\"access_token\":\"new-access\",\"refresh_token\":\"new-refresh\",\"token_type\":\"Bearer\",\"expires_in\":3600}"),nil
 })}
 refreshed,err:=refreshDriveToken(context.Background(),client,c,now);if err!=nil{t.Fatal(err)}
 if refreshed.token.Access!="new-access"||refreshed.token.Refresh!="new-refresh"||!refreshed.fresh(now){t.Fatal("refresh not retained")}
 encoded,err:=refreshed.encode();if err!=nil{t.Fatal(err)}
 round,err:=parseDriveCredentials(cfg.Name,encoded);if err!=nil||round.token.Refresh!="new-refresh"{t.Fatal("refresh token lost on writeback")}
 for _,v:=range []struct{status int;body string;code FaultCode}{
  {429,"secret",RateLimited},{401,"secret",Authorization},{503,"secret",NetworkFailure},{403,"{\"error\":{\"errors\":[{\"reason\":\"storageQuotaExceeded\"}]}}",QuotaExceeded},
 }{
  err:=driveHTTPFault(v.status,[]byte(v.body));var provider *ProviderError
  if !errors.As(err,&provider)||provider.Code!=v.code||strings.Contains(err.Error(),"secret"){t.Fatalf("unexpected provider result: %v",err)}
 }
}
func TestDriveVerificationRejectsDifferentObject(t *testing.T){
 p:=preparedUpload{bytes:3,sha256:"sha",md5:"md5"}
 f:=driveObject{ID:"file-id",Name:"a",Size:"3",SHA256:"sha",Parents:[]string{"parent"}}
 if _,err:=verifyDriveObject(f,"parent","a",p);err!=nil{t.Fatal(err)}
 for _,change:=range []func(*driveObject){func(v *driveObject){v.SHA256="wrong"},func(v *driveObject){v.Size="4"},func(v *driveObject){v.Parents=[]string{"other"}},func(v *driveObject){v.Trashed=true}}{
  v:=f;change(&v);if _,err:=verifyDriveObject(v,"parent","a",p);err==nil{t.Fatal("invalid remote verified")}
 }
}

func TestNativeDriveLegacyTokenCompatibility(t *testing.T){
 cfg:=testDrive()
 cfg.Token = "{\"access_token\":\"legacy-access\",\"refresh_token\":\"legacy-refresh\",\"expiry\":\"2026-12-01T00:00:00Z\"}"
 raw,err:=driveINI(cfg);if err!=nil{t.Fatal(err)}
 c,err:=parseDriveCredentials(cfg.Name,raw)
 if err!=nil||c.token.Type!="Bearer"||c.token.Access!="legacy-access"||c.config.RootFolderID!=cfg.RootFolderID{t.Fatalf("legacy credentials incompatible: %v",err)}
 cfg.Token = "{\"access_token\":\"a\",\"refresh_token\":\"r\",\"token_type\":\"unsupported\"}"
 raw,err=driveINI(cfg);if err!=nil{t.Fatal(err)}
 if _,err=parseDriveCredentials(cfg.Name,raw);err==nil{t.Fatal("invalid token type accepted")}
}

type memoryDriveSession struct{uri string; saves int; err error}
func(s *memoryDriveSession)load(context.Context)(string,error){return s.uri,nil}
func(s *memoryDriveSession)save(_ context.Context,uri string)error{if s.err!=nil{return s.err};s.uri=uri;s.saves++;return nil}

func TestDriveResumeQueriesCommittedRange(t *testing.T){
 ctx:=context.Background()
 file:=filepath.Join(t.TempDir(),"media.bin")
 if err:=os.WriteFile(file,[]byte("abcdef"),0600);err!=nil{t.Fatal(err)}
 p,err:=prepareUpload(ctx,file,"drive","media.bin");if err!=nil{t.Fatal(err)}
 store:=&memoryDriveSession{uri:"https://www.googleapis.com/upload/drive/v3/files?upload_id=prior"}
 calls:=0
 d:=newDriveHTTP(func(context.Context)(string,error){return "access",nil},nil)
 d.client.Transport=driveRoundTripper(func(r *http.Request)(*http.Response,error){
  calls++
  if r.Method!="PUT"||r.URL.Query().Get("upload_id")!="prior"{return nil,errors.New("created new upload instead of resuming")}
  if calls==1{
   if r.ContentLength!=0||r.Header.Get("Content-Range")!="bytes */6"{return nil,errors.New("incorrect status probe")}
   return driveResponse(308,http.Header{"Range":{"bytes=0-2"}},""),nil
  }
  data,err:=io.ReadAll(r.Body);if err!=nil{return nil,err}
  if string(data)!="def"||r.Header.Get("Content-Range")!="bytes 3-5/6"{return nil,errors.New("incorrect resume offset")}
  return driveResponse(200,nil,"{\"id\":\"file-id\"}"),nil
 })
 if f,err:=d.uploadResumable(ctx,"file-id","parent","media.bin",p,store);err!=nil||f.ID!="file-id"||calls!=2||store.saves!=0{t.Fatalf("resume failed: %v calls=%d saves=%d",err,calls,store.saves)}
}
func TestDriveExpiredSessionReusesObjectIDAndPersistsBeforeData(t *testing.T){
 ctx:=context.Background()
 file:=filepath.Join(t.TempDir(),"media.bin")
 if err:=os.WriteFile(file,[]byte("abc"),0600);err!=nil{t.Fatal(err)}
 p,err:=prepareUpload(ctx,file,"drive","media.bin");if err!=nil{t.Fatal(err)}
 for _,fail:=range []bool{false,true}{
  store:=&memoryDriveSession{uri:"https://www.googleapis.com/upload/drive/v3/files?upload_id=expired"}
  if fail{store.err=errors.New("checkpoint unavailable")}
  dataCalls:=0
  d:=newDriveHTTP(func(context.Context)(string,error){return "access",nil},nil)
  d.client.Transport=driveRoundTripper(func(r *http.Request)(*http.Response,error){
   switch {
   case r.Method=="PUT"&&r.URL.Query().Get("upload_id")=="expired":
    return driveResponse(404,nil,""),nil
   case r.Method=="GET"&&strings.HasSuffix(r.URL.Path,"/file-id"):
    return driveResponse(404,nil,""),nil
   case r.Method=="POST":
    var v struct{ID string}
    if err:=json.NewDecoder(r.Body).Decode(&v);err!=nil{return nil,err}
    if v.ID!="file-id"{return nil,errors.New("object ID changed")}
    return driveResponse(200,http.Header{"Location":{"https://www.googleapis.com/upload/drive/v3/files?upload_id=new"}},""),nil
   case r.Method=="PUT"&&r.URL.Query().Get("upload_id")=="new":
    dataCalls++
    if store.saves!=1||!strings.HasSuffix(store.uri,"=new"){return nil,errors.New("data sent before checkpoint")}
    return driveResponse(200,nil,"{\"id\":\"file-id\"}"),nil
   default:return nil,errors.New("unexpected request")
   }
  })
  _,err:=d.uploadResumable(ctx,"file-id","parent","media.bin",p,store)
  if fail{if !errors.Is(err,store.err)||dataCalls!=0{t.Fatalf("unsafe failed checkpoint: %v calls=%d",err,dataCalls)}}else if err!=nil||dataCalls!=1{t.Fatalf("expired session restart failed: %v",err)}
 }
}

func TestDriveUploadProgressIsVisibleBeforeChunkAcknowledgement(t *testing.T) {
 tracker := monitor.New()
 ctx, end := tracker.Begin(context.Background(), "upload:progress", 1, "upload", 512<<10)
 defer end()
 monitor.SetPhase(ctx, monitor.Uploading)

 data := bytes.Repeat([]byte("x"), 512<<10)
 reader := newUploadProgressReader(ctx, bytes.NewReader(data), 0, int64(len(data)))
 buf := make([]byte, 128<<10)

 if _, err := reader.Read(buf); err != nil {
  t.Fatal(err)
 }
 time.Sleep(260 * time.Millisecond)
 if _, err := reader.Read(buf); err != nil {
  t.Fatal(err)
 }

 snapshot := tracker.Snapshot()
 if len(snapshot) != 1 || snapshot[0].Bytes != 0 || snapshot[0].SentBytes != 256<<10 || snapshot[0].Speed <= 0 {
  t.Fatalf("in-flight bytes were not visible before acknowledgement: %+v", snapshot)
 }

 if _, err := io.Copy(io.Discard, reader); err != nil {
  t.Fatal(err)
 }
 snapshot = tracker.Snapshot()
 if snapshot[0].Phase != monitor.AwaitingAcknowledgement || snapshot[0].SentBytes != int64(len(data)) || snapshot[0].Bytes != 0 {
  t.Fatalf("completed chunk did not wait for Drive acknowledgement: %+v", snapshot[0])
 }

 monitor.Report(ctx, int64(len(data)))
 snapshot = tracker.Snapshot()
 if snapshot[0].Bytes != int64(len(data)) || snapshot[0].SentBytes != int64(len(data)) {
  t.Fatalf("acknowledged bytes were not committed: %+v", snapshot[0])
 }
}

func TestDriveChunkSizeUsesLargeAlignedChunks(t *testing.T) {
 if driveChunkSize < 8<<20 || driveChunkSize%(256<<10) != 0 {
  t.Fatalf("Drive chunk size must be at least 8 MiB and aligned to 256 KiB: %d", driveChunkSize)
 }
}
