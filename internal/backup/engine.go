// Package backup coordinates the durable transfer pipeline.
package backup

import(
 "context"
 "errors"
 "fmt"
 "io"
 "os"
 "path/filepath"
 "strings"
 "time"

 "github.com/gotd/td/tg"
 "github.com/hctty27/telegram-backup/internal/disk"
 "github.com/hctty27/telegram-backup/internal/monitor"
 "github.com/hctty27/telegram-backup/internal/queue"
 "github.com/hctty27/telegram-backup/internal/storage"
 tgservice "github.com/hctty27/telegram-backup/internal/telegram"
 "github.com/hctty27/telegram-backup/internal/transfer"
 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgxpool"
 "github.com/riverqueue/river"
)

const SchedulerInterval=15*time.Second

type TelegramSource interface{
 ReadPage(context.Context,int64,tg.InputPeerClass,int,int)(tgservice.Page,error)
 Fetch(context.Context,int64,tg.InputPeerClass,int,string,int64,int64,io.Writer)error
}
type CloudStore interface{
 UploadVerified(context.Context,string,string,string)(storage.Verified,error)
 TestRemote(context.Context,string)error
}

type Engine struct{
 Pool *pgxpool.Pool
 Telegram TelegramSource
 Cloud CloudStore
 Quota *disk.Manager
 Progress *monitor.Tracker
 Root string
 MaxFile int64
 Jobs *river.Client[pgx.Tx]
}

func(e *Engine)Handlers()queue.Handlers{
 return queue.Handlers{Sync:e.Sync,Download:e.Download,Upload:e.Upload,Cleanup:e.Cleanup}
}

// Schedule creates missing checkpoints and enqueues due scans transactionally.
// One sync worker and one server owner are required; the API does not enqueue
// scans directly. Active River jobs prevent a second scan for the same chat.
func(e *Engine)Schedule(ctx context.Context)error{
 // Do not hold media locks while acquiring checkpoint locks. Discovery
 // takes the chat/checkpoint locks first; separate transactions avoid
 // an inverted lock order, with durable jobs committed at each boundary.
 // Bound log retention work; diagnostics must not block regular scheduling.
 _,_=e.Pool.Exec(ctx,`DELETE FROM transfer_error_history WHERE id IN
  (SELECT id FROM transfer_error_history WHERE created_at<now()-interval '30 days'
   ORDER BY created_at,id LIMIT 1000)`)
 if err:=e.admitDownloads(ctx);err!=nil{return err}
 tx,err:=e.Pool.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 if _,err=tx.Exec(ctx,`INSERT INTO sync_checkpoints(chat_id)
 SELECT p.chat_id FROM backup_policies p JOIN telegram_chats c ON c.id=p.chat_id
 JOIN telegram_accounts a ON a.id=c.account_id JOIN storage_remotes r ON r.id=p.remote_id
 WHERE (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.enabled) AND c.enabled AND a.enabled AND r.enabled ON CONFLICT DO NOTHING`);err!=nil{return err}
 rows,err:=tx.Query(ctx,`SELECT s.chat_id FROM sync_checkpoints s
 JOIN backup_policies p ON p.chat_id=s.chat_id JOIN telegram_chats c ON c.id=s.chat_id
 JOIN telegram_accounts a ON a.id=c.account_id JOIN storage_remotes r ON r.id=p.remote_id
 WHERE s.next_scan_at<=now() AND (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.enabled) AND c.enabled AND a.enabled AND r.enabled AND NOT a.auth_required AND a.flood_wait_until<=now() AND a.network_wait_until<=now()
 AND (p.backup_mode<>'history' OR NOT s.history_complete)
 AND NOT EXISTS(SELECT 1 FROM river_job j WHERE j.kind='telegram_sync'
 AND j.args->>'chat_id'=s.chat_id::text AND j.state IN ('available','pending','running','retryable','scheduled'))
 ORDER BY s.next_scan_at LIMIT 100 FOR UPDATE OF s SKIP LOCKED`)
 if err!=nil{return err}
 var ids []int64
 for rows.Next(){var id int64;if err=rows.Scan(&id);err!=nil{rows.Close();return err};ids=append(ids,id)}
 err=rows.Err();rows.Close();if err!=nil{return err}
 for _,id:=range ids{
  if _,err=tx.Exec(ctx,"UPDATE sync_checkpoints SET next_scan_at=now()+interval '5 minutes' WHERE chat_id=$1",id);err!=nil{return err}
  // Repeated periodic scans must not be deduplicated against completed jobs.
  if _,err=e.Jobs.InsertTx(ctx,tx,queue.SyncArgs{ChatID:id},&river.InsertOpts{Queue:"telegram_sync",MaxAttempts:queue.MaxAttempts});err!=nil{return err}
 }
 return tx.Commit(ctx)
}

