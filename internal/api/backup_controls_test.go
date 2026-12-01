package api

import (
 "context"
 "net/http"
 "net/http/httptest"
 "os"
 "path/filepath"
 "strings"
 "strconv"
 "testing"
 "time"

 "github.com/go-chi/chi/v5"
 "github.com/hctty27/telegram-backup/internal/backup"
 "github.com/hctty27/telegram-backup/internal/queue"
 "github.com/jackc/pgx/v5/pgxpool"
)

func TestBackupStopAndRetryDatabase(t *testing.T){
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
 pool,err:=pgxpool.New(ctx,url);if err!=nil{t.Fatal(err)};defer pool.Close()
 root:=t.TempDir();if err=os.Chmod(root,0700);err!=nil{t.Fatal(err)}
 e:=&backup.Engine{Pool:pool,Root:root}
 e.Jobs,err=queue.New(pool,e.Handlers());if err!=nil{t.Fatal(err)}
 var account,chat,remote,media,message,job int64
 if err=pool.QueryRow(ctx,"INSERT INTO telegram_accounts(api_id,api_hash_ciphertext,enabled) VALUES(123,decode('','hex'),true) RETURNING id").Scan(&account);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO telegram_chats(account_id,peer_kind,peer_id,title,enabled) VALUES($1,'chat',9001,'stop-test',true) RETURNING id",account).Scan(&chat);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO storage_remotes(name,kind,config_ciphertext,enabled) VALUES($1,'test',decode('','hex'),true) RETURNING id","stop-test-"+time.Now().Format("20060102150405.000000000")).Scan(&remote);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"INSERT INTO backup_policies(chat_id,remote_id,enabled,desired_state) VALUES($1,$2,true,'running')",chat,remote);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO messages(chat_id,telegram_message_id,sent_at) VALUES($1,1,now()) RETURNING id",chat).Scan(&message);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO media_files(message_id,attachment_key,filename,expected_bytes,download_enqueued) VALUES($1,'document:1','test.bin',3,true) RETURNING id",message).Scan(&media);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"INSERT INTO media_replicas(media_id,remote_id,remote_path) VALUES($1,$2,'test.bin')",media,remote);err!=nil{t.Fatal(err)}
 tx,err:=pool.Begin(ctx);if err!=nil{t.Fatal(err)}
 if err=queue.EnqueueTx(ctx,e.Jobs,tx,queue.DownloadArgs{MediaID:media});err!=nil{_ = tx.Rollback(ctx);t.Fatal(err)}
 if err=tx.Commit(ctx);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"SELECT id FROM river_job WHERE kind='media_download' AND args->>'media_id'=$1::bigint::text ORDER BY id DESC LIMIT 1",media).Scan(&job);err!=nil{t.Fatal(err)}

 r:=chi.NewRouter()
 (&Actions{Pool:pool,Engine:e}).Routes(r)
 post:=func(path,body string,want int){
  t.Helper()
  req:=httptest.NewRequest(http.MethodPost,path,strings.NewReader(body)).WithContext(ctx)
  w:=httptest.NewRecorder();r.ServeHTTP(w,req)
  if w.Code!=want{t.Fatalf("%s: got %d want %d: %s",path,w.Code,want,w.Body.String())}
 }
 chatPath:="/chats/"+strconv.FormatInt(chat,10)
 taskPath:="/tasks/"+strconv.FormatInt(media,10)
 part:=filepath.Join(root,strconv.FormatInt(media,10)+".resume.part")
 if err=os.WriteFile(part,[]byte("abc"),0600);err!=nil{t.Fatal(err)}
 post(taskPath+"/discard-partial",`{"confirm":true}`,409)
 var desired string
 if err=pool.QueryRow(ctx,"SELECT desired_state FROM backup_policies WHERE chat_id=$1",chat).Scan(&desired);err!=nil||desired!="running"{t.Fatalf("initial desired state: %s %v",desired,err)}
 // The old stage flags cannot drift away from the explicit state.
 if _,err=pool.Exec(ctx,"UPDATE backup_policies SET download_enabled=false WHERE chat_id=$1",chat);err==nil{t.Fatal("inconsistent state accepted")}
 // Existing partial strategies can still be represented, and are normalized
 // only by an explicit administrative operation.
 if _,err=pool.Exec(ctx,"UPDATE backup_policies SET download_enabled=false,desired_state='legacy_partial' WHERE chat_id=$1",chat);err!=nil{t.Fatal(err)}
 post(chatPath+"/backup-state",`{"running":false}`,200)
 if err=pool.QueryRow(ctx,"SELECT desired_state FROM backup_policies WHERE chat_id=$1",chat).Scan(&desired);err!=nil||desired!="paused"{t.Fatalf("paused desired state: %s %v",desired,err)}
 post(chatPath+"/backup-state",`{"running":true}`,200)
 if err=pool.QueryRow(ctx,"SELECT desired_state FROM backup_policies WHERE chat_id=$1",chat).Scan(&desired);err!=nil||desired!="running"{t.Fatalf("resumed desired state: %s %v",desired,err)}
 post(chatPath+"/stop","",200)
 if err=pool.QueryRow(ctx,"SELECT desired_state FROM backup_policies WHERE chat_id=$1",chat).Scan(&desired);err!=nil||desired!="stopped"{t.Fatalf("stopped desired state: %s %v",desired,err)}
 var stopped,cancelled,enabled bool
 var jobState string
 if err=pool.QueryRow(ctx,"SELECT stopped_at IS NOT NULL,enabled FROM backup_policies WHERE chat_id=$1",chat).Scan(&stopped,&enabled);err!=nil||!stopped||enabled{t.Fatalf("stop state: %v %v %v",stopped,enabled,err)}
 if err=pool.QueryRow(ctx,"SELECT cancelled_at IS NOT NULL FROM media_files WHERE id=$1",media).Scan(&cancelled);err!=nil||!cancelled{t.Fatalf("media cancellation: %v %v",cancelled,err)}
 if err=pool.QueryRow(ctx,"SELECT state::text FROM river_job WHERE id=$1",job).Scan(&jobState);err!=nil||jobState!="cancelled"{t.Fatalf("job cancellation: %s %v",jobState,err)}
 post(taskPath+"/discard-partial",`{"confirm":false}`,400)
 post(taskPath+"/discard-partial",`{"confirm":true}`,200)
 if _,err=os.Stat(part);!os.IsNotExist(err){t.Fatalf("partial still exists: %v",err)}
 post(taskPath+"/discard-partial",`{"confirm":true}`,200)
 post(taskPath+"/retry","",409)
 post(chatPath+"/backup-state",`{"running":true}`,200)
 if err=pool.QueryRow(ctx,"SELECT cancelled_at IS NOT NULL FROM media_files WHERE id=$1",media).Scan(&cancelled);err!=nil||!cancelled{t.Fatalf("restart revived cancelled media: %v %v",cancelled,err)}
 post(taskPath+"/retry","",200)
 if err=pool.QueryRow(ctx,"SELECT cancelled_at IS NOT NULL FROM media_files WHERE id=$1",media).Scan(&cancelled);err!=nil||cancelled{t.Fatalf("retry did not clear cancellation: %v %v",cancelled,err)}
 // A second retry must not revive another job while the first is active.
 post(taskPath+"/retry","",409)
 // Simulate retention of an exhausted job: the durable media remains,
 // but its River record no longer exists. No workers run in this test.
 if _,err=pool.Exec(ctx,"DELETE FROM river_job WHERE kind='media_download' AND args->>'media_id'=$1::bigint::text",media);err!=nil{t.Fatal(err)}
 post(taskPath+"/retry","",200)
 var n int
 if err=pool.QueryRow(ctx,"SELECT count(*) FROM river_job WHERE kind='media_download' AND args->>'media_id'=$1::bigint::text AND state IN ('available','pending','running','retryable','scheduled')",media).Scan(&n);err!=nil||n!=1{t.Fatalf("restored job count: %d %v",n,err)}
 post(taskPath+"/retry","",409)
 // A legacy delayed job can be advanced without recreation, even at 9/10.
 if err=pool.QueryRow(ctx,"SELECT id FROM river_job WHERE kind='media_download' AND args->>'media_id'=$1::bigint::text",media).Scan(&job);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"UPDATE river_job SET state='retryable',attempt=9,max_attempts=10,attempted_at=now(),scheduled_at=now()+interval '1 hour' WHERE id=$1",job);err!=nil{t.Fatal(err)}
 checkBlocked:=func(code string){
  t.Helper()
  w:=httptest.NewRecorder();r.ServeHTTP(w,httptest.NewRequest(http.MethodPost,taskPath+"/retry",nil).WithContext(ctx))
  if w.Code!=409||strings.TrimSpace(w.Body.String())!=code{t.Fatalf("retry rejection: %d %q want %s",w.Code,w.Body.String(),code)}
 }
 if _,err=pool.Exec(ctx,"UPDATE telegram_accounts SET auth_required=true WHERE id=$1",account);err!=nil{t.Fatal(err)}
 checkBlocked("retry_telegram_auth")
 if _,err=pool.Exec(ctx,"UPDATE telegram_accounts SET auth_required=false,flood_wait_until=now()+interval '1 minute' WHERE id=$1",account);err!=nil{t.Fatal(err)}
 checkBlocked("retry_telegram_rate_limit")
 if _,err=pool.Exec(ctx,"UPDATE telegram_accounts SET flood_wait_until='-infinity',network_wait_until=now()+interval '1 minute' WHERE id=$1",account);err!=nil{t.Fatal(err)}
 checkBlocked("retry_telegram_network")
 if _,err=pool.Exec(ctx,"UPDATE telegram_accounts SET network_wait_until='-infinity' WHERE id=$1",account);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"UPDATE storage_remotes SET cooldown_until=now()+interval '1 minute' WHERE id=$1",remote);err!=nil{t.Fatal(err)}
 checkBlocked("retry_storage_cooldown")
 if _,err=pool.Exec(ctx,"UPDATE storage_remotes SET cooldown_until='-infinity' WHERE id=$1",remote);err!=nil{t.Fatal(err)}
 post(chatPath+"/backup-state",`{"running":false}`,200)
 checkBlocked("retry_group_paused")
 post(chatPath+"/backup-state",`{"running":true}`,200)
 post(taskPath+"/retry","",200)
 var attempt,maxAttempts int
 if err=pool.QueryRow(ctx,"SELECT state::text,attempt,max_attempts FROM river_job WHERE id=$1",job).Scan(&jobState,&attempt,&maxAttempts);err!=nil||jobState!="available"||attempt!=9{t.Fatalf("advance old job: %s %d/%d %v",jobState,attempt,maxAttempts,err)}
 // Restore the same job after exhaustion. No destructive reset of history.
 if _,err=pool.Exec(ctx,"UPDATE river_job SET state='discarded',attempt=10,max_attempts=10,finalized_at=now() WHERE id=$1",job);err!=nil{t.Fatal(err)}
 post(taskPath+"/retry","",200)
 if err=pool.QueryRow(ctx,"SELECT state::text,attempt,max_attempts FROM river_job WHERE id=$1",job).Scan(&jobState,&attempt,&maxAttempts);err!=nil||jobState!="available"||maxAttempts<=attempt{t.Fatalf("restore exhausted job: %s %d/%d %v",jobState,attempt,maxAttempts,err)}
}


