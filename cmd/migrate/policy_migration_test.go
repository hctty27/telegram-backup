package main

import (
 "context"
 "fmt"
 "os"
 "testing"
 "time"

 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/stdlib"
 "github.com/pressly/goose/v3"
)

// Run against a disposable integration database, using an isolated schema.
// No live application tables or River jobs are modified.
func TestPolicyMigrationRoundTrip(t *testing.T) {
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 ctx,cancel:=context.WithTimeout(context.Background(),2*time.Minute);defer cancel()
 cfg,err:=pgx.ParseConfig(url);if err!=nil{t.Fatal(err)}
 admin:=stdlib.OpenDB(*cfg);defer admin.Close()
 schema:=fmt.Sprintf("tgb_migration_%d",time.Now().UnixNano())
 quoted:=pgx.Identifier{schema}.Sanitize()
 if _,err=admin.ExecContext(ctx,"CREATE SCHEMA "+quoted);err!=nil{t.Fatal(err)}
 defer func(){
  cleanup,stop:=context.WithTimeout(context.Background(),10*time.Second);defer stop()
  if _,err:=admin.ExecContext(cleanup,"DROP SCHEMA "+quoted+" CASCADE");err!=nil{t.Error(err)}
 }()
 cfg.RuntimeParams["search_path"]=schema
 db:=stdlib.OpenDB(*cfg);defer db.Close()
 if err=goose.SetDialect("postgres");err!=nil{t.Fatal(err)}
 dir:="../../migrations"
 if err=goose.UpToContext(ctx,db,dir,7);err!=nil{t.Fatal(err)}
 var account,remote int64
 if err=db.QueryRowContext(ctx,"INSERT INTO telegram_accounts(api_id,api_hash_ciphertext,enabled) VALUES(123,decode('','hex'),true) RETURNING id").Scan(&account);err!=nil{t.Fatal(err)}
 if err=db.QueryRowContext(ctx,"INSERT INTO storage_remotes(name,kind,config_ciphertext,enabled) VALUES('migration','test',decode('','hex'),true) RETURNING id").Scan(&remote);err!=nil{t.Fatal(err)}
 type fixture struct{chat int64; scan,download,upload bool; want string}
 var fixtures []fixture
 for mask:=0;mask<8;mask++{
  f:=fixture{scan:mask&4!=0,download:mask&2!=0,upload:mask&1!=0,want:"legacy_partial"}
  if mask==0{f.want="paused"}else if mask==7{f.want="running"}
  if err=db.QueryRowContext(ctx,"INSERT INTO telegram_chats(account_id,peer_kind,peer_id,enabled) VALUES($1,'chat',$2,$3) RETURNING id",account,mask+1,f.scan).Scan(&f.chat);err!=nil{t.Fatal(err)}
  if _,err=db.ExecContext(ctx,"INSERT INTO backup_policies(chat_id,remote_id,enabled,download_enabled,upload_enabled) VALUES($1,$2,$3,$4,$5)",f.chat,remote,f.scan,f.download,f.upload);err!=nil{t.Fatal(err)}
  if _,err=db.ExecContext(ctx,"INSERT INTO sync_checkpoints(chat_id,incremental_high_water,history_before_id) VALUES($1,42,17)",f.chat);err!=nil{t.Fatal(err)}
  fixtures=append(fixtures,f)
 }
 check:=func(withState bool){
  t.Helper()
  for _,f:=range fixtures{
   var scan,download,upload bool
   var high,before int64
   var desired string
   if withState{
    err=db.QueryRowContext(ctx,"SELECT enabled,download_enabled,upload_enabled,desired_state FROM backup_policies WHERE chat_id=$1",f.chat).Scan(&scan,&download,&upload,&desired)
   }else{
    err=db.QueryRowContext(ctx,"SELECT enabled,download_enabled,upload_enabled FROM backup_policies WHERE chat_id=$1",f.chat).Scan(&scan,&download,&upload)
   }
   if err!=nil||scan!=f.scan||download!=f.download||upload!=f.upload||(withState&&desired!=f.want){t.Fatalf("policy %+v changed: %v %v %v %s %v",f,scan,download,upload,desired,err)}
   if err=db.QueryRowContext(ctx,"SELECT incremental_high_water,history_before_id FROM sync_checkpoints WHERE chat_id=$1",f.chat).Scan(&high,&before);err!=nil||high!=42||before!=17{t.Fatalf("cursor changed: %d %d %v",high,before,err)}
  }
 }
 // Exercise a stopped strategy created by the previous migration as well.
 if err=goose.UpToContext(ctx,db,dir,11);err!=nil{t.Fatal(err)}
 check(true)
 stopped:=fixtures[0].chat
 if _,err=db.ExecContext(ctx,"UPDATE backup_policies SET stopped_at=now() WHERE chat_id=$1",stopped);err!=nil{t.Fatal(err)}
 fixtures[0].want="stopped"
 if err=goose.UpToContext(ctx,db,dir,12);err!=nil{t.Fatal(err)}
 check(true)
 if _,err=db.ExecContext(ctx,"UPDATE backup_policies SET desired_state='running' WHERE chat_id=$1",fixtures[0].chat);err==nil{t.Fatal("inconsistent state accepted")}
 if err=goose.DownToContext(ctx,db,dir,11);err!=nil{t.Fatal(err)}
 check(true)
 if err=goose.UpToContext(ctx,db,dir,12);err!=nil{t.Fatal(err)}
 check(true)
 // A rollback across cancellation support must refuse to lose a stop.
 if err=goose.DownToContext(ctx,db,dir,7);err==nil{t.Fatal("rollback discarded a stopped policy")}
 // DownTo commits each migration separately: return to latest before
 // normalizing the stopped policy and repeating the safe round trip.
 if err=goose.UpToContext(ctx,db,dir,12);err!=nil{t.Fatal(err)}
 check(true)
 if _,err=db.ExecContext(ctx,"UPDATE backup_policies SET stopped_at=NULL,desired_state='paused' WHERE chat_id=$1",stopped);err!=nil{t.Fatal(err)}
 fixtures[0].want="paused"
 if err=goose.DownToContext(ctx,db,dir,7);err!=nil{t.Fatal(err)}
 check(false)
 if err=goose.UpToContext(ctx,db,dir,12);err!=nil{t.Fatal(err)}
 check(true)
 // Exercise upgrades from the last schema before the new recovery fields,
 // including preservation of existing media and history checkpoints.
 if err=goose.UpToContext(ctx,db,dir,19);err!=nil{t.Fatal(err)}
 previous,err:=goose.GetDBVersionContext(ctx,db);if err!=nil{t.Fatal(err)}
 var message,media int64
 if err=db.QueryRowContext(ctx,"INSERT INTO messages(chat_id,telegram_message_id,sent_at) VALUES($1,99,now()) RETURNING id",fixtures[7].chat).Scan(&message);err!=nil{t.Fatal(err)}
 if err=db.QueryRowContext(ctx,"INSERT INTO media_files(message_id,attachment_key,filename,expected_bytes) VALUES($1,'document:upgrade','fixture.bin',3) RETURNING id",message).Scan(&media);err!=nil{t.Fatal(err)}
 checkRecovery:=func(){
  t.Helper()
  check(true)
  var auth,ready bool
  var failures,level,storageLevel int
  if err=db.QueryRowContext(ctx,"SELECT auth_required,network_wait_until<=now(),network_failures,network_backoff_level FROM telegram_accounts WHERE id=$1",account).Scan(&auth,&ready,&failures,&level);err!=nil||auth||!ready||failures!=0||level!=0{t.Fatalf("account recovery defaults: %v %v %d %d %v",auth,ready,failures,level,err)}
  if err=db.QueryRowContext(ctx,"SELECT cooldown_until<=now() AND cooldown_code='',cooldown_level FROM storage_remotes WHERE id=$1",remote).Scan(&ready,&storageLevel);err!=nil||!ready||storageLevel!=0{t.Fatalf("remote defaults: %v %d %v",ready,storageLevel,err)}
  var generation,scanned int64
  if err=db.QueryRowContext(ctx,"SELECT scan_generation,history_scanned_messages FROM sync_checkpoints WHERE chat_id=$1",fixtures[7].chat).Scan(&generation,&scanned);err!=nil||generation!=0||scanned!=0{t.Fatalf("scan defaults: %d %d %v",generation,scanned,err)}
  var filename string
  if err=db.QueryRowContext(ctx,"SELECT filename FROM media_files WHERE id=$1",media).Scan(&filename);err!=nil||filename!="fixture.bin"{t.Fatalf("media lost: %q %v",filename,err)}
 }
 if err=goose.UpToContext(ctx,db,dir,25);err!=nil{t.Fatal(err)}
 checkRecovery()
 if _,err=db.ExecContext(ctx,"INSERT INTO transfer_error_history(media_id,stage,diagnostic) VALUES($1,'download','TIMEOUT')",media);err!=nil{t.Fatal(err)}
 if _,err=db.ExecContext(ctx,"UPDATE telegram_accounts SET network_backoff_level=6 WHERE id=$1",account);err==nil{t.Fatal("invalid recovery level accepted")}
 if err=goose.DownToContext(ctx,db,dir,previous);err!=nil{t.Fatal(err)}
 check(true)
 if err=goose.UpToContext(ctx,db,dir,25);err!=nil{t.Fatal(err)}
 checkRecovery()
}
