package backup

import(
 "context"
 "errors"
 "crypto/sha256"
 "encoding/hex"
 "io"
 "os"
 "path"
 "strings"
 "testing"
 "time"

 "github.com/gotd/td/tg"
 "github.com/gotd/td/telegram/updates"
 "github.com/hctty27/telegram-backup/internal/disk"
 "github.com/hctty27/telegram-backup/internal/queue"
 "github.com/hctty27/telegram-backup/internal/storage"
 tgservice "github.com/hctty27/telegram-backup/internal/telegram"
 "github.com/jackc/pgx/v5/pgxpool"
 "github.com/riverqueue/river"
)

type sourceStub struct{}
func(sourceStub)ReadPage(_ context.Context,_ int64,_ tg.InputPeerClass,min,before int)(tgservice.Page,error){
 if min>=42{return tgservice.Page{Complete:true},nil}
 return tgservice.Page{Media:[]tgservice.Media{{MessageID:42,Date:time.Unix(1700000000,0),Key:"document:123",Name:"test.mp4",MIME:"video/mp4",Size:3}},First:42,Last:42,Count:1,Complete:true},nil
}
func(sourceStub)Fetch(_ context.Context,_ int64,_ tg.InputPeerClass,_ int,_ string,_ int64,_ int64,w io.Writer)error{_,err:=io.WriteString(w,"abc");return err}
type rescanRaceSource struct{
 sourceStub
 beforeReturn func() error
}
func(s rescanRaceSource)ReadPage(ctx context.Context,account int64,peer tg.InputPeerClass,min,before int)(tgservice.Page,error){
 page,err:=s.sourceStub.ReadPage(ctx,account,peer,min,before)
 if err==nil{err=s.beforeReturn()}
 return page,err
}
type cloudStub struct{}
func(cloudStub)TestRemote(context.Context,string)error{return nil}
func(cloudStub)UploadVerified(_ context.Context,p,_,_ string)(storage.Verified,error){
 b,err:=os.ReadFile(p);if err!=nil{return storage.Verified{},err}
 h:=sha256.Sum256(b)
 return storage.Verified{ID:"test-object",Bytes:int64(len(b)),SHA256:hex.EncodeToString(h[:])},nil
}
func TestHistoryWatermarks(t *testing.T){
 for _,tc:=range []struct{held bool;n int64;want bool}{{false,499,false},{false,500,true},{true,201,true},{true,200,false},{false,200,false}}{
  if got:=historyWait(tc.held,tc.n);got!=tc.want{t.Fatalf("held=%v pending=%d got=%v want=%v",tc.held,tc.n,got,tc.want)}
 }
}
func TestSafeName(t *testing.T){
 for _,input:=range []string{"../../abc.mp4","a\\b.mp4","..","a:b","a\x00b"}{
  name:=safeName(input)
  if name==""||name==".."||strings.ContainsAny(name,"/\\:\x00"){t.Fatalf("unsafe name %q",name)}
 }
}
// Run only with an explicitly provisioned disposable integration database.
func TestDurablePipeline(t *testing.T){
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
 pool,err:=pgxpool.New(ctx,url);if err!=nil{t.Fatal(err)};defer pool.Close()
 root:=t.TempDir();if err=os.Chmod(root,0700);err!=nil{t.Fatal(err)}
 quota,err:=disk.New(100,0,func()(disk.Usage,error){return disk.Usage{Free:100},nil});if err!=nil{t.Fatal(err)}
 e:=&Engine{Pool:pool,Telegram:sourceStub{},Cloud:cloudStub{},Quota:quota,Root:root,MaxFile:100}
 jobs,err:=queue.New(pool,e.Handlers());if err!=nil{t.Fatal(err)};e.Jobs=jobs
 var account,chat,remote,media,replica int64
 if err=pool.QueryRow(ctx,"INSERT INTO telegram_accounts(api_id,api_hash_ciphertext,enabled) VALUES(123,decode('','hex'),true) RETURNING id").Scan(&account);err!=nil{t.Fatal(err)}
 store:=&tgservice.UpdateStore{Pool:pool,AccountID:account}
 if _,found,err:=store.GetState(ctx,123);err!=nil||found{t.Fatalf("unexpected stored state %v %v",found,err)}
 if err=store.SetState(ctx,123,updates.State{Pts:1,Qts:2,Date:3,Seq:4});err!=nil{t.Fatal(err)}
 if err=store.SetPts(ctx,123,9);err!=nil{t.Fatal(err)}
 if err=store.SetDateSeq(ctx,123,5,6);err!=nil{t.Fatal(err)}
 if v,found,err:=store.GetState(ctx,123);err!=nil||!found||v.Pts!=9||v.Qts!=2||v.Date!=5||v.Seq!=6{t.Fatalf("state=%+v found=%v err=%v",v,found,err)}
 if err=store.SetChannelPts(ctx,123,100,42);err!=nil{t.Fatal(err)}
 if err=store.SetChannelAccessHash(ctx,123,100,456);err!=nil{t.Fatal(err)}
 if err=store.ForEachChannels(ctx,123,func(ctx context.Context,id int64,pts int)error{if id!=100||pts!=42{t.Fatal("wrong channel state")};return nil});err!=nil{t.Fatal(err)}
 if err=store.SetUserAccessHash(ctx,123,200,789);err!=nil{t.Fatal(err)}
 if h,found,err:=store.GetUserAccessHash(ctx,123,200);err!=nil||!found||h!=789{t.Fatalf("user hash=%d found=%v err=%v",h,found,err)}
 if err=pool.QueryRow(ctx,"INSERT INTO telegram_chats(account_id,peer_kind,peer_id,title,enabled) VALUES($1,'chat',100,'test',true) RETURNING id",account).Scan(&chat);err!=nil{t.Fatal(err)}
 name:="integration-"+time.Now().Format("20060102150405.000000000")
 if err=pool.QueryRow(ctx,"INSERT INTO storage_remotes(name,kind,config_ciphertext,enabled) VALUES($1,'test',decode('','hex'),true) RETURNING id",name).Scan(&remote);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"INSERT INTO backup_policies(chat_id,remote_id,enabled,desired_state) VALUES($1,$2,true,'running')",chat,remote);err!=nil{t.Fatal(err)}
 if err=e.Schedule(ctx);err!=nil{t.Fatal(err)}
 // Fill durable history backlog, then prove that a scan can defer without
 // calling the source. The cursor must not move while capacity is exhausted.
 if _,err=pool.Exec(ctx,`WITH inserted AS (
  INSERT INTO messages(chat_id,telegram_message_id,sent_at) SELECT $1,n,now() FROM generate_series(1000,1499) n RETURNING id
 ) INSERT INTO media_files(message_id,attachment_key,filename,expected_bytes)
 SELECT id,'document:backpressure','fixture.bin',3 FROM inserted`,chat);err!=nil{t.Fatal(err)}
 e.Telegram=rescanRaceSource{beforeReturn:func()error{t.Fatal("backpressured scan called Telegram");return nil}}
 if err=e.Sync(ctx,queue.SyncArgs{ChatID:chat});err!=nil{t.Fatal(err)}
 var held bool;var cursor int64
 if err=pool.QueryRow(ctx,"SELECT history_backpressured,coalesce(history_before_id,0) FROM sync_checkpoints WHERE chat_id=$1",chat).Scan(&held,&cursor);err!=nil||!held||cursor!=0{t.Fatalf("backpressure: held=%v cursor=%d err=%v",held,cursor,err)}
 if _,err=pool.Exec(ctx,`DELETE FROM media_files f USING messages m WHERE f.message_id=m.id AND m.chat_id=$1 AND m.telegram_message_id BETWEEN 1000 AND 1499`,chat);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"DELETE FROM messages WHERE chat_id=$1 AND telegram_message_id BETWEEN 1000 AND 1499",chat);err!=nil{t.Fatal(err)}
 e.Telegram=sourceStub{}
 event:=tgservice.LiveEvent{AccountID:account,PeerKind:"chat",PeerID:100,Media:tgservice.Media{MessageID:42,Date:time.Unix(1700000000,0),Key:"document:123",Name:"test.mp4",MIME:"video/mp4",Size:3}}
 if err=e.IngestLive(ctx,event);err!=nil{t.Fatal(err)}
 if err=e.IngestLive(ctx,event);err!=nil{t.Fatal(err)}
 var high int64
 if err=pool.QueryRow(ctx,"SELECT incremental_high_water FROM sync_checkpoints WHERE chat_id=$1",chat).Scan(&high);err!=nil||high!=0{t.Fatalf("live event moved history cursor: %d %v",high,err)}
 ignored:=event;ignored.PeerID=999
 if err=e.IngestLive(ctx,ignored);err!=nil{t.Fatal(err)}
 if err=e.Sync(ctx,queue.SyncArgs{ChatID:chat});err!=nil{t.Fatal(err)}
 if err=e.Sync(ctx,queue.SyncArgs{ChatID:chat});err!=nil{t.Fatal(err)}
 var count int
 if err=pool.QueryRow(ctx,"SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id WHERE m.chat_id=$1",chat).Scan(&count);err!=nil||count!=1{t.Fatalf("media dedup: count=%d err=%v",count,err)}
 if err=pool.QueryRow(ctx,"SELECT f.id,p.id FROM media_files f JOIN messages m ON m.id=f.message_id JOIN media_replicas p ON p.media_id=f.id WHERE m.chat_id=$1",chat).Scan(&media,&replica);err!=nil{t.Fatal(err)}
 // The committed counter counts traversal, not subsequent incremental polls.
 var scanned int64
 if err=pool.QueryRow(ctx,"SELECT history_scanned_messages FROM sync_checkpoints WHERE chat_id=$1",chat).Scan(&scanned);err!=nil||scanned!=1{t.Fatalf("history count=%d: %v",scanned,err)}
 // Simulate an administrator rescan while an old scan is in flight.
 // The generation fence also works if cursor values happen to be identical.
 e.Telegram=rescanRaceSource{beforeReturn:func()error{
  _,err:=pool.Exec(ctx,"UPDATE sync_checkpoints SET scan_generation=scan_generation+1,incremental_high_water=0,history_before_id=NULL,scan_high_water=0,history_complete=false,history_scanned_messages=0,next_scan_at=now() WHERE chat_id=$1",chat)
  return err
 }}
 if err=e.Sync(ctx,queue.SyncArgs{ChatID:chat});err!=nil{t.Fatal(err)}
 var complete bool
 if err=pool.QueryRow(ctx,"SELECT history_complete,history_scanned_messages,incremental_high_water FROM sync_checkpoints WHERE chat_id=$1",chat).Scan(&complete,&scanned,&high);err!=nil||complete||scanned!=0||high!=0{t.Fatalf("stale scan committed: complete=%v count=%d high=%d err=%v",complete,scanned,high,err)}
 e.Telegram=sourceStub{}
 if err=e.Sync(ctx,queue.SyncArgs{ChatID:chat});err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id WHERE m.chat_id=$1",chat).Scan(&count);err!=nil||count!=1{t.Fatalf("rescan duplicated media: %d %v",count,err)}
 // A cancelled discovery remains deduplicated and cannot be admitted or downloaded.
 if _,err=pool.Exec(ctx,"UPDATE media_files SET cancelled_at=now() WHERE id=$1",media);err!=nil{t.Fatal(err)}
 if err=e.IngestLive(ctx,event);err!=nil{t.Fatal(err)}
 if err=e.Schedule(ctx);err!=nil{t.Fatal(err)}
 if err=e.Download(ctx,queue.DownloadArgs{MediaID:media});err==nil{t.Fatal("cancelled worker must return cancellation")}
 if err=e.recordTransferFailure(ctx,media,"download",context.DeadlineExceeded);err==nil{t.Fatal("diagnostic returned success")}
 var logged int
 if err=pool.QueryRow(ctx,"SELECT count(*) FROM transfer_error_history WHERE media_id=$1",media).Scan(&logged);err!=nil||logged!=0{t.Fatalf("cancelled task recorded stale failure: %d %v",logged,err)}
 var cancelledAdmitted bool;var cancelledState string
 if err=pool.QueryRow(ctx,"SELECT download_enqueued,state FROM media_files WHERE id=$1",media).Scan(&cancelledAdmitted,&cancelledState);err!=nil||cancelledAdmitted||cancelledState!="discovered"{t.Fatalf("cancelled discovery advanced: %v %s %v",cancelledAdmitted,cancelledState,err)}
 stats,err:=e.ChatQueueStats(ctx,chat);if err!=nil||stats.Cancelled!=1||stats.WaitingDownload!=0||stats.PendingBytes!=0{t.Fatalf("cancelled stats: %+v %v",stats,err)}
 if _,err=pool.Exec(ctx,"UPDATE media_files SET cancelled_at=NULL WHERE id=$1",media);err!=nil{t.Fatal(err)}
 if err=e.recordTransferFailure(ctx,media,"download",context.DeadlineExceeded);err==nil{t.Fatal("diagnostic returned success")}
 var diagnostic string
 if err=pool.QueryRow(ctx,"SELECT diagnostic FROM transfer_error_history WHERE media_id=$1 AND stage='download' ORDER BY id DESC LIMIT 1",media).Scan(&diagnostic);err!=nil||!strings.Contains(diagnostic,"TIMEOUT"){t.Fatalf("durable failure: %q %v",diagnostic,err)}
 if _,err=pool.Exec(ctx,"UPDATE backup_policies SET download_enabled=false,desired_state='legacy_partial' WHERE chat_id=$1",chat);err!=nil{t.Fatal(err)}
 if err=e.Schedule(ctx);err!=nil{t.Fatal(err)}
 var admitted bool
 if err=pool.QueryRow(ctx,"SELECT download_enqueued FROM media_files WHERE id=$1",media).Scan(&admitted);err!=nil||admitted{t.Fatalf("paused admission: %v %v",admitted,err)}
 if err=e.Download(ctx,queue.DownloadArgs{MediaID:media});err==nil{t.Fatal("paused download did not snooze")}
 if _,err=pool.Exec(ctx,"UPDATE backup_policies SET download_enabled=true,desired_state='running' WHERE chat_id=$1",chat);err!=nil{t.Fatal(err)}
 if err=e.Schedule(ctx);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"SELECT download_enqueued FROM media_files WHERE id=$1",media).Scan(&admitted);err!=nil||!admitted{t.Fatalf("resume admission: %v %v",admitted,err)}
 // A source identity mismatch is terminal to automatic retries, not a
 // user cancellation. The durable stage remains eligible for manual retry.
 var terminal *river.JobCancelError
 if failure:=e.recordTransferFailure(ctx,media,"download",tgservice.ErrSourceMediaChanged);!errors.As(failure,&terminal){t.Fatalf("expected terminal source error: %v",failure)}
 var operatorCancelled bool
 if err=pool.QueryRow(ctx,"SELECT cancelled_at IS NOT NULL,coalesce(last_error,'') FROM media_files WHERE id=$1",media).Scan(&operatorCancelled,&diagnostic);err!=nil||operatorCancelled||!strings.Contains(diagnostic,"SOURCE_MEDIA_CHANGED"){t.Fatalf("source error state: cancelled=%v error=%s err=%v",operatorCancelled,diagnostic,err)}
 if err=e.Download(ctx,queue.DownloadArgs{MediaID:media});err!=nil{t.Fatal(err)}
 var local,state string
 if err=pool.QueryRow(ctx,"SELECT local_path,state FROM media_files WHERE id=$1",media).Scan(&local,&state);err!=nil||state!="downloaded"{t.Fatalf("staging: %s %v",state,err)}
 if _,err=pool.Exec(ctx,"UPDATE media_files SET cancelled_at=now() WHERE id=$1",media);err!=nil{t.Fatal(err)}
 if err=e.Upload(ctx,queue.UploadArgs{ReplicaID:replica});err==nil{t.Fatal("cancelled upload must return cancellation")}
 if _,err=pool.Exec(ctx,"UPDATE media_files SET cancelled_at=NULL WHERE id=$1",media);err!=nil{t.Fatal(err)}
 if err=e.Cleanup(ctx,queue.CleanupArgs{MediaID:media});err!=nil{t.Fatal(err)}
 if _,err=os.Stat(local);err!=nil{t.Fatal("unverified local file deleted")}
 if _,err=pool.Exec(ctx,"UPDATE backup_policies SET upload_enabled=false,desired_state='legacy_partial' WHERE chat_id=$1",chat);err!=nil{t.Fatal(err)}
 if err=e.Upload(ctx,queue.UploadArgs{ReplicaID:replica});err==nil{t.Fatal("paused upload did not snooze")}
 if _,err=pool.Exec(ctx,"UPDATE backup_policies SET upload_enabled=true,desired_state='running' WHERE chat_id=$1",chat);err!=nil{t.Fatal(err)}
 if err=e.Upload(ctx,queue.UploadArgs{ReplicaID:replica});err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"SELECT state FROM media_files WHERE id=$1",media).Scan(&state);err!=nil||state!="cleanup_pending"{t.Fatalf("verify: %s %v",state,err)}
 if err=e.Cleanup(ctx,queue.CleanupArgs{MediaID:media});err!=nil{t.Fatal(err)}
 if err=e.Cleanup(ctx,queue.CleanupArgs{MediaID:media});err!=nil{t.Fatal(err)}
 if _,err=os.Stat(local);!os.IsNotExist(err){t.Fatal("local file not removed after verification")}
 if err=pool.QueryRow(ctx,"SELECT state FROM media_files WHERE id=$1",media).Scan(&state);err!=nil||state!="completed"{t.Fatalf("cleanup: %s %v",state,err)}
 if err=e.recordTransferFailure(ctx,media,"upload",context.DeadlineExceeded);err==nil{t.Fatal("diagnostic returned success")}
 if err=pool.QueryRow(ctx,"SELECT count(*) FROM transfer_error_history WHERE media_id=$1",media).Scan(&logged);err!=nil||logged!=2{t.Fatalf("completed task recorded stale failure: %d %v",logged,err)}
 // Discover an album across two transactions and midnight, after labels change.
 album:=event;album.Media.MessageID=43;album.Media.GroupedID=900;album.Media.Date=time.Date(2026,11,28,15,59,59,0,time.UTC)
 if err=e.IngestLive(ctx,album);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"UPDATE telegram_chats SET title='renamed' WHERE id=$1",chat);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"UPDATE telegram_accounts SET display_name='renamed' WHERE id=$1",account);err!=nil{t.Fatal(err)}
 album.Media.MessageID=44;album.Media.Date=album.Media.Date.Add(2*time.Second)
 if err=e.IngestLive(ctx,album);err!=nil{t.Fatal(err)}
 if err=e.IngestLive(ctx,album);err!=nil{t.Fatal(err)}
 var first,second string
 query:=`SELECT p.remote_path FROM media_replicas p JOIN media_files f ON f.id=p.media_id JOIN messages m ON m.id=f.message_id WHERE m.chat_id=$1 AND m.telegram_message_id=$2`
 if err=pool.QueryRow(ctx,query,chat,43).Scan(&first);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,query,chat,44).Scan(&second);err!=nil{t.Fatal(err)}
 if path.Dir(first)!=path.Dir(second)||!strings.Contains(first,"/2026-11-28/235959_album_900/")||first==second||strings.Contains(second,"renamed"){t.Fatalf("album paths: %q %q",first,second)}
 // An older photo variant must not be archived again after the selector upgrade.
 photo:=event
 photo.Media.MessageID=45
 photo.Media.Key="photo:123:s"
 photo.Media.Name="photo.jpg"
 photo.Media.MIME="image/jpeg"
 if err=e.IngestLive(ctx,photo);err!=nil{t.Fatal(err)}
 photo.Media.Key="photo:123:y"
 if err=e.IngestLive(ctx,photo);err!=nil{t.Fatal(err)}
 var key string
 if err=pool.QueryRow(ctx,"SELECT count(*),min(f.attachment_key) FROM media_files f JOIN messages m ON m.id=f.message_id WHERE m.chat_id=$1 AND m.telegram_message_id=45",chat).Scan(&count,&key);err!=nil||count!=1||key!="photo:123:s"{t.Fatalf("legacy photo dedup: count=%d key=%q err=%v",count,key,err)}
 // Existing policy is unchanged; create two scoped policies with explicit boundaries.
 for _,tc:=range []struct{kind string;peer,high,before int64;want int64}{{"new",101,42,0,43},{"history",102,0,43,42}}{
  var scopedChat int64
  if err=pool.QueryRow(ctx,"INSERT INTO telegram_chats(account_id,peer_kind,peer_id,title,enabled) VALUES($1,'chat',$2,'scoped',true) RETURNING id",account,tc.peer).Scan(&scopedChat);err!=nil{t.Fatal(err)}
  if _,err=pool.Exec(ctx,"INSERT INTO backup_policies(chat_id,remote_id,enabled,backup_mode,boundary_message_id,media_mask,desired_state) VALUES($1,$2,true,$3,42,2,'running')",scopedChat,remote,tc.kind);err!=nil{t.Fatal(err)}
  if _,err=pool.Exec(ctx,"INSERT INTO sync_checkpoints(chat_id,incremental_high_water,history_before_id) VALUES($1,$2,nullif($3::bigint,0))",scopedChat,tc.high,tc.before);err!=nil{t.Fatal(err)}
  live:=event;live.PeerID=tc.peer
  for _,id:=range []int{42,43}{live.Media.MessageID=id;if err=e.IngestLive(ctx,live);err!=nil{t.Fatal(err)}}
  live.Media.MessageID=44;live.Media.MIME="image/jpeg";live.Media.Key="photo:123:y"
  if err=e.IngestLive(ctx,live);err!=nil{t.Fatal(err)}
  if err=e.Sync(ctx,queue.SyncArgs{ChatID:scopedChat});err!=nil{t.Fatal(err)}
  var n int;var got int64
  if err=pool.QueryRow(ctx,"SELECT count(*),coalesce(min(m.telegram_message_id),0) FROM media_files f JOIN messages m ON m.id=f.message_id WHERE m.chat_id=$1",scopedChat).Scan(&n,&got);err!=nil||n!=1||got!=tc.want{t.Fatalf("scope %s count=%d id=%d err=%v",tc.kind,n,got,err)}
  var liveSource bool
  if err=pool.QueryRow(ctx,"SELECT f.discovered_live FROM media_files f JOIN messages m ON m.id=f.message_id WHERE m.chat_id=$1",scopedChat).Scan(&liveSource);err!=nil||liveSource!=(tc.kind=="new"){t.Fatalf("discovery source %s: %v %v",tc.kind,liveSource,err)}
  if tc.kind=="history"{
   var complete bool
   if err=pool.QueryRow(ctx,"SELECT history_complete FROM sync_checkpoints WHERE chat_id=$1",scopedChat).Scan(&complete);err!=nil||!complete{t.Fatalf("historical scan incomplete: %v %v",complete,err)}
   if err=e.Sync(ctx,queue.SyncArgs{ChatID:scopedChat});err!=nil{t.Fatal(err)}
  }
 }

}

