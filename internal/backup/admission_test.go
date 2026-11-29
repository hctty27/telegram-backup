package backup

import (
 "context"
 "os"
 "testing"
 "time"

 "github.com/hctty27/telegram-backup/internal/queue"
 "github.com/jackc/pgx/v5/pgxpool"
)

// This test rolls back its fixtures and queue inserts. The database must be
// disposable and no River workers may be started during the test.
func TestFairAdmissionDatabase(t *testing.T){
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
 pool,err:=pgxpool.New(ctx,url);if err!=nil{t.Fatal(err)};defer pool.Close()
 e:=&Engine{Pool:pool}
 e.Jobs,err=queue.New(pool,e.Handlers());if err!=nil{t.Fatal(err)}
 tx,err:=pool.Begin(ctx);if err!=nil{t.Fatal(err)};defer tx.Rollback(context.Background())
 // Isolate the test from other integration cases without modifying their
 // committed state or the database outside this transaction.
 if _,err=tx.Exec(ctx,"UPDATE backup_policies SET enabled=false,download_enabled=false,upload_enabled=false,stopped_at=NULL,desired_state='paused'");err!=nil{t.Fatal(err)}
 if _,err=tx.Exec(ctx,`INSERT INTO system_settings(key,value) VALUES('download_admission','{"download_window":4,"chat_download_window":2,"history_priority_age_seconds":300}'::jsonb) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`);err!=nil{t.Fatal(err)}
 var account,remote int64
 if err=tx.QueryRow(ctx,"INSERT INTO telegram_accounts(api_id,api_hash_ciphertext,enabled) VALUES(123,decode('','hex'),true) RETURNING id").Scan(&account);err!=nil{t.Fatal(err)}
 if err=tx.QueryRow(ctx,"INSERT INTO storage_remotes(name,kind,config_ciphertext,enabled) VALUES($1,'test',decode('','hex'),true) RETURNING id","fair-test-"+time.Now().Format("20060102150405.000000000")).Scan(&remote);err!=nil{t.Fatal(err)}
 var selected,rejected []int64
 for peer:=int64(1);peer<=3;peer++{
  var chat int64
  if err=tx.QueryRow(ctx,"INSERT INTO telegram_chats(account_id,peer_kind,peer_id,title,enabled) VALUES($1,'chat',$2,'fair',true) RETURNING id",account,peer).Scan(&chat);err!=nil{t.Fatal(err)}
  if _,err=tx.Exec(ctx,"INSERT INTO backup_policies(chat_id,remote_id,enabled,desired_state) VALUES($1,$2,true,'running')",chat,remote);err!=nil{t.Fatal(err)}
  for n:=1;n<=3;n++{
   var message,media int64
   if err=tx.QueryRow(ctx,"INSERT INTO messages(chat_id,telegram_message_id,sent_at) VALUES($1,$2,now()) RETURNING id",chat,n).Scan(&message);err!=nil{t.Fatal(err)}
   // n=1 is young history, n=2 aged history, n=3 live. Each
   // group's aged item precedes live; young history is last.
   age:=0;if n==2{age=600}
   if err=tx.QueryRow(ctx,`INSERT INTO media_files(message_id,attachment_key,filename,expected_bytes,discovered_live,created_at) VALUES($1,'document:1','test.bin',3,$2,now()-make_interval(secs=>$3)) RETURNING id`,message,n==3,age).Scan(&media);err!=nil{t.Fatal(err)}
   if n==2||n==3&&peer==1{selected=append(selected,media)}else{rejected=append(rejected,media)}
  }
 }
 // The cooldown is shared by all chats of this account and survives worker
 // restarts. It must block new admissions without changing discovered media.
 if _,err=tx.Exec(ctx,"UPDATE telegram_accounts SET flood_wait_until=now()+interval '1 hour' WHERE id=$1",account);err!=nil{t.Fatal(err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 var duringCooldown int
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE c.account_id=$1 AND f.download_enqueued`,account).Scan(&duringCooldown);err!=nil||duringCooldown!=0{t.Fatalf("admitted during cooldown=%d: %v",duringCooldown,err)}
 if _,err=tx.Exec(ctx,"UPDATE telegram_accounts SET flood_wait_until='-infinity',network_wait_until=now()+interval '1 minute' WHERE id=$1",account);err!=nil{t.Fatal(err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE c.account_id=$1 AND f.download_enqueued`,account).Scan(&duringCooldown);err!=nil||duringCooldown!=0{t.Fatalf("admitted during network cooldown=%d: %v",duringCooldown,err)}
 if _,err=tx.Exec(ctx,"UPDATE telegram_accounts SET network_wait_until='-infinity',auth_required=true WHERE id=$1",account);err!=nil{t.Fatal(err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE c.account_id=$1 AND f.download_enqueued`,account).Scan(&duringCooldown);err!=nil||duringCooldown!=0{t.Fatalf("admitted during authorization gate=%d: %v",duringCooldown,err)}
 if _,err=tx.Exec(ctx,"UPDATE telegram_accounts SET auth_required=false WHERE id=$1",account);err!=nil{t.Fatal(err)}
 if _,err=tx.Exec(ctx,"UPDATE storage_remotes SET cooldown_until=now()+interval '1 minute',cooldown_code='DRIVE_NETWORK' WHERE id=$1",remote);err!=nil{t.Fatal(err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE c.account_id=$1 AND f.download_enqueued`,account).Scan(&duringCooldown);err!=nil||duringCooldown!=0{t.Fatalf("admitted during destination cooldown=%d: %v",duringCooldown,err)}
 if _,err=tx.Exec(ctx,"UPDATE storage_remotes SET cooldown_until='-infinity',cooldown_code='' WHERE id=$1",remote);err!=nil{t.Fatal(err)}
 // All three chats share one recovery admission slot.
 if _,err=tx.Exec(ctx,"UPDATE telegram_accounts SET network_wait_until=now()-interval '1 second',network_failures=3,network_backoff_level=2 WHERE id=$1",account);err!=nil{t.Fatal(err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE c.account_id=$1 AND f.download_enqueued`,account).Scan(&duringCooldown);err!=nil||duringCooldown!=1{t.Fatalf("recovery admission=%d want 1: %v",duringCooldown,err)}
 if _,err=tx.Exec(ctx,"UPDATE telegram_accounts SET network_wait_until='-infinity',network_failures=0,network_backoff_level=0 WHERE id=$1",account);err!=nil{t.Fatal(err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 // Interleaving gives one slot to each group before the fourth slot
 // goes to the first group's second candidate.
 for _,tc:=range []struct{ids []int64;want bool}{{selected,true},{rejected,false}}{
  for _,id:=range tc.ids{
   var admitted bool
   if err=tx.QueryRow(ctx,"SELECT download_enqueued FROM media_files WHERE id=$1",id).Scan(&admitted);err!=nil||admitted!=tc.want{t.Fatalf("media %d admitted=%v want=%v: %v",id,admitted,tc.want,err)}
  }
 }
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 var count int
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE c.account_id=$1 AND f.download_enqueued`,account).Scan(&count);err!=nil||count!=4{t.Fatalf("global window count=%d: %v",count,err)}
 var firstChat int64
 if err=tx.QueryRow(ctx,"SELECT m.chat_id FROM media_files f JOIN messages m ON m.id=f.message_id WHERE f.id=$1",selected[0]).Scan(&firstChat);err!=nil{t.Fatal(err)}
 if room,err:=ManualDownloadRoom(ctx,tx,firstChat);err!=nil||room{t.Fatalf("manual retry bypassed full window: %v %v",room,err)}
 // Fixture only: make the first chat's two jobs future retries. They
 // still exist in River and must remain visible to backlog accounting.
 if _,err=tx.Exec(ctx,`UPDATE river_job SET state='retryable',scheduled_at=now()+interval '1 hour' WHERE kind='media_download' AND (args->>'media_id')::bigint IN ($1,$2)`,selected[0],selected[1]);err!=nil{t.Fatal(err)}
 if room,err:=ManualDownloadRoom(ctx,tx,firstChat);err!=nil||!room{t.Fatalf("future retries did not release manual window: %v %v",room,err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE c.account_id=$1 AND f.download_enqueued`,account).Scan(&count);err!=nil||count!=6{t.Fatalf("future retries must release two slots, count=%d: %v",count,err)}
 var delayed int
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM river_job WHERE kind='media_download' AND (args->>'media_id')::bigint IN ($1,$2) AND state='retryable' AND scheduled_at>now()`,selected[0],selected[1]).Scan(&delayed);err!=nil||delayed!=2{t.Fatalf("original retry jobs not retained=%d: %v",delayed,err)}
 if _,err=tx.Exec(ctx,`UPDATE river_job SET scheduled_at=now()-interval '1 second' WHERE kind='media_download' AND (args->>'media_id')::bigint IN ($1,$2)`,selected[0],selected[1]);err!=nil{t.Fatal(err)}
 if err=e.admit(ctx,tx);err!=nil{t.Fatal(err)}
 if err=tx.QueryRow(ctx,`SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE c.account_id=$1 AND f.download_enqueued`,account).Scan(&count);err!=nil||count!=6{t.Fatalf("due retries must count toward admission, count=%d: %v",count,err)}
}
