// Package storage provides a fail-closed, immutable rclone transfer adapter.
package storage

import (
 "bytes"
 "context"
 "crypto/md5"
 "crypto/sha256"
 "encoding/hex"
 "encoding/json"
 "errors"
 "io"
 "os"
 "os/exec"
 "path"
 "path/filepath"
 "regexp"
 "strings"
 "sync"

 "github.com/hctty27/telegram-backup/internal/monitor"
)

var remoteName=regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
type Rclone struct{
 Config string // private persistent config; OAuth refresh is retained
 mu sync.Mutex // serialize this config's uploads and refreshes
}
type Verified struct{ ID string; Bytes int64; SHA256 string }

func destination(remote,key string)(string,error){
 if !remoteName.MatchString(remote)||key==""||strings.ContainsAny(key, "\\:\r\n\x00")||path.IsAbs(key)||path.Clean(key)!=key||key=="."||key==".."||strings.HasPrefix(key,"../"){
  return "",errors.New("invalid storage destination")
 }
 return remote+":"+key,nil
}
type object struct{
 Name string
 ID string
 Size int64
 IsDir bool
 Hashes map[string]string
}
type cappedBuffer struct{ data []byte }
func(b *cappedBuffer)Write(p []byte)(int,error){
 if len(p)>8<<20-len(b.data){return 0,errors.New("rclone output exceeded limit")}
 b.data=append(b.data,p...);return len(p),nil
}
func(r *Rclone)command(ctx context.Context,args ...string)*exec.Cmd{
 // Explicit argument vector; never invoke a shell or inherit a user-provided command.
 return exec.CommandContext(ctx,"rclone",append([]string{"--config",r.Config},args...)...)
}
// preparedUpload holds local file identity and digests. Preparing does not
// use remote credentials or make any provider requests.
type preparedUpload struct{
 source,remote,key,dest string
 info os.FileInfo
 bytes int64
 sha256,md5 string
}
func prepareUpload(ctx context.Context,source,remote,key string)(preparedUpload,error){
 var p preparedUpload
 dest,err:=destination(remote,key);if err!=nil{return p,err}
 if !filepath.IsAbs(source){return p,errors.New("absolute local source required")}
 if err=ctx.Err();err!=nil{return p,err}
 f,err:=os.Open(source);if err!=nil{return p,err}
 defer f.Close()
 st,err:=f.Stat();if err!=nil||!st.Mode().IsRegular(){return p,errors.New("source is not a regular file")}
 monitor.SetPhase(ctx,monitor.Hashing)
 sha,md:=sha256.New(),md5.New()
 n,err:=io.Copy(io.MultiWriter(sha,md),&contextReader{ctx:ctx,r:f});if err!=nil{
  if ctx.Err()!=nil{return p,ctx.Err()}
  return p,errors.New("cannot hash staged file")
 }
 if n!=st.Size(){return p,errors.New("cannot hash staged file")}
 p=preparedUpload{source:source,remote:remote,key:key,dest:dest,info:st,bytes:n,sha256:hex.EncodeToString(sha.Sum(nil)),md5:hex.EncodeToString(md.Sum(nil))}
 if err=p.validateSource();err!=nil{return preparedUpload{},err}
 return p,nil
}
type contextReader struct{ctx context.Context;r io.Reader}
func(r *contextReader)Read(b []byte)(int,error){
 if err:=r.ctx.Err();err!=nil{return 0,err}
 return r.r.Read(b)
}
// Stage ownership guarantees immutability. Recheck identity, size and mtime
// after hashing and again after waiting for remote admission.
func(p preparedUpload)validateSource()error{
 st,err:=os.Stat(p.source)
 if err!=nil||!st.Mode().IsRegular()||!os.SameFile(st,p.info)||st.Size()!=p.bytes||!st.ModTime().Equal(p.info.ModTime()){
  return errors.New("staged file changed since preparation")
 }
 return nil
}
func(r *Rclone)UploadVerified(ctx context.Context,source,remote,key string)(Verified,error){
 p,err:=prepareUpload(ctx,source,remote,key);if err!=nil{return Verified{},err}
 return r.uploadPrepared(ctx,p)
}
func(r *Rclone)uploadPrepared(ctx context.Context,p preparedUpload)(Verified,error){
 r.mu.Lock();defer r.mu.Unlock()
 var result Verified
 if err:=ctx.Err();err!=nil{return result,err}
 cfg,err:=os.Lstat(r.Config)
 if err!=nil||!cfg.Mode().IsRegular()||cfg.Mode().Perm()&0077!=0{return result,errors.New("private rclone config required")}
 if err=p.validateSource();err!=nil{return result,err}
 source,remote,key,dest:=p.source,p.remote,p.key,p.dest
 n,localSHA,localMD:=p.bytes,p.sha256,p.md5
 parent:=path.Dir(key)
 if parent=="."{parent=""}
 // Ensure the parent exists before listing; never interpret an arbitrary
 // listing error as absence. A missing destination is only a successful
 // inventory containing zero exact-name matches.
 if parent!=""{
  cmd:=r.command(ctx,"mkdir",remote+":"+parent,"--use-json-log")
  logs:=&statsWriter{}
  cmd.Stdout=io.Discard;cmd.Stderr=logs
  if err=cmd.Run();err!=nil{return result,logs.failure(ctx,"remote parent unavailable")}
 }
 matches,err:=r.inventory(ctx,remote,parent,path.Base(key))
 if err!=nil{return result,err}
 if len(matches)>0{
  // Existing archive objects are read-only. Idempotent retry never copies
  // a file over an existing object, even with an older rclone binary.
  return r.verifyObject(ctx,dest,matches,n,localSHA,localMD)
 }
 // Source is immutable by contract during this operation. The fixed
 // rclone version supplies an additional guard between inventory and copy.
 // No high-level automatic copy retry: a job retry runs preflight again.
 copyCtx,watch:=monitor.WatchIdle(ctx,monitor.UploadIdleTimeout)
 cmd:=r.command(copyCtx,"copyto",source,dest,"--immutable","--checksum","--retries","1","--low-level-retries","10","--use-json-log","--stats","1s","--stats-log-level","NOTICE")
 logs:=&statsWriter{report:func(n int64){if n<=p.bytes{watch.Report(n)};monitor.Report(ctx,n)}}
 cmd.Stdout=io.Discard;cmd.Stderr=logs
 err=cmd.Run()
 if err!=nil{err=logs.failure(copyCtx,"cloud upload failed")}
 if err=watch.Finish(copyCtx,err);err!=nil{return result,err}
 matches,err=r.inventory(ctx,remote,parent,path.Base(key))
 if err!=nil{return result,err}
 return r.verifyObject(ctx,dest,matches,n,localSHA,localMD)
}
func(r *Rclone)inventory(ctx context.Context,remote,parent,name string)([]object,error){
 var out cappedBuffer
 // Include directories so a same-name directory is a conflict too.
 cmd:=r.command(ctx,"lsjson",remote+":"+parent,"--hash","--use-json-log")
 logs:=&statsWriter{}
 cmd.Stdout=&out;cmd.Stderr=logs
 if err:=cmd.Run();err!=nil{return nil,logs.failure(ctx,"remote inventory failed")}
 var entries []object
 if err:=json.Unmarshal(out.data,&entries);err!=nil||entries==nil{return nil,errors.New("invalid remote inventory")}
 var matches []object
 for _,entry:=range entries{if entry.Name==name{matches=append(matches,entry)}}
 return matches,nil
}
func(r *Rclone)verifyObject(ctx context.Context,dest string,matches []object,n int64,localSHA,localMD string)(Verified,error){
 var result Verified
 if len(matches)!=1||matches[0].IsDir||matches[0].Size!=n{return result,errors.New("remote object missing, ambiguous, or wrong size")}
 item:=matches[0]
 if remoteSHA:=item.Hashes["SHA-256"];remoteSHA!="" {
  if !strings.EqualFold(remoteSHA,localSHA){return result,errors.New("remote SHA-256 mismatch")}
 }else if remoteMD:=item.Hashes["MD5"];remoteMD!=""{
  if !strings.EqualFold(remoteMD,localMD){return result,errors.New("remote MD5 mismatch")}
 }else{
  // No comparable provider hash: stream back into a hasher, without
  // another local file. Bound readback to the declared verified size.
  remoteHash:=sha256.New()
  w:=&exactHashWriter{w:remoteHash,left:n}
  cmd:=r.command(ctx,"cat",dest,"--use-json-log")
  logs:=&statsWriter{}
  cmd.Stdout=w;cmd.Stderr=logs
  if err:=cmd.Run();err!=nil{return result,logs.failure(ctx,"remote readback verification failed")}
  if w.left!=0||hex.EncodeToString(remoteHash.Sum(nil))!=localSHA{return result,errors.New("remote readback verification failed")}
 }
 monitor.Report(ctx,n)
 return Verified{ID:item.ID,Bytes:n,SHA256:localSHA},nil
}
type exactHashWriter struct{w io.Writer;left int64}
func(w *exactHashWriter)Write(p []byte)(int,error){
 if int64(len(p))>w.left{return 0,errors.New("remote readback exceeded expected size")}
 n,err:=w.w.Write(p);w.left-=int64(n);return n,err
}