func(e *Engine)admitDownloads(ctx context.Context)error{
 tx,err:=e.Pool.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 if err=e.admit(ctx,tx);err!=nil{return err}
 return tx.Commit(ctx)
}

func(e *Engine)Sync(ctx context.Context,a queue.SyncArgs)error{
 var account,peerID,hash,remote,high,before,scanHigh int64
 var kind,mode string
 var interval,mask int
 var boundary,generation int64
 // Check durable backlog before making any Telegram request. Use the same
 // chat-first lock order as policy changes and the final page commit.
 pre,err:=e.Pool.Begin(ctx);if err!=nil{return err};defer pre.Rollback(ctx)
 var preChat int64
 if err=pre.QueryRow(ctx,"SELECT id FROM telegram_chats WHERE id=$1 FOR UPDATE",a.ChatID).Scan(&preChat);errors.Is(err,pgx.ErrNoRows){return nil}else if err!=nil{return err}
 err=pre.QueryRow(ctx,`SELECT c.account_id,c.peer_kind,c.peer_id,coalesce(c.access_hash,0),p.remote_id,p.scan_interval_seconds,
 s.incremental_high_water,coalesce(s.history_before_id,0),s.scan_high_water,p.backup_mode,coalesce(p.boundary_message_id,0),p.media_mask,s.scan_generation
 FROM telegram_chats c JOIN telegram_accounts a ON a.id=c.account_id JOIN backup_policies p ON p.chat_id=c.id
 JOIN storage_remotes r ON r.id=p.remote_id JOIN sync_checkpoints s ON s.chat_id=c.id
 WHERE c.id=$1 AND c.enabled AND a.enabled AND (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.enabled) AND r.enabled AND (p.backup_mode<>'history' OR NOT s.history_complete) FOR UPDATE OF p,s`,a.ChatID).Scan(&account,&kind,&peerID,&hash,&remote,&interval,&high,&before,&scanHigh,&mode,&boundary,&mask,&generation)
 if errors.Is(err,pgx.ErrNoRows){return nil};if err!=nil{return err}
 held,err:=e.historyBudget(ctx,pre,a.ChatID);if err!=nil{return err}
 if err=pre.Commit(ctx);err!=nil{return err}
 if held{return nil}
 peer,err:=tgservice.Peer(kind,peerID,hash);if err!=nil{return err}
 page,err:=e.Telegram.ReadPage(ctx,account,peer,int(high),int(before))
 if err!=nil{
  safe:=safeTransferError("scan",err)
  if !errors.Is(err,context.Canceled){
   save,cancel:=context.WithTimeout(context.WithoutCancel(ctx),5*time.Second)
   _,_=e.Pool.Exec(save,"UPDATE sync_checkpoints SET last_scan_error=$3,last_scan_error_at=now() WHERE chat_id=$1 AND scan_generation=$2",a.ChatID,generation,safe.Error())
   cancel()
  }
  var backoff *tgservice.BackoffError;if errors.As(err,&backoff){return river.JobSnooze(backoff.Wait)};return safe
 }
 tx,err:=e.Pool.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 // Recheck policy and cursor before committing; changes made during network I/O
 // must not cause new discoveries to use a stale destination.
 var chatLock int64
 if err=tx.QueryRow(ctx,"SELECT id FROM telegram_chats WHERE id=$1 FOR UPDATE",a.ChatID).Scan(&chatLock);errors.Is(err,pgx.ErrNoRows){return nil}else if err!=nil{return err}
 var currentRemote,currentHigh,currentBefore,currentScan,currentBoundary,currentGeneration int64
 var currentMode string;var currentMask int
 err=tx.QueryRow(ctx,`SELECT p.remote_id,s.incremental_high_water,coalesce(s.history_before_id,0),s.scan_high_water,p.backup_mode,coalesce(p.boundary_message_id,0),p.media_mask,s.scan_generation
 FROM backup_policies p JOIN sync_checkpoints s ON s.chat_id=p.chat_id
 JOIN telegram_chats c ON c.id=p.chat_id WHERE p.chat_id=$1 AND (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.enabled) AND c.enabled AND (p.backup_mode<>'history' OR NOT s.history_complete)
 FOR UPDATE OF p,s,c`,a.ChatID).Scan(&currentRemote,&currentHigh,&currentBefore,&currentScan,&currentMode,&currentBoundary,&currentMask,&currentGeneration)
 if errors.Is(err,pgx.ErrNoRows){return nil};if err!=nil{return err}
 if currentGeneration!=generation{return nil}
 if currentRemote!=remote||currentHigh!=high||currentBefore!=before||currentScan!=scanHigh||currentMode!=mode||currentBoundary!=boundary||currentMask!=mask{return errors.New("scan configuration changed")}
 wait,err:=e.historyBudget(ctx,tx,a.ChatID);if err!=nil{return err};if wait{return tx.Commit(ctx)}
 for _,m:=range page.Media{
  if !scopeAllows(mode,boundary,mask,m){continue}
  if err=e.ingest(ctx,tx,a.ChatID,account,kind,peerID,remote,m,false);err!=nil{return err}
 }
 scanHigh=max(scanHigh,int64(page.First))
 if page.Complete{
  _,err=tx.Exec(ctx,`UPDATE sync_checkpoints SET incremental_high_water=greatest(incremental_high_water,$2),history_before_id=NULL,
  scan_high_water=0,history_scanned_messages=history_scanned_messages+CASE WHEN NOT history_complete THEN $4::bigint ELSE 0 END,history_complete=true,last_scan_error=NULL,last_scan_error_at=NULL,next_scan_at=now()+make_interval(secs=>$3),updated_at=now() WHERE chat_id=$1`,a.ChatID,scanHigh,interval,page.Count)
 }else{
  _,err=tx.Exec(ctx,`UPDATE sync_checkpoints SET history_before_id=$2,scan_high_water=$3,history_scanned_messages=history_scanned_messages+CASE WHEN NOT history_complete THEN $4::bigint ELSE 0 END,last_scan_error=NULL,last_scan_error_at=NULL,next_scan_at=now(),updated_at=now() WHERE chat_id=$1`,a.ChatID,page.Last,scanHigh,page.Count)
 }
 if err!=nil{return err};return tx.Commit(ctx)
}