func TestAdmissionSettingsDatabase(t *testing.T){
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
 pool,err:=pgxpool.New(ctx,url);if err!=nil{t.Fatal(err)};defer pool.Close()
 before,err:=backup.LoadAdmissionSettings(ctx,pool);if err!=nil{t.Fatal(err)}
 defer func(){if err:=backup.SaveAdmissionSettings(context.Background(),pool,before);err!=nil{t.Error(err)}}()
 r:=chi.NewRouter();(&Actions{Pool:pool}).Routes(r)
 for _,tc:=range []struct{body string;status int}{
  {`{"download_window":8,"chat_download_window":9,"history_priority_age_seconds":300}`,400},
  {`{"download_window":12,"chat_download_window":6,"history_priority_age_seconds":120}`,200},
 }{
  req:=httptest.NewRequest(http.MethodPut,"/settings/admission",strings.NewReader(tc.body)).WithContext(ctx)
  w:=httptest.NewRecorder();r.ServeHTTP(w,req)
  if w.Code!=tc.status{t.Fatalf("save: %d %s",w.Code,w.Body.String())}
 }
 got,err:=backup.LoadAdmissionSettings(ctx,pool)
 if err!=nil||got.DownloadWindow!=12||got.ChatDownloadWindow!=6||got.HistoryPriorityAgeSeconds!=120{t.Fatalf("settings: %+v %v",got,err)}
}

 
func TestIgnoreFailedDownloadDatabase(t *testing.T){
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
 pool,err:=pgxpool.New(ctx,url);if err!=nil{t.Fatal(err)};defer pool.Close()
 root:=t.TempDir();if err=os.Chmod(root,0700);err!=nil{t.Fatal(err)}
 engine:=&backup.Engine{Pool:pool,Root:root}
 engine.Jobs,err=queue.New(pool,engine.Handlers());if err!=nil{t.Fatal(err)}
 var account,chat,remote,message,media int64
 if err=pool.QueryRow(ctx,"INSERT INTO telegram_accounts(api_id,api_hash_ciphertext,enabled) VALUES(123,decode('','hex'),true) RETURNING id").Scan(&account);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO telegram_chats(account_id,peer_kind,peer_id,title,enabled) VALUES($1,'chat',9902,'ignore-test',true) RETURNING id",account).Scan(&chat);err!=nil{t.Fatal(err)}
 remoteName:="ignore-test-"+time.Now().Format("20060102150405.000000000")
 if err=pool.QueryRow(ctx,"INSERT INTO storage_remotes(name,kind,config_ciphertext,enabled) VALUES($1,'test',decode('','hex'),true) RETURNING id",remoteName).Scan(&remote);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"INSERT INTO backup_policies(chat_id,remote_id,enabled,desired_state) VALUES($1,$2,true,'running')",chat,remote);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO messages(chat_id,telegram_message_id,sent_at) VALUES($1,1,now()) RETURNING id",chat).Scan(&message);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO media_files(message_id,attachment_key,filename,expected_bytes,state,download_enqueued) VALUES($1,'document:991','ignored.bin',3,'retry_wait',true) RETURNING id",message).Scan(&media);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"INSERT INTO media_replicas(media_id,remote_id,remote_path) VALUES($1,$2,'ignored.bin')",media,remote);err!=nil{t.Fatal(err)}
 stem:=strconv.FormatInt(media,10)
 paths:=[]string{filepath.Join(root,stem+".media"),filepath.Join(root,stem+".resume.part"),filepath.Join(root,stem+".resume.json")}
 for _,p:=range paths{if err=os.WriteFile(p,[]byte("abc"),0600);err!=nil{t.Fatal(err)}}
 r:=chi.NewRouter();(&Actions{Pool:pool,Engine:engine}).Routes(r)
 post:=func(path,body string,want int){
  t.Helper()
  req:=httptest.NewRequest(http.MethodPost,path,strings.NewReader(body)).WithContext(ctx)
  w:=httptest.NewRecorder();r.ServeHTTP(w,req)
  if w.Code!=want{t.Fatalf("%s: got %d want %d: %s",path,w.Code,want,w.Body.String())}
 }
 taskPath:="/tasks/"+stem
 post("/tasks/ignore",`{"ids":[`+stem+`],"confirm":true}`,200)
 var excluded,cancelled bool
 if err=pool.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM backup_exclusions x JOIN media_files f ON f.message_id=x.message_id WHERE f.id=$1),cancelled_at IS NOT NULL FROM media_files WHERE id=$1`,media).Scan(&excluded,&cancelled);err!=nil||!excluded||!cancelled{t.Fatalf("exclusion not durable: excluded=%v cancelled=%v err=%v",excluded,cancelled,err)}
 post(taskPath+"/retry","",409)
 if err=engine.Cleanup(ctx,queue.CleanupArgs{MediaID:media});err!=nil{t.Fatal(err)}
 for _,p:=range paths{if _,err=os.Stat(p);!os.IsNotExist(err){t.Fatalf("excluded staging file remains: %s (%v)",p,err)}}
 if _,err=pool.Exec(ctx,"UPDATE river_job SET state='completed',finalized_at=now() WHERE kind='media_cleanup' AND args->>'media_id'=$1",stem);err!=nil{t.Fatal(err)}
 post(taskPath+"/unignore",`{"confirm":true}`,200)
 if err=pool.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM backup_exclusions x JOIN media_files f ON f.message_id=x.message_id WHERE f.id=$1),cancelled_at IS NOT NULL FROM media_files WHERE id=$1`,media).Scan(&excluded,&cancelled);err!=nil||excluded||!cancelled{t.Fatalf("unignore unexpectedly resumed task: excluded=%v cancelled=%v err=%v",excluded,cancelled,err)}
}