// TestRemote validates a name from the operator-owned configuration before it
// can be assigned to a policy. Output is discarded because it may reveal paths.
func(r *Rclone)TestRemote(ctx context.Context,remote string)error{
 if !remoteName.MatchString(remote){return errors.New("invalid remote name")}
 r.mu.Lock();defer r.mu.Unlock()
 cfg,err:=os.Lstat(r.Config)
 if err!=nil||!cfg.Mode().IsRegular()||cfg.Mode().Perm()&0077!=0{return errors.New("private rclone config required")}
 // Reject undefined remotes before invoking the backend.
 var out cappedBuffer
 cmd:=r.command(ctx,"listremotes");cmd.Stdout=&out;cmd.Stderr=io.Discard
 if err=cmd.Run();err!=nil{return errors.New("remote inventory failed")}
 found:=false
 for _,line:=range strings.Split(string(out.data),"\n"){if strings.TrimSpace(line)==remote+":"{found=true;break}}
 if !found{return errors.New("remote not configured")}
 cmd=r.command(ctx,"lsd",remote+":","--max-depth","1","--use-json-log")
 logs:=&statsWriter{}
 cmd.Stdout=io.Discard;cmd.Stderr=logs
 if err=cmd.Run();err!=nil{return logs.failure(ctx,"remote connection test failed")}
 return nil
}