func safeName(name string)string{
 name=filepath.Base(strings.ReplaceAll(name,"\\","/"))
 name=strings.Map(func(r rune)rune{if r<32||r==127||strings.ContainsRune(":/\\",r){return '_'};return r},name)
 name=strings.Trim(name," .")
 if name==""||name==".."{return "media.bin"}
 out:=[]rune(name);if len(out)>100{name=string(out[:100])}
 return name
}

func cancelledTransfer()error{return river.JobCancel(errors.New("media cancelled by administrator"))}

func(e *Engine)Download(ctx context.Context,a queue.DownloadArgs)error{
 var account,peerID,hash,msgID,expected int64
 var kind,key,state string
 var enabled,cancelled,excluded bool
 err:=e.Pool.QueryRow(ctx,`SELECT c.account_id,c.peer_kind,c.peer_id,coalesce(c.access_hash,0),m.telegram_message_id,
 f.attachment_key,coalesce(f.expected_bytes,0),f.state,coalesce(p.desired_state='running' OR p.desired_state='legacy_partial' AND p.download_enabled,false),f.cancelled_at IS NOT NULL,
 EXISTS(SELECT 1 FROM backup_exclusions x WHERE x.message_id=f.message_id AND x.attachment_key=CASE WHEN left(f.attachment_key,6)='photo:' THEN regexp_replace(f.attachment_key,'[^:]+$','') ELSE f.attachment_key END)
 FROM media_files f JOIN messages m ON m.id=f.message_id
 JOIN telegram_chats c ON c.id=m.chat_id LEFT JOIN backup_policies p ON p.chat_id=c.id WHERE f.id=$1`,a.MediaID).Scan(&account,&kind,&peerID,&hash,&msgID,&key,&expected,&state,&enabled,&cancelled,&excluded)
 if errors.Is(err,pgx.ErrNoRows){return nil};if err!=nil{return err}
 if cancelled||excluded{return cancelledTransfer()}
 if state!="discovered"&&state!="downloading"&&state!="retry_wait"{return nil}
 if err=transferPaused(enabled);err!=nil{return err}
 if expected<=0||expected>e.MaxFile{
  tag,err:=e.Pool.Exec(ctx,"UPDATE media_files SET state='blocked',last_error='file exceeds staging quota or size unknown',updated_at=now() WHERE id=$1 AND cancelled_at IS NULL",a.MediaID);if err!=nil{return err};if tag.RowsAffected()==0{return cancelledTransfer()};return nil
 }
 peer,err:=tgservice.Peer(kind,peerID,hash);if err!=nil{return err}
 tag,err:=e.Pool.Exec(ctx,"UPDATE media_files SET state='downloading',last_error=NULL,updated_at=now() WHERE id=$1 AND cancelled_at IS NULL",a.MediaID);if err!=nil{return err};if tag.RowsAffected()==0{return cancelledTransfer()}
 target:=filepath.Join(e.Root,fmt.Sprintf("%d.media",a.MediaID))
 // Recover a fully published stage after a crash before DB commit. A private,
 // single-owner directory and the atomic link in Stage are required.
 info,statErr:=os.Lstat(target)
 if statErr==nil{
  if !info.Mode().IsRegular()||info.Size()!=expected{return e.recordTransferFailure(ctx,a.MediaID,"download",errors.New("staged file conflict; operator inspection required"))}
  if err=transfer.RecoverPublished(e.Root,a.MediaID);err!=nil{return e.recordTransferFailure(ctx,a.MediaID,"download",err)}
 }else if errors.Is(statErr,os.ErrNotExist){
  progressCtx,end:=e.Progress.Begin(ctx,fmt.Sprintf("download:%d",a.MediaID),a.MediaID,"download",expected)
  identity:=fmt.Sprintf("%d/%s/%d/%d/%s",account,kind,peerID,msgID,key)
  target,err=transfer.StageResume(progressCtx,e.Root,a.MediaID,expected,identity,e.Quota,func(ctx context.Context,offset int64,w io.Writer)error{
   monitor.Report(ctx,offset)
   return e.Telegram.Fetch(ctx,account,peer,int(msgID),key,expected,offset,monitor.WriterFrom(ctx,w,offset))
  })
  end()
  if errors.Is(err,disk.ErrCapacity){
   tag,dbErr:=e.Pool.Exec(ctx,"UPDATE media_files SET state='retry_wait',last_error='waiting for disk space',updated_at=now() WHERE id=$1 AND cancelled_at IS NULL",a.MediaID)
   if dbErr!=nil{return dbErr};if tag.RowsAffected()==0{return cancelledTransfer()};return river.JobSnooze(30*time.Second)
  }
  if err!=nil{return e.recordTransferFailure(ctx,a.MediaID,"download",err)}
 }else{return e.recordTransferFailure(ctx,a.MediaID,"download",statErr)}
 tx,err:=e.Pool.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 tag,err=tx.Exec(ctx,"UPDATE media_files SET state='downloaded',local_path=$2,staged_bytes=$3,last_error=NULL,updated_at=now() WHERE id=$1 AND cancelled_at IS NULL",a.MediaID,target,expected);if err!=nil{return err};if tag.RowsAffected()==0{return cancelledTransfer()}
 rows,err:=tx.Query(ctx,"SELECT id FROM media_replicas WHERE media_id=$1 AND state<>'verified'",a.MediaID);if err!=nil{return err}
 var ids []int64
 for rows.Next(){var id int64;if err=rows.Scan(&id);err!=nil{rows.Close();return err};ids=append(ids,id)}
 err=rows.Err();rows.Close();if err!=nil{return err}
 if len(ids)==0{return errors.New("no pending destination")}
 for _,id:=range ids{if err=queue.EnqueueTx(ctx,e.Jobs,tx,queue.UploadArgs{ReplicaID:id});err!=nil{return err}}
 return tx.Commit(ctx)
}

