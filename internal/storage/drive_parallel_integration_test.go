package storage

import (
 "context"
 "errors"
 "fmt"
 "net/http"
 "os"
 "testing"
 "strings"
 "bytes"
 "github.com/hctty27/telegram-backup/internal/security"
 "time"

 "github.com/jackc/pgx/v5/pgxpool"
)

func TestDriveIntentAndCooldownDatabase(t *testing.T){
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 ctx,cancel:=context.WithTimeout(context.Background(),20*time.Second);defer cancel()
 pool,err:=pgxpool.New(ctx,url);if err!=nil{t.Fatal(err)}
 defer pool.Close()
 name:=fmt.Sprintf("drive-native-%d",time.Now().UnixNano())
 var remote int64
 if err=pool.QueryRow(ctx,"INSERT INTO storage_remotes(name,kind,config_ciphertext,enabled) VALUES($1,'drive',decode('','hex'),true) RETURNING id",name).Scan(&remote);err!=nil{t.Fatal(err)}
 defer func(){
  clean,stop:=context.WithTimeout(context.Background(),5*time.Second);defer stop()
  if _,err:=pool.Exec(clean,"DELETE FROM drive_object_intents WHERE remote_id=$1",remote);err!=nil{t.Error(err)}
  if _,err:=pool.Exec(clean,"DELETE FROM storage_remotes WHERE id=$1",remote);err!=nil{t.Error(err)}
 }()
 m:=&Managed{Pool:pool}
 d:=newDriveHTTP(func(context.Context)(string,error){return "access",nil},nil)
 calls:=0
 d.client.Transport=driveRoundTripper(func(r *http.Request)(*http.Response,error){
  calls++
  return driveResponse(200,nil,"{\"ids\":[\"stable-id\"]}"),nil
 })
 id,err:=m.allocateDriveIntent(ctx,d,remote,"parent","media","file")
 if err!=nil||id!="stable-id"{t.Fatalf("intent %q: %v",id,err)}
 // The next worker/restart must reuse the first allocation without a provider call.
 restarted:=&Managed{Pool:pool}
 id,err=restarted.allocateDriveIntent(ctx,d,remote,"parent","media","file")
 if err!=nil||id!="stable-id"||calls!=1{t.Fatalf("intent not reused %q calls=%d: %v",id,calls,err)}
 if _,err=m.driveIntent(ctx,remote,"parent","media","folder");err==nil{t.Fatal("folder/file conflict accepted")}
 box,err:=security.NewBox(strings.Repeat("a",64));if err!=nil{t.Fatal(err)}
 m.Box=box;restarted.Box=box
 p:=preparedUpload{bytes:123,sha256:strings.Repeat("b",64)}
 checkpoint:=&managedDriveSession{m:m,remote:remote,id:id,prepared:p}
 uri:="https://www.googleapis.com/upload/drive/v3/files?upload_id=private-session"
 if got,err:=checkpoint.load(ctx);err!=nil||got!=""{t.Fatalf("unexpected initial checkpoint: %v",err)}
 if err=checkpoint.save(ctx,uri);err!=nil{t.Fatal(err)}
 var ciphertext []byte
 if err=pool.QueryRow(ctx,"SELECT session_ciphertext FROM drive_object_intents WHERE remote_id=$1 AND object_id=$2",remote,id).Scan(&ciphertext);err!=nil{t.Fatal(err)}
 if len(ciphertext)==0||bytes.Contains(ciphertext,[]byte(uri)){t.Fatal("checkpoint not encrypted")}
 recovered:=&managedDriveSession{m:restarted,remote:remote,id:id,prepared:p}
 if got,err:=recovered.load(ctx);err!=nil||got!=uri{t.Fatalf("checkpoint not recovered: %v",err)}
 changed:=p;changed.sha256=strings.Repeat("c",64)
 wrong:=&managedDriveSession{m:restarted,remote:remote,id:id,prepared:changed}
 if _,err=wrong.load(ctx);err==nil{t.Fatal("checkpoint accepted changed source")}
 if err=wrong.save(ctx,uri);err==nil{t.Fatal("changed source overwrote checkpoint")}
 if err=restarted.clearDriveSession(ctx,remote,id);err!=nil{t.Fatal(err)}
 if got,err:=checkpoint.load(ctx);err!=nil||got!=""{t.Fatalf("verified checkpoint not cleared: %v",err)}
 if persisted,err:=m.driveIntent(ctx,remote,"parent","media","file");err!=nil||persisted!=id{t.Fatal("clearing session lost durable object ID")}

 release,err:=m.lock(ctx,name);if err!=nil{t.Fatal(err)}
 defer release()
 s,err:=m.loadDriveState(ctx,name);if err!=nil{t.Fatal(err)}
 err=m.recordDriveOutcomeLocked(ctx,s,&ProviderError{Code:RateLimited})
 var backoff *BackoffError
 if !errors.As(err,&backoff)||backoff.Code!=RateLimited{t.Fatalf("missing rate limit backoff: %v",err)}
 after,err:=m.loadDriveState(ctx,name);if err!=nil{t.Fatal(err)}
 if after.generation!=s.generation+1||after.wait<=0||after.code!=string(RateLimited){t.Fatalf("cooldown not persisted: %+v",after)}
 // A success from another worker during the active cooldown cannot clear it.
 if err=m.recordDriveOutcomeLocked(ctx,after,nil);!errors.As(err,&backoff){t.Fatalf("active cooldown cleared: %v",err)}
 again,err:=m.loadDriveState(ctx,name);if err!=nil||again.wait<=0||again.generation!=after.generation{t.Fatal("shared cooldown changed")}
}