func TestBackupScopeFilters(t *testing.T){
 for _,tc:=range []struct{mode string;id int;mime,key string;mask int;want bool}{
  {"all",1,"video/mp4","document:1",31,true},
  {"new",42,"video/mp4","document:1",2,false},
  {"new",43,"VIDEO/MP4; x=y","document:1",2,true},
  {"history",42,"video/mp4","document:1",2,true},
  {"history",43,"video/mp4","document:1",2,false},
  {"history",1,"image/jpeg","photo:1:y",2,false},
  {"all",1,"","document:1",8,true},
  {"all",1,"audio/ogg","document:1",4,true},
  {"all",1,"image/png","document:1",1,true},
  {"all",1,"application/zip","document:1",8,true},
  {"all",1,"model/gltf+json","document:1",16,true},
 }{
  if got:=scopeAllows(tc.mode,42,tc.mask,tgservice.Media{MessageID:tc.id,MIME:tc.mime,Key:tc.key});got!=tc.want{t.Fatalf("scope %+v got %v",tc,got)}
 }
}

 
func TestExclusionKey(t *testing.T){
 if got:=ExclusionKey("document:123");got!="document:123"{t.Fatalf("document key changed: %q",got)}
 if got:=ExclusionKey("photo:456:y");got!="photo:456:"{t.Fatalf("photo variant was not normalized: %q",got)}
}