func(e *Engine)Upload(ctx context.Context,a queue.UploadArgs)error{
 var media,expected int64
 var local,remote,key,state string
 var enabled,cancelled,excluded bool
 err:=e.Pool.QueryRow(ctx,`SELECT f.id,coalesce(f.expected_bytes,0),coalesce(f.local_path,''),r.name,p.remote_path,p.state,coalesce(b.desired_state='running' OR b.desired_state='legacy_partial' AND b.upload_enabled,false),f.cancelled_at IS NOT NULL,
 EXISTS(SELECT 1 FROM backup_exclusions x WHERE x.message_id=f.message_id AND x.attachment_key=CASE WHEN left(f.attachment_key,6)='photo:' THEN regexp_replace(f.attachment_key,'[^:]+$','') ELSE f.attachment_key END)
 FROM media_replicas p JOIN media_files f ON f.id=p.media_id JOIN messages m ON m.id=f.message_id LEFT JOIN backup_policies b ON b.chat_id=m.chat_id JOIN storage_remotes r ON r.id=p.remote_id WHERE p.id=$1`,a.ReplicaID).Scan(&media,&expected,&local,&remote,&key,&state,&enabled,&cancelled,&excluded)
 if errors.Is(err,pgx.ErrNoRows){return nil};if err!=nil{return err};if cancelled||excluded{return cancelledTransfer()};if state=="verified"{return nil}
 if err=transferPaused(enabled);err!=nil{return err}
 if local!=filepath.Join(e.Root,fmt.Sprintf("%d.media",media)){return e.recordTransferFailure(ctx,media,"upload",errors.New("unexpected staging path"))}
 info,err:=os.Lstat(local);if err!=nil||!info.Mode().IsRegular()||info.Size()!=expected{return e.recordTransferFailure(ctx,media,"upload",errors.New("staged file missing or changed"))}
 tag,err:=e.Pool.Exec(ctx,"UPDATE media_files SET state='uploading',updated_at=now() WHERE id=$1 AND cancelled_at IS NULL AND state IN ('downloaded','uploading','verifying')",media);if err!=nil{return err};if tag.RowsAffected()==0{return cancelledTransfer()}
 progressCtx,end:=e.Progress.Begin(ctx,fmt.Sprintf("upload:%d",a.ReplicaID),media,"upload",expected)
 v,err:=e.Cloud.UploadVerified(progressCtx,local,remote,key);end();if err!=nil{return e.recordTransferFailure(ctx,media,"upload",err)};if v.Bytes!=expected{return e.recordTransferFailure(ctx,media,"upload",errors.New("verified size mismatch"))}
 tx,err:=e.Pool.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 // Serialize final verification and the decision to clean up across replicas.
 var locked int64
 if err=tx.QueryRow(ctx,"SELECT id,cancelled_at IS NOT NULL FROM media_files WHERE id=$1 FOR UPDATE",media).Scan(&locked,&cancelled);err!=nil{return err}
 if cancelled{return cancelledTransfer()}
 if _,err=tx.Exec(ctx,"UPDATE media_replicas SET state='verified',remote_object_id=$2,verified_sha256=$3,verified_at=now() WHERE id=$1",a.ReplicaID,v.ID,v.SHA256);err!=nil{return err}
 tag,err=tx.Exec(ctx,`UPDATE media_files f SET state='cleanup_pending',sha256=$2,last_error=NULL,updated_at=now()
 WHERE f.id=$1 AND f.local_path IS NOT NULL AND NOT EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=f.id AND p.state<>'verified')`,media,v.SHA256)
 if err!=nil{return err}
 if tag.RowsAffected()==1{if err=queue.EnqueueTx(ctx,e.Jobs,tx,queue.CleanupArgs{MediaID:media});err!=nil{return err}}
 return tx.Commit(ctx)
}
func(e *Engine)Cleanup(ctx context.Context,a queue.CleanupArgs)error{
 tx,err:=e.Pool.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 var local string
 var excluded bool
 err=tx.QueryRow(ctx,§SELECT coalesce(f.local_path,''),EXISTS(
  SELECT 1 FROM backup_exclusions x WHERE x.message_id=f.message_id
  AND x.attachment_key=CASE WHEN left(f.attachment_key,6)='photo:' THEN regexp_replace(f.attachment_key,'[^:]+$','') ELSE f.attachment_key END)
 FROM media_files f WHERE f.id=$1 AND (
  EXISTS(SELECT 1 FROM backup_exclusions x WHERE x.message_id=f.message_id
   AND x.attachment_key=CASE WHEN left(f.attachment_key,6)='photo:' THEN regexp_replace(f.attachment_key,'[^:]+$','') ELSE f.attachment_key END)
  OR (f.state='cleanup_pending' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=f.id)
   AND NOT EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=f.id AND p.state<>'verified'))
 ) FOR UPDATE OF f§,a.MediaID).Scan(&local,&excluded)
 if errors.Is(err,pgx.ErrNoRows){return nil};if err!=nil{return err}
 if excluded{
  var active bool
  err=tx.QueryRow(ctx,§SELECT EXISTS(SELECT 1 FROM river_job j WHERE j.state IN ('available','pending','running','retryable','scheduled')
   AND ((j.kind='media_download' AND j.args->>'media_id'=$1::bigint::text)
    OR (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=$1 AND p.id::text=j.args->>'replica_id'))))§,a.MediaID).Scan(&active)
  if err!=nil{return err}
  if active{return river.JobSnooze(5*time.Second)}
  if _,err=transfer.CleanupExcluded(e.Root,a.MediaID,local);err!=nil{
   if errors.Is(err,transfer.ErrResumeActive){return river.JobSnooze(5*time.Second)}
   return err
  }
  if _,err=tx.Exec(ctx,§UPDATE media_files SET local_path=NULL,staged_bytes=0,updated_at=now()
   WHERE id=$1 AND EXISTS(SELECT 1 FROM backup_exclusions x WHERE x.message_id=media_files.message_id
    AND x.attachment_key=CASE WHEN left(media_files.attachment_key,6)='photo:' THEN regexp_replace(media_files.attachment_key,'[^:]+$','') ELSE media_files.attachment_key END)§,a.MediaID);err!=nil{return err}
  return tx.Commit(ctx)
 }
 if err=transfer.CleanupVerified(e.Root,a.MediaID,local);err!=nil{return err}
 if _,err=tx.Exec(ctx,"UPDATE media_files SET state='completed',local_path=NULL,staged_bytes=0,last_error=NULL,updated_at=now() WHERE id=$1",a.MediaID);err!=nil{return err}
 return tx.Commit(ctx)
}
func(e *Engine)ingest(ctx context.Context,tx pgx.Tx,chatID,account int64,kind string,peerID,remote int64,m tgservice.Media,live bool)error{
 var err error
  var message,media,replica int64
  err=tx.QueryRow(ctx,`INSERT INTO messages(chat_id,telegram_message_id,sent_at,grouped_id,message_text) VALUES($1,$2,$3,$4,$5)
  ON CONFLICT(chat_id,telegram_message_id) DO UPDATE SET sent_at=EXCLUDED.sent_at,grouped_id=EXCLUDED.grouped_id,message_text=EXCLUDED.message_text RETURNING id`,chatID,m.MessageID,m.Date,m.GroupedID,m.Text).Scan(&message)
  if err!=nil{return err}
  var excluded bool
  if err=tx.QueryRow(ctx,"SELECT EXISTS(SELECT 1 FROM backup_exclusions WHERE message_id=$1 AND attachment_key=$2)",message,ExclusionKey(m.Key)).Scan(&excluded);err!=nil{return err}
  if excluded{return nil}
  // A photo's variant is part of its historical key. Do not create another
  // archive object for the same photo merely because selection changed.
  if strings.HasPrefix(m.Key,"photo:"){
   prefix:=m.Key[:strings.LastIndex(m.Key,":")+1]
   var exists bool
   if err=tx.QueryRow(ctx,"SELECT EXISTS(SELECT 1 FROM media_files WHERE message_id=$1 AND left(attachment_key,length($2::text))=$2)",message,prefix).Scan(&exists);err!=nil{return err}
   if exists{return nil}
  }
  var size any=m.Size
  state:="discovered"
  if m.Size<=0{size=nil;state="blocked"}else if m.Size>e.MaxFile{state="blocked"}
  err=tx.QueryRow(ctx,`INSERT INTO media_files(message_id,attachment_key,filename,mime_type,expected_bytes,state,last_error,discovered_live)
  VALUES($1,$2,$3,$4,$5,$6,CASE WHEN $6='blocked' THEN 'unknown size or exceeds staging quota' END,$7)
  ON CONFLICT(message_id,attachment_key) DO NOTHING RETURNING id`,message,m.Key,safeName(m.Name),m.MIME,size,state,live).Scan(&media)
  if errors.Is(err,pgx.ErrNoRows){return nil};if err!=nil{return err}
  directory,err:=archiveDirectory(ctx,tx,chatID,account,kind,peerID,m);if err!=nil{return err}
  key:=fmt.Sprintf("%s/%d-%d-%s",directory,m.MessageID,media,safeName(m.Name))
  err=tx.QueryRow(ctx,`INSERT INTO media_replicas(media_id,remote_id,remote_path) VALUES($1,$2,$3) RETURNING id`,media,remote,key).Scan(&replica)
  if err!=nil{return err}
  // The scheduler admits durable discoveries to the bounded download queue.

 return nil
}

