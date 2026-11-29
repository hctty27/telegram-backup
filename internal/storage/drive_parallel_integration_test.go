package storage

import (
 "context"
 "errors"
 "fmt"
 "net/http"
 "os"
 "testing"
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