func TestIngestSkipsExcludedMedia(t *testing.T){
 url:=os.Getenv("TGB_INTEGRATION_DATABASE_URL")
 if url==""{t.Skip("disposable integration database not configured")}
 ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
 pool,err:=pgxpool.New(ctx,url);if err!=nil{t.Fatal(err)};defer pool.Close()
 var account,chat,remote,message int64
 if err=pool.QueryRow(ctx,"INSERT INTO telegram_accounts(api_id,api_hash_ciphertext,enabled) VALUES(123,decode('','hex'),true) RETURNING id").Scan(&account);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO telegram_chats(account_id,peer_kind,peer_id,title,enabled) VALUES($1,'chat',9901,'exclusion-test',true) RETURNING id",account).Scan(&chat);err!=nil{t.Fatal(err)}
 remoteName:="exclusion-test-"+time.Now().Format("20060102150405.000000000")
 if err=pool.QueryRow(ctx,"INSERT INTO storage_remotes(name,kind,config_ciphertext,enabled) VALUES($1,'test',decode('','hex'),true) RETURNING id",remoteName).Scan(&remote);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"INSERT INTO backup_policies(chat_id,remote_id,enabled,desired_state) VALUES($1,$2,true,'running')",chat,remote);err!=nil{t.Fatal(err)}
 if err=pool.QueryRow(ctx,"INSERT INTO messages(chat_id,telegram_message_id,sent_at) VALUES($1,42,now()) RETURNING id",chat).Scan(&message);err!=nil{t.Fatal(err)}
 if _,err=pool.Exec(ctx,"INSERT INTO backup_exclusions(message_id,attachment_key,reason) VALUES($1,'document:55','user')",message);err!=nil{t.Fatal(err)}
 engine:=&Engine{Pool:pool}
 event:=tgservice.LiveEvent{AccountID:account,PeerKind:"chat",PeerID:9901,Media:tgservice.Media{
  MessageID:42,Date:time.Now(),Key:"document:55",Name:"ignored.mp4",MIME:"video/mp4",Size:3,
 }}
 if err=engine.IngestLive(ctx,event);err!=nil{t.Fatal(err)}
 var count int
 if err=pool.QueryRow(ctx,"SELECT count(*) FROM media_files WHERE message_id=$1",message).Scan(&count);err!=nil||count!=0{t.Fatalf("excluded media was rediscovered: count=%d err=%v",count,err)}
}
