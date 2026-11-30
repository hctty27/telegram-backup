package storage

import (
 "bytes"
 "context"
 "crypto/sha256"
 "encoding/hex"
 "mime"
 "path"
 "regexp"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "net/http"
 "net/url"
 "os"
 "strconv"
 "strings"
 "time"

 "github.com/hctty27/telegram-backup/internal/monitor"
)

const driveAPI = "https://www.googleapis.com/drive/v3/"
const driveUploadAPI = "https://www.googleapis.com/upload/drive/v3/files"
const driveChunkSize int64 = 16 << 20
const driveFolderMIME = "application/vnd.google-apps.folder"
const driveFields = "id,name,mimeType,size,md5Checksum,sha256Checksum,parents,trashed"

type driveObject struct {
 ID string `json:"id"`
 Name string `json:"name"`
 MIME string `json:"mimeType"`
 Size string `json:"size"`
 MD5 string `json:"md5Checksum"`
 SHA256 string `json:"sha256Checksum"`
 Parents []string `json:"parents"`
 Trashed bool `json:"trashed"`
}

// A caller-supplied token broker owns the encrypted refresh token and shared
// remote cooldown. Each request obtains a fresh access token. No refresh
// token, credential-bearing config file or session URI is persisted here.
type driveHTTP struct {
 client *http.Client
 token func(context.Context)(string,error)
 outcome func(context.Context,error)error
}
func newDriveHTTP(token func(context.Context)(string,error),outcome func(context.Context,error)error)*driveHTTP{
 return &driveHTTP{
  client:&http.Client{Timeout:monitor.UploadIdleTimeout,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}},
  token:token,outcome:outcome,
 }
}
type driveHTTPStatus struct{ status int }
func(e *driveHTTPStatus)Error()string{return fmt.Sprintf("Drive returned HTTP %d",e.status)}
func driveStatus(err error,status int)bool{var e *driveHTTPStatus;return errors.As(err,&e)&&e.status==status}
func driveHTTPFault(status int,body []byte)error{
 switch status{
 case 401:return &ProviderError{Code:Authorization}
 case 429:return &ProviderError{Code:RateLimited}
 case 500,502,503,504:return &ProviderError{Code:NetworkFailure}
 case 403:
  var v struct{Error struct{Errors []struct{Reason string}}}
  if json.Unmarshal(body,&v)==nil{
   for _,e:=range v.Error.Errors{
    switch e.Reason{
    case "rateLimitExceeded","userRateLimitExceeded","dailyLimitExceeded","sharingRateLimitExceeded":return &ProviderError{Code:RateLimited}
    case "storageQuotaExceeded":return &ProviderError{Code:QuotaExceeded}
    case "authError","invalidCredentials":return &ProviderError{Code:Authorization}
    }
   }
  }
 }
 return &driveHTTPStatus{status:status}
}
func safeDriveURL(raw string,session bool)bool{
 u,err:=url.Parse(raw)
 if err!=nil||u.Scheme!="https"||u.Host!="www.googleapis.com"||u.User!=nil||u.Fragment!=""||u.Opaque!=""{return false}
 if session{return (u.Path=="/upload/drive/v3/files"||u.Path=="/resumable/upload/drive/v3/files")&&u.Query().Get("upload_id")!=""}
 return strings.HasPrefix(u.Path,"/drive/v3/")||u.Path=="/upload/drive/v3/files"
}
func(d *driveHTTP) request(ctx context.Context,method,raw string,session bool,headers http.Header,body io.Reader,length int64,allowed ...int)(*http.Response,error){
 if !safeDriveURL(raw,session){return nil,errors.New("invalid Drive endpoint")}
 token,err:=d.token(ctx);if err!=nil{return nil,err}
 if token==""||strings.ContainsAny(token,"\r\n"){return nil,errors.New("invalid Drive access token")}
 req,err:=http.NewRequestWithContext(ctx,method,raw,body);if err!=nil{return nil,errors.New("invalid Drive request")}
 for k,v:=range headers{req.Header[k]=append([]string(nil),v...)}
 req.Header.Set("Authorization","Bearer "+token)
 if length>=0{req.ContentLength=length}
 resp,err:=d.client.Do(req)
 if err!=nil{
  if ctx.Err()!=nil{return nil,ctx.Err()}
  // Never expose a url.Error: it contains the upload session URL.
  err=&ProviderError{Code:NetworkFailure}
 }else{
  for _,status:=range allowed{
   if resp.StatusCode==status{
    if d.outcome!=nil{if err=d.outcome(ctx,nil);err!=nil{resp.Body.Close();return nil,err}}
    return resp,nil
   }
  }
  rawBody,_:=io.ReadAll(io.LimitReader(resp.Body,65536));resp.Body.Close()
  err=driveHTTPFault(resp.StatusCode,rawBody)
 }
 if d.outcome!=nil{return nil,d.outcome(ctx,err)}
 return nil,err
}
func driveJSON(r *http.Response,v any)error{
 defer r.Body.Close()
 b,err:=io.ReadAll(io.LimitReader(r.Body,(1<<20)+1))
 if err!=nil||len(b)>1<<20||json.Unmarshal(b,v)!=nil{return errors.New("invalid Drive response")}
 return nil
}
func(d *driveHTTP) json(ctx context.Context,method,raw string,input,out any,allowed ...int)error{
 var b []byte
 var body io.Reader
 if input!=nil{var err error;b,err=json.Marshal(input);if err!=nil{return errors.New("invalid Drive metadata")};body=bytes.NewReader(b)}
 h:=http.Header{"Content-Type":{"application/json"}}
 r,err:=d.request(ctx,method,raw,false,h,body,int64(len(b)),allowed...);if err!=nil{return err}
 return driveJSON(r,out)
}
func quoteDrive(v string)string{return "'"+strings.NewReplacer("\\","\\\\","'","\\'").Replace(v)+"'"}
func(d *driveHTTP)find(ctx context.Context,parent,name string)([]driveObject,error){
 q:=url.Values{"q":{quoteDrive(parent)+" in parents and name = "+quoteDrive(name)+" and trashed = false"},"fields":{"nextPageToken,incompleteSearch,files("+driveFields+")"},"pageSize":{"100"},"spaces":{"drive"},"supportsAllDrives":{"true"},"includeItemsFromAllDrives":{"true"}}
 var out []driveObject
 for i:=0;i<100;i++{
  var page struct{Files []driveObject;NextPageToken string;IncompleteSearch bool}
  if err:=d.json(ctx,"GET",driveAPI+"files?"+q.Encode(),nil,&page,200);err!=nil{return nil,err}
  if page.IncompleteSearch{return nil,errors.New("incomplete Drive search")}
  for _,f:=range page.Files{
   if f.Name!=name||f.Trashed||!validDriveID(f.ID)||len(f.Parents)!=1||f.Parents[0]!=parent{return nil,errors.New("unexpected Drive search result")}
   out=append(out,f)
   if len(out)>1{return nil,errors.New("ambiguous Drive object")}
  }
  if page.NextPageToken==""{return out,nil}
  q.Set("pageToken",page.NextPageToken)
 }
 return nil,errors.New("Drive search pagination exceeded limit")
}
var driveIDPattern=regexp.MustCompile("^[A-Za-z0-9_-]{1,256}$")
func validDriveID(id string)bool{return driveIDPattern.MatchString(id)}
func(d *driveHTTP)generateID(ctx context.Context)(string,error){
 var v struct{IDs []string}
 if err:=d.json(ctx,"GET",driveAPI+"files/generateIds?count=1&space=drive&type=files",nil,&v,200);err!=nil{return "",err}
 if len(v.IDs)!=1||!validDriveID(v.IDs[0]){return "",errors.New("invalid generated Drive ID")}
 return v.IDs[0],nil
}
func(d *driveHTTP)get(ctx context.Context,id string)(driveObject,error){
 var f driveObject
 if !validDriveID(id){return f,errors.New("invalid Drive object ID")}
 err:=d.json(ctx,"GET",driveAPI+"files/"+url.PathEscape(id)+"?fields="+url.QueryEscape(driveFields)+"&supportsAllDrives=true",nil,&f,200)
 return f,err
}
func(d *driveHTTP)createFolder(ctx context.Context,id,parent,name string)(driveObject,error){
 var f driveObject
 if !validDriveID(id)||!validDriveID(parent){return f,errors.New("invalid Drive folder ID")}
 metadata:=map[string]any{"id":id,"name":name,"mimeType":driveFolderMIME,"parents":[]string{parent}}
 err:=d.json(ctx,"POST",driveAPI+"files?fields="+url.QueryEscape(driveFields)+"&supportsAllDrives=true",metadata,&f,200,201)
 if driveStatus(err,409){return d.get(ctx,id)}
 return f,err
}