// statsWriter discards logs and accepts only numeric byte counts from rclone's
// JSON stats. Arbitrarily large diagnostic lines cannot grow memory unbounded.
type statsWriter struct{
 line []byte
 dropping bool
 report func(int64)
 fault FaultCode
}
func(w *statsWriter)consume(){
 var event struct{
  Stats *struct{Bytes int64 `json:"bytes"`} `json:"stats"`
  Level string `json:"level"`
  Msg string `json:"msg"`
 }
 if json.Unmarshal(w.line,&event)!=nil{return}
 if w.report!=nil&&event.Stats!=nil&&event.Stats.Bytes>=0{w.report(event.Stats.Bytes)}
 if event.Level=="error"||event.Level=="fatal"||event.Level=="warning"{
  if code:=classifyProviderMessage(event.Msg);code!=""{w.fault=code}
 }
}
func(w *statsWriter)failure(ctx context.Context,fallback string)error{
 if !w.dropping&&len(w.line)>0{w.consume()}
 if ctx.Err()!=nil{return ctx.Err()}
 return providerFailure(w.fault,fallback)
}
func(w *statsWriter)Write(p []byte)(int,error){
 size:=len(p)
 for len(p)>0{
  i:=bytes.IndexByte(p,'\n')
  if i<0{i=len(p)}
  if !w.dropping{
   if len(w.line)+i>64<<10{w.line=nil;w.dropping=true}else{w.line=append(w.line,p[:i]...)}
  }
  if i==len(p){break}
  if !w.dropping{
   w.consume()
  }
  w.line=w.line[:0];w.dropping=false;p=p[i+1:]
 }
 return size,nil
}