// IngestLive shares the history ingestion transaction and unique keys but never
// advances a scan cursor. A new message is stored even when admission is full.
func(e *Engine)IngestLive(ctx context.Context,event tgservice.LiveEvent)error{
 tx,err:=e.Pool.Begin(ctx);if err!=nil{return err};defer tx.Rollback(ctx)
 var chatLock int64
 err=tx.QueryRow(ctx,"SELECT id FROM telegram_chats WHERE account_id=$1 AND peer_kind=$2 AND peer_id=$3 FOR UPDATE",event.AccountID,event.PeerKind,event.PeerID).Scan(&chatLock)
 if errors.Is(err,pgx.ErrNoRows){return nil};if err!=nil{return err}
 var chat,remote,boundary int64;var mode string;var mask int
 err=tx.QueryRow(ctx,`SELECT c.id,p.remote_id,p.backup_mode,coalesce(p.boundary_message_id,0),p.media_mask FROM telegram_chats c
 JOIN backup_policies p ON p.chat_id=c.id JOIN telegram_accounts a ON a.id=c.account_id
 JOIN storage_remotes r ON r.id=p.remote_id
 WHERE c.account_id=$1 AND c.peer_kind=$2 AND c.peer_id=$3 AND c.enabled AND (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.enabled) AND a.enabled AND r.enabled
 FOR UPDATE OF c,p`,event.AccountID,event.PeerKind,event.PeerID).Scan(&chat,&remote,&mode,&boundary,&mask)
 if errors.Is(err,pgx.ErrNoRows){return nil};if err!=nil{return err}
 if mode=="history"||!scopeAllows(mode,boundary,mask,event.Media){return nil}
 if err=e.ingest(ctx,tx,chat,event.AccountID,event.PeerKind,event.PeerID,remote,event.Media,true);err!=nil{return err}
 return tx.Commit(ctx)
}

 // scopeAllows applies identical discovery filters to polling and live events.
 // A document's MIME determines its category; unknown MIME is an ordinary file.
func scopeAllows(mode string,boundary int64,mask int,m tgservice.Media)bool{
 id:=int64(m.MessageID)
 if mode=="new"&&id<=boundary||mode=="history"&&id>boundary{return false}
 mime:=strings.ToLower(strings.TrimSpace(strings.SplitN(m.MIME,";",2)[0]))
 bit:=8
 switch{
 case strings.HasPrefix(m.Key,"photo:")||strings.HasPrefix(mime,"image/"):bit=1
 case strings.HasPrefix(mime,"video/"):bit=2
 case strings.HasPrefix(mime,"audio/"):bit=4
 case strings.HasPrefix(mime,"application/")||strings.HasPrefix(mime,"text/")||mime=="":bit=8
 default:bit=16
 }
 return mask&bit!=0
}
