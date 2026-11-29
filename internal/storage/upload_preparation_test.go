package storage

import (
 "context"
 "crypto/md5"
 "crypto/sha256"
 "encoding/hex"
 "errors"
 "os"
 "path/filepath"
 "testing"
)

func TestPrepareUploadValidatesLocalIdentityAndDigests(t *testing.T) {
 root:=t.TempDir()
 source:=filepath.Join(root,"media.bin")
 data:=[]byte("immutable staged media")
 if err:=os.WriteFile(source,data,0600);err!=nil{t.Fatal(err)}
 p,err:=prepareUpload(context.Background(),source,"drive","archive/media.bin")
 if err!=nil{t.Fatal(err)}
 sha,md:=sha256.Sum256(data),md5.Sum(data)
 if p.bytes!=int64(len(data))||p.sha256!=hex.EncodeToString(sha[:])||p.md5!=hex.EncodeToString(md[:])||p.dest!="drive:archive/media.bin"{t.Fatal("invalid prepared metadata")}
 if err=p.validateSource();err!=nil{t.Fatal(err)}
 // Replace by rename, preserving content and mtime; identity must still fail.
 replacement:=filepath.Join(root,"replacement")
 if err=os.WriteFile(replacement,data,0600);err!=nil{t.Fatal(err)}
 if err=os.Chtimes(replacement,p.info.ModTime(),p.info.ModTime());err!=nil{t.Fatal(err)}
 if err=os.Rename(replacement,source);err!=nil{t.Fatal(err)}
 if err=p.validateSource();err==nil{t.Fatal("replaced stage accepted")}
}

func TestPrepareUploadRejectsInvalidAndCancelledRequests(t *testing.T){
 source:=filepath.Join(t.TempDir(),"media.bin")
 if err:=os.WriteFile(source,[]byte("test"),0600);err!=nil{t.Fatal(err)}
 for _,tc:=range []struct{source,remote,key string}{
  {"relative","drive","media.bin"},
  {source,"invalid:remote","media.bin"},
  {source,"drive","../media.bin"},
  {filepath.Dir(source),"drive","media.bin"},
 }{
  if _,err:=prepareUpload(context.Background(),tc.source,tc.remote,tc.key);err==nil{t.Fatal("invalid preparation accepted")}
 }
 ctx,cancel:=context.WithCancel(context.Background());cancel()
 if _,err:=prepareUpload(ctx,source,"drive","media.bin");!errors.Is(err,context.Canceled){t.Fatalf("expected cancellation, got %v",err)}
}

func TestUploadPreparedRejectsChangedSourceBeforeProvider(t *testing.T){
 root:=t.TempDir()
 source:=filepath.Join(root,"media.bin")
 config:=filepath.Join(root,"rclone.conf")
 if err:=os.WriteFile(source,[]byte("test"),0600);err!=nil{t.Fatal(err)}
 if err:=os.WriteFile(config,[]byte("[drive]\ntype = local\n"),0600);err!=nil{t.Fatal(err)}
 p,err:=prepareUpload(context.Background(),source,"drive","archive/media.bin");if err!=nil{t.Fatal(err)}
 if err=os.WriteFile(source,[]byte("changed"),0600);err!=nil{t.Fatal(err)}
 if _,err=(&Rclone{Config:config}).uploadPrepared(context.Background(),p);err==nil||err.Error()!="staged file changed since preparation"{t.Fatalf("expected preflight rejection, got %v",err)}
}