// Upload one independently owned file. The ID must have been durably
// allocated before this method is called. On ambiguous errors the next
// attempt must check the existing object and reuse this ID, never generate
// a replacement. Session URIs never appear in error text.
type driveSessionStore interface{
 load(context.Context)(string,error)
 save(context.Context,string)error
}

// uploadProgressReader reports source bytes as net/http consumes them instead
// of waiting for the next 308 response. The count is provisional until Drive
// acknowledges the chunk; callers roll it back to the acknowledged offset.
type uploadProgressReader struct {
 ctx context.Context
 source io.Reader
 offset int64
 end int64
 lastReport time.Time
}

func newUploadProgressReader(ctx context.Context, source io.Reader, offset, end int64) *uploadProgressReader {
 return &uploadProgressReader{
  ctx: ctx,
  source: source,
  offset: offset,
  end: end,
  lastReport: time.Now(),
 }
}

func (r *uploadProgressReader) Read(p []byte) (int, error) {
 n, err := r.source.Read(p)
 if n > 0 {
  monitor.SetPhase(r.ctx, monitor.Uploading)
  r.offset += int64(n)
  now := time.Now()
  if now.Sub(r.lastReport) >= 250*time.Millisecond || r.offset >= r.end {
   monitor.ReportSent(r.ctx, r.offset)
   r.lastReport = now
  }
  if r.offset >= r.end {
   monitor.SetPhase(r.ctx, monitor.AwaitingAcknowledgement)
  }
 }
 return n, err
}
func(d *driveHTTP)upload(ctx context.Context,id,parent,name string,p preparedUpload)(driveObject,error){
 return d.uploadResumable(ctx,id,parent,name,p,nil)
}
func(d *driveHTTP)uploadResumable(ctx context.Context,id,parent,name string,p preparedUpload,store driveSessionStore)(driveObject,error){
 var f driveObject
 if !validDriveID(id)||!validDriveID(parent)||p.bytes<=0{return f,errors.New("invalid Drive upload intent")}
 if err:=p.validateSource();err!=nil{return f,err}
 src,err:=openPreparedSource(p);if err!=nil{return f,err};defer src.Close()
 contentType:=mime.TypeByExtension(strings.ToLower(path.Ext(name)))
 if contentType==""||strings.HasPrefix(contentType,"application/vnd.google-apps."){contentType="application/octet-stream"}
 raw,err:=json.Marshal(map[string]any{"id":id,"name":name,"mimeType":contentType,"parents":[]string{parent},"modifiedTime":p.info.ModTime().UTC().Format(time.RFC3339Nano)})
 if err!=nil{return f,errors.New("invalid Drive upload metadata")}
 h:=http.Header{"Content-Type":{"application/json; charset=UTF-8"},"X-Upload-Content-Type":{contentType},"X-Upload-Content-Length":{strconv.FormatInt(p.bytes,10)}}
 initURL:=driveUploadAPI+"?uploadType=resumable&supportsAllDrives=true&fields="+url.QueryEscape(driveFields)
 var session string
 var offset int64
 if store!=nil{
  session,err=store.load(ctx);if err!=nil{return f,err}
 }
 if session!=""{
  if !safeDriveURL(session,true){return f,errors.New("invalid stored Drive upload session")}
  status,err:=d.request(ctx,"PUT",session,true,http.Header{"Content-Range":{fmt.Sprintf("bytes */%d",p.bytes)}},nil,0,200,201,308,404)
  if err!=nil{return f,err}
  switch status.StatusCode{
  case 200,201:
   if err=driveJSON(status,&f);err!=nil{return f,err}
   if f.ID!=id{return f,errors.New("unexpected resumed Drive ID")}
   return f,nil
  case 308:
   header:=status.Header.Get("Range");status.Body.Close()
   if header!=""{
    offset,err=parseDriveRange(header,0,p.bytes)
    if err!=nil{return f,err}
    if offset==p.bytes{return f,errors.New("Drive did not finalize complete upload")}
   }
  case 404:
   status.Body.Close();session=""
   // The original create might have completed. Never allocate another ID.
   existing,e:=d.get(ctx,id)
   if e==nil{return existing,nil}
   if !driveStatus(e,404){return f,e}
  }
 }
 if session==""{
  res,err:=d.request(ctx,"POST",initURL,false,h,bytes.NewReader(raw),int64(len(raw)),200,201)
  if driveStatus(err,409){return d.get(ctx,id)}
  if err!=nil{return f,err}
  session=res.Header.Get("Location");res.Body.Close()
  if !safeDriveURL(session,true){return f,errors.New("invalid Drive upload session")}
  // Persist before the first byte. A failed checkpoint must not send data.
  if store!=nil{if err=store.save(ctx,session);err!=nil{return f,err}}
 }
 monitor.Report(ctx,offset)
 monitor.SetPhase(ctx,monitor.WaitingStorage)
 for ;offset<p.bytes;{
  end:=min(offset+driveChunkSize,p.bytes)
  n:=end-offset
  h:=http.Header{"Content-Type":{contentType},"Content-Range":{fmt.Sprintf("bytes %d-%d/%d",offset,end-1,p.bytes)}}
  monitor.SetPhase(ctx,monitor.WaitingStorage)
  body:=newUploadProgressReader(ctx,io.NewSectionReader(src,offset,n),offset,end)
  res,err:=d.request(ctx,"PUT",session,true,h,body,n,200,201,308)
  if err!=nil{return f,err}
  if res.StatusCode==308{
   received,e:=parseDriveRange(res.Header.Get("Range"),offset,end);res.Body.Close()
   if e!=nil{return f,e}
   if received==p.bytes{return f,errors.New("Drive did not finalize complete upload")}
   offset=received
   monitor.Report(ctx,offset)
   continue
  }
  if end!=p.bytes{res.Body.Close();return f,errors.New("Drive finalized incomplete upload")}
  if err=driveJSON(res,&f);err!=nil{return f,err}
  if f.ID!=id{return f,errors.New("unexpected uploaded Drive ID")}
  monitor.Report(ctx,p.bytes)
  return f,nil
 }
 return f,errors.New("Drive did not finalize upload")
}
func openPreparedSource(p preparedUpload)(*os.File,error){
 f,err:=os.Open(p.source);if err!=nil{return nil,err}
 info,err:=f.Stat()
 if err!=nil||!os.SameFile(info,p.info)||info.Size()!=p.bytes||!info.ModTime().Equal(p.info.ModTime()){
  f.Close();return nil,errors.New("staged file changed since preparation")
 }
 return f,nil
}
func parseDriveRange(raw string,offset,end int64)(int64,error){
 if !strings.HasPrefix(raw,"bytes=0-"){return 0,errors.New("invalid Drive upload acknowledgement")}
 last,err:=strconv.ParseInt(strings.TrimPrefix(raw,"bytes=0-"),10,64)
 if err!=nil||last<offset||last>=end{return 0,errors.New("invalid Drive upload acknowledgement")}
 return last+1,nil
}
func verifyDriveObject(f driveObject,parent,name string,p preparedUpload)(Verified,error){
 n,err:=strconv.ParseInt(f.Size,10,64)
 if err!=nil||n!=p.bytes||!validDriveID(f.ID)||f.Name!=name||f.Trashed||f.MIME==driveFolderMIME||len(f.Parents)!=1||f.Parents[0]!=parent{
  return Verified{},errors.New("remote object identity or size mismatch")
 }
 if f.SHA256!=""{
  if !strings.EqualFold(f.SHA256,p.sha256){return Verified{},errors.New("remote SHA-256 mismatch")}
 }else if f.MD5!=""{
  if !strings.EqualFold(f.MD5,p.md5){return Verified{},errors.New("remote MD5 mismatch")}
 }else{return Verified{},errors.New("remote checksum unavailable")}
 return Verified{ID:f.ID,Bytes:p.bytes,SHA256:p.sha256},nil
}

func(d *driveHTTP)verify(ctx context.Context,f driveObject,parent,name string,p preparedUpload)(Verified,error){
 if f.SHA256!=""||f.MD5!=""{return verifyDriveObject(f,parent,name,p)}
 // Only fall back to content readback for an otherwise valid binary object.
 n,err:=strconv.ParseInt(f.Size,10,64)
 if err!=nil||n!=p.bytes||!validDriveID(f.ID)||f.Name!=name||f.Trashed||f.MIME==driveFolderMIME||len(f.Parents)!=1||f.Parents[0]!=parent{return Verified{},errors.New("remote object identity or size mismatch")}
 res,err:=d.request(ctx,"GET",driveAPI+"files/"+url.PathEscape(f.ID)+"?alt=media&supportsAllDrives=true",false,nil,nil,0,200);if err!=nil{return Verified{},err}
 defer res.Body.Close()
 hash:=sha256.New()
 n,err=io.Copy(hash,io.LimitReader(res.Body,p.bytes+1))
 if err!=nil||n!=p.bytes||hex.EncodeToString(hash.Sum(nil))!=p.sha256{return Verified{},errors.New("remote readback verification failed")}
 return Verified{ID:f.ID,Bytes:p.bytes,SHA256:p.sha256},nil
}
