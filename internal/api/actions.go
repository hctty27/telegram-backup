package api

import(
 "context"
 "encoding/json"
 "errors"
 "io"
 "net/http"
 "strconv"
 "time"

 "github.com/go-chi/chi/v5"
 "github.com/hctty27/telegram-backup/internal/backup"
 "github.com/hctty27/telegram-backup/internal/monitor"
 "github.com/hctty27/telegram-backup/internal/queue"
 "github.com/hctty27/telegram-backup/internal/storage"
 "github.com/hctty27/telegram-backup/internal/telegram"
 "github.com/hctty27/telegram-backup/internal/transfer"
 "github.com/jackc/pgx/v5"
 "github.com/jackc/pgx/v5/pgxpool"
)

type Actions struct{
 Pool *pgxpool.Pool
 Telegram *telegram.Service
 Login *telegram.LoginManager
 Engine *backup.Engine
 Managed *storage.Managed
 OAuth *DriveOAuth
 CacheBytes,ReserveBytes int64
 WorkerLimits queue.WorkerLimits
}
func decode(w http.ResponseWriter,r *http.Request,v any)error{
 r.Body=http.MaxBytesReader(w,r.Body,64<<10)
 d:=json.NewDecoder(r.Body);d.DisallowUnknownFields()
 if err:=d.Decode(v);err!=nil{return err}
 var extra any
 if err:=d.Decode(&extra);!errors.Is(err,io.EOF){return errors.New("invalid trailing JSON")}
 return nil
}
func reply(w http.ResponseWriter,v any){w.Header().Set("Content-Type","application/json");_=json.NewEncoder(w).Encode(v)}
func fail(w http.ResponseWriter){http.Error(w,"operation failed; check configuration and connection",400)}
func idParam(r *http.Request)(int64,error){id,err:=strconv.ParseInt(chi.URLParam(r,"id"),10,64);if err!=nil||id<=0{return 0,errors.New("invalid ID")};return id,nil}

func(a *Actions)Routes(r chi.Router){
 if a.OAuth!=nil{r.Post("/storage/oauth/start",a.OAuth.start)}
 r.Get("/settings",func(w http.ResponseWriter,r *http.Request){
  settings,err:=backup.LoadAdmissionSettings(r.Context(),a.Pool);if err!=nil{http.Error(w,"settings unavailable",503);return}
  limits:=a.WorkerLimits;if limits==(queue.WorkerLimits{}){limits=queue.DefaultWorkerLimits()}
  reply(w,map[string]any{"workers_enabled":true,"cache_bytes":a.CacheBytes,"reserve_bytes":a.ReserveBytes,
   "download_workers":limits.Download,"upload_workers":limits.Upload,"scan_workers":queue.SyncWorkers,"cleanup_workers":queue.CleanupWorkers,
   "scheduler_interval_seconds":int(backup.SchedulerInterval/time.Second),"max_attempts":queue.MaxAttempts,
   "download_idle_seconds":int(monitor.DownloadIdleTimeout/time.Second),"upload_idle_seconds":int(monitor.UploadIdleTimeout/time.Second),"chat_delayed_download_limit":backup.ChatDelayedDownloadLimit,
   "history_high_water":backup.HistoryHighWater,"history_low_water":backup.HistoryLowWater,"download_window":settings.DownloadWindow,"chat_download_window":settings.ChatDownloadWindow,"history_priority_age_seconds":settings.HistoryPriorityAgeSeconds,"cleanup_verified_only":true})
 })
 r.Put("/settings/admission",func(w http.ResponseWriter,r *http.Request){
  var req backup.AdmissionSettings
  if decode(w,r,&req)!=nil||req.Validate()!=nil{http.Error(w,"invalid admission settings",400);return}
  if err:=backup.SaveAdmissionSettings(r.Context(),a.Pool,req);err!=nil{http.Error(w,"settings unavailable",503);return}
  reply(w,req)
 })
 r.Get("/monitor",func(w http.ResponseWriter,r *http.Request){reply(w,a.snapshot())})
 r.Get("/monitor/events",a.stream(make(chan struct{},8)))
 r.Post("/accounts",func(w http.ResponseWriter,r *http.Request){
  var req struct{APIID int `json:"api_id"`;APIHash string `json:"api_hash"`;Name string `json:"name"`}
  if decode(w,r,&req)!=nil{fail(w);return}
  id,err:=a.Telegram.CreateAccount(r.Context(),req.APIID,req.APIHash,req.Name);if err!=nil{fail(w);return}
  reply(w,map[string]string{"id":strconv.FormatInt(id,10)})
 })
 r.Post("/accounts/{id}/qr",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  if !a.accountExists(r.Context(),id){fail(w);return}
  if a.Login.Start(id)!=nil{http.Error(w,"login unavailable or active",409);return}
  reply(w,a.Login.Status(id))
 })
 r.Post("/accounts/{id}/phone",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);var req struct{Phone string `json:"phone"`}
  if err!=nil||decode(w,r,&req)!=nil||!a.accountExists(r.Context(),id){fail(w);return}
  if a.Login.StartPhone(id,req.Phone)!=nil{http.Error(w,"invalid phone or login unavailable",409);return}
  reply(w,a.Login.Status(id))
 })
 status:=func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return};reply(w,a.Login.Status(id))
 }
 r.Get("/accounts/{id}/qr",status)
 r.Get("/accounts/{id}/login",status)
 r.Post("/accounts/{id}/code",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);var req struct{AttemptID string `json:"attempt_id"`;Code string `json:"code"`}
  if err!=nil||decode(w,r,&req)!=nil||a.Login.Code(id,req.AttemptID,req.Code)!=nil{fail(w);return}
  reply(w,a.Login.Status(id))
 })
 r.Post("/accounts/{id}/password",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);var req struct{AttemptID string `json:"attempt_id"`;Password string `json:"password"`}
  if err!=nil||decode(w,r,&req)!=nil||a.Login.Password(id,req.AttemptID,req.Password)!=nil{fail(w);return}
  reply(w,a.Login.Status(id))
 })
 r.Post("/accounts/{id}/resend",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);var req struct{AttemptID string `json:"attempt_id"`}
  if err!=nil||decode(w,r,&req)!=nil||a.Login.Resend(id,req.AttemptID)!=nil{http.Error(w,"resend unavailable",409);return}
  reply(w,a.Login.Status(id))
 })
 r.Post("/accounts/{id}/cancel",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);var req struct{AttemptID string `json:"attempt_id"`}
  if err!=nil||decode(w,r,&req)!=nil||a.Login.Cancel(id,req.AttemptID)!=nil{http.Error(w,"no active login",409);return}
  reply(w,a.Login.Status(id))
 })
 r.Post("/accounts/{id}/chats",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  count,err:=a.Telegram.ImportChats(r.Context(),id);if err!=nil{fail(w);return}
  reply(w,map[string]int{"imported":count})
 })
 r.Post("/storage",func(w http.ResponseWriter,r *http.Request){
  var req storage.DriveConfig
  if a.Managed==nil||decode(w,r,&req)!=nil{fail(w);return}
  ctx,cancel:=context.WithTimeout(r.Context(),30*time.Second);defer cancel()
  if a.Managed.CreateDrive(ctx,req)!=nil{fail(w);return}
  reply(w,map[string]bool{"ok":true})
 })
 r.Post("/storage/{id}/test",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil||a.Managed==nil{fail(w);return}
  ctx,cancel:=context.WithTimeout(r.Context(),30*time.Second);defer cancel()
  var name string
  if a.Pool.QueryRow(ctx,"SELECT name FROM storage_remotes WHERE id=$1",id).Scan(&name)!=nil||a.Managed.TestRemote(ctx,name)!=nil{fail(w);return}
  reply(w,map[string]bool{"ok":true})
 })
 r.Put("/chats/{id}/policy",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r)
  var req struct{RemoteID string `json:"remote_id"`;Enabled bool `json:"enabled"`;Interval int `json:"scan_interval_seconds"`;DownloadEnabled *bool `json:"download_enabled"`;UploadEnabled *bool `json:"upload_enabled"`;Mode string `json:"backup_mode"`;MediaMask *int `json:"media_mask"`}
  if err!=nil||decode(w,r,&req)!=nil||req.Interval<60||req.Interval>86400{fail(w);return}
  remote,err:=strconv.ParseInt(req.RemoteID,10,64);if err!=nil||remote<=0{fail(w);return}
  if req.Mode!=""&&req.Mode!="all"&&req.Mode!="new"&&req.Mode!="history"{fail(w);return}
  if req.MediaMask!=nil&&(*req.MediaMask<1||*req.MediaMask>31){fail(w);return}
  // Legacy payloads may still include the old flags, but cannot create
  // a new partial policy. Existing partial policies require explicit control.
  if req.DownloadEnabled!=nil&&*req.DownloadEnabled!=req.Enabled||req.UploadEnabled!=nil&&*req.UploadEnabled!=req.Enabled{http.Error(w,"use unified backup state",409);return}
  // Capture the latest message ID (not just the latest media ID) before creating
  // a scoped policy. A failed Telegram request must not start an unbounded scan.
  var boundary any
  var initialHigh int64
  var initialBefore any
  if req.Mode=="new"||req.Mode=="history"{
   var exists bool
   if err=a.Pool.QueryRow(r.Context(),"SELECT EXISTS(SELECT 1 FROM backup_policies WHERE chat_id=$1)",id).Scan(&exists);err!=nil{fail(w);return}
   if !exists{
    var account,peerID,hash int64;var kind string
    if err=a.Pool.QueryRow(r.Context(),`SELECT c.account_id,c.peer_kind,c.peer_id,coalesce(c.access_hash,0)
     FROM telegram_chats c JOIN telegram_accounts a ON a.id=c.account_id WHERE c.id=$1 AND a.enabled`,id).Scan(&account,&kind,&peerID,&hash);err!=nil{fail(w);return}
    peer,err:=telegram.Peer(kind,peerID,hash);if err!=nil{fail(w);return}
    ctx,cancel:=context.WithTimeout(r.Context(),30*time.Second)
    page,err:=a.Engine.Telegram.ReadPage(ctx,account,peer,0,0);cancel()
    if err!=nil||page.First<0||int64(page.First)>2147483647{http.Error(w,"cannot establish backup boundary",409);return}
    bound:=int64(page.First);boundary=bound
    if req.Mode=="new"{initialHigh=bound}else if bound<2147483647{initialBefore=bound+1}
   }
  }
  tx,err:=a.Pool.Begin(r.Context());if err!=nil{fail(w);return};defer tx.Rollback(r.Context())
  var chatLocked int64
  if err=tx.QueryRow(r.Context(),"SELECT id FROM telegram_chats WHERE id=$1 FOR UPDATE",id).Scan(&chatLocked);err!=nil{fail(w);return}
  var existing int64;var existingMode,existingState string;var stopped bool
  err=tx.QueryRow(r.Context(),"SELECT remote_id,backup_mode,desired_state,stopped_at IS NOT NULL FROM backup_policies WHERE chat_id=$1 FOR UPDATE",id).Scan(&existing,&existingMode,&existingState,&stopped)
  if err!=nil&&!errors.Is(err,pgx.ErrNoRows){fail(w);return}
  if stopped||existingState=="legacy_partial"{http.Error(w,"normalize backup via backup-state before replacing policy",409);return}
  if existing!=0&&existing!=remote{http.Error(w,"destination is immutable for an existing backup policy",409);return}
  if existing!=0&&req.Mode!=""&&req.Mode!=existingMode{http.Error(w,"backup scope is immutable for an existing policy",409);return}
  if existing==0&&(req.Mode=="new"||req.Mode=="history")&&boundary==nil{http.Error(w,"backup boundary unavailable",409);return}
  if existing==0&&(req.Mode=="new"||req.Mode=="history")&&!req.Enabled{http.Error(w,"scoped backup must be started at creation",409);return}
  // Existing policies retain their immutable scope on legacy PUT requests.
  mode:=req.Mode;if mode==""{mode="all"}
  if existing!=0{mode="all";boundary=nil}
  tag,err:=tx.Exec(r.Context(),`INSERT INTO backup_policies(chat_id,remote_id,enabled,scan_interval_seconds,download_enabled,upload_enabled,backup_mode,boundary_message_id,media_mask,desired_state)
  SELECT c.id,s.id,$3,$4,$3,$3,$5,$6,coalesce($7::integer,31),CASE WHEN $3 THEN 'running' ELSE 'paused' END FROM telegram_chats c JOIN telegram_accounts a ON a.id=c.account_id
  CROSS JOIN storage_remotes s WHERE c.id=$1 AND s.id=$2 AND a.enabled AND s.enabled
  ON CONFLICT(chat_id) DO UPDATE SET enabled=EXCLUDED.enabled,scan_interval_seconds=EXCLUDED.scan_interval_seconds,
  stopped_at=CASE WHEN EXCLUDED.enabled THEN NULL ELSE backup_policies.stopped_at END,
  download_enabled=EXCLUDED.download_enabled,upload_enabled=EXCLUDED.upload_enabled,desired_state=EXCLUDED.desired_state,media_mask=coalesce($7::integer,backup_policies.media_mask)`,id,remote,req.Enabled,req.Interval,mode,boundary,req.MediaMask)
  if err!=nil||tag.RowsAffected()!=1{fail(w);return}
  if _,err=tx.Exec(r.Context(),"UPDATE telegram_chats SET enabled=$2 WHERE id=$1",id,req.Enabled);err!=nil{fail(w);return}
  if existing==0{
   if _,err=tx.Exec(r.Context(),`INSERT INTO sync_checkpoints(chat_id,incremental_high_water,history_before_id) VALUES($1,$2,$3)
    ON CONFLICT(chat_id) DO UPDATE SET incremental_high_water=EXCLUDED.incremental_high_water,history_before_id=EXCLUDED.history_before_id,
    history_complete=false,scan_high_water=0,next_scan_at=now()`,id,initialHigh,initialBefore);err!=nil{fail(w);return}
  }else if _,err=tx.Exec(r.Context(),"INSERT INTO sync_checkpoints(chat_id) VALUES($1) ON CONFLICT(chat_id) DO UPDATE SET next_scan_at=now()",id);err!=nil{fail(w);return}
  if tx.Commit(r.Context())!=nil{fail(w);return};reply(w,map[string]bool{"ok":true})
 })
 // State changes never apply unsaved settings.
 r.Post("/chats/{id}/backup-state",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r)
  var req struct{Running *bool `json:"running"`}
  if err!=nil||decode(w,r,&req)!=nil||req.Running==nil{fail(w);return}
  ctx:=r.Context()
  tx,err:=a.Pool.Begin(ctx);if err!=nil{fail(w);return};defer tx.Rollback(ctx)
  var locked int64
  if err=tx.QueryRow(ctx,"SELECT id FROM telegram_chats WHERE id=$1 FOR UPDATE",id).Scan(&locked);err!=nil{fail(w);return}
  if *req.Running{
   var pending bool
   if err=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM backup_policies p JOIN messages m ON m.chat_id=p.chat_id JOIN media_files f ON f.message_id=m.id
    JOIN river_job j ON ((j.kind='media_download' AND j.args->>'media_id'=f.id::text) OR
     (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas rp WHERE rp.media_id=f.id AND rp.id::text=j.args->>'replica_id')))
    WHERE p.chat_id=$1 AND p.stopped_at IS NOT NULL AND f.cancelled_at IS NOT NULL AND j.state IN ('available','pending','running','retryable','scheduled'))`,id).Scan(&pending);err!=nil{fail(w);return}
   if pending{http.Error(w,"group cancellation still pending",409);return}
  }
  tag,err:=tx.Exec(ctx,`UPDATE backup_policies p SET desired_state=CASE WHEN $2 THEN 'running' WHEN p.desired_state='stopped' THEN 'stopped' ELSE 'paused' END,enabled=$2,download_enabled=$2,upload_enabled=$2,stopped_at=CASE WHEN $2 THEN NULL ELSE p.stopped_at END
   WHERE p.chat_id=$1 AND (NOT $2 OR EXISTS(SELECT 1 FROM telegram_chats c
   JOIN telegram_accounts a ON a.id=c.account_id JOIN storage_remotes s ON s.id=p.remote_id
   WHERE c.id=p.chat_id AND a.enabled AND s.enabled))`,id,*req.Running)
  if err!=nil||tag.RowsAffected()!=1{fail(w);return}
  if _,err=tx.Exec(ctx,"UPDATE telegram_chats SET enabled=$2 WHERE id=$1",id,*req.Running);err!=nil{fail(w);return}
  if *req.Running{
   if _,err=tx.Exec(ctx,"INSERT INTO sync_checkpoints(chat_id) VALUES($1) ON CONFLICT(chat_id) DO UPDATE SET next_scan_at=now()",id);err!=nil{fail(w);return}
  }
  if tx.Commit(ctx)!=nil{fail(w);return};reply(w,map[string]bool{"ok":true})
 })
 // Existing policy settings can be edited without restarting a paused group.
 r.Post("/chats/{id}/stop",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  ctx:=r.Context()
  tx,err:=a.Pool.Begin(ctx);if err!=nil{fail(w);return};defer tx.Rollback(ctx)
  var locked int64
  if err=tx.QueryRow(ctx,"SELECT id FROM telegram_chats WHERE id=$1 FOR UPDATE",id).Scan(&locked);err!=nil{fail(w);return}
  tag,err:=tx.Exec(ctx,"UPDATE backup_policies SET desired_state='stopped',enabled=false,download_enabled=false,upload_enabled=false,stopped_at=coalesce(stopped_at,now()) WHERE chat_id=$1",id)
  if err!=nil||tag.RowsAffected()!=1{fail(w);return}
  if _,err=tx.Exec(ctx,"UPDATE telegram_chats SET enabled=false WHERE id=$1",id);err!=nil{fail(w);return}
  // Lock all cancellable media in a deterministic order before queue jobs.
  rows,err:=tx.Query(ctx,`SELECT f.id FROM media_files f JOIN messages m ON m.id=f.message_id
   WHERE m.chat_id=$1 AND f.cancelled_at IS NULL AND f.state NOT IN ('completed','cleanup_pending','blocked')
   ORDER BY f.id FOR UPDATE OF f`,id)
  if err!=nil{fail(w);return}
  var mediaIDs []int64
  for rows.Next(){var mediaID int64;if err=rows.Scan(&mediaID);err!=nil{rows.Close();fail(w);return};mediaIDs=append(mediaIDs,mediaID)}
  err=rows.Err();rows.Close();if err!=nil{fail(w);return}
  var pending bool
  for _,mediaID:=range mediaIDs{
   running,err:=a.cancelMediaJobs(ctx,tx,mediaID);if err!=nil{fail(w);return};pending=pending||running
  }
  if tx.Commit(ctx)!=nil{fail(w);return};reply(w,map[string]any{"ok":true,"cancelled_count":len(mediaIDs),"cancellation_pending":pending})
 })
 r.Patch("/chats/{id}/policy",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r)
  var req struct{Interval int `json:"scan_interval_seconds"`;MediaMask *int `json:"media_mask"`}
  if err!=nil||decode(w,r,&req)!=nil||req.Interval<60||req.Interval>86400||req.MediaMask!=nil&&(*req.MediaMask<1||*req.MediaMask>31){fail(w);return}
  tag,err:=a.Pool.Exec(r.Context(),"UPDATE backup_policies SET scan_interval_seconds=$2,media_mask=coalesce($3::integer,media_mask) WHERE chat_id=$1",id,req.Interval,req.MediaMask)
  if err!=nil||tag.RowsAffected()!=1{fail(w);return};reply(w,map[string]bool{"ok":true})
 })
 r.Get("/chats/{id}/queue",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
  stats,err:=a.Engine.ChatQueueStats(ctx,id);if err!=nil{http.Error(w,"queue statistics unavailable",503);return};reply(w,stats)
 })
 r.Post("/chats/{id}/sync",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  tag,err:=a.Pool.Exec(r.Context(),`UPDATE sync_checkpoints s SET next_scan_at=now() FROM backup_policies p
   WHERE s.chat_id=$1 AND p.chat_id=s.chat_id AND (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.enabled) AND (p.backup_mode<>'history' OR NOT s.history_complete)`,id)
  if err!=nil||tag.RowsAffected()!=1{fail(w);return};reply(w,map[string]bool{"ok":true})
 })
 // Rescan only within the existing immutable scope. Resetting the cursor
 // deliberately revisits source messages, not media tasks or remote objects.
 r.Post("/chats/{id}/rescan-history",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r)
  var req struct{Confirm bool `json:"confirm"`}
  if err!=nil||decode(w,r,&req)!=nil||!req.Confirm{fail(w);return}
  ctx:=r.Context()
  tx,err:=a.Pool.Begin(ctx);if err!=nil{fail(w);return};defer tx.Rollback(ctx)
  var locked int64
  if err=tx.QueryRow(ctx,"SELECT id FROM telegram_chats WHERE id=$1 FOR UPDATE",id).Scan(&locked);err!=nil{fail(w);return}
  var mode,state string
  var boundary int64
  err=tx.QueryRow(ctx,"SELECT backup_mode,desired_state,coalesce(boundary_message_id,0) FROM backup_policies WHERE chat_id=$1 FOR UPDATE",id).Scan(&mode,&state,&boundary)
  if err!=nil{fail(w);return}
  if state!="running"||(mode!="all"&&mode!="history"){http.Error(w,"rescan requires running history-capable backup policy",409);return}
  var before any
  if mode=="history"&&boundary<2147483647{before=boundary+1}
  // Bump generation even when the previous cursor equals the reset cursor;
  // a stale in-flight page cannot commit to the new traversal.
  _,err=tx.Exec(ctx,`INSERT INTO sync_checkpoints(chat_id,history_before_id,scan_generation)
   VALUES($1,$2,1) ON CONFLICT(chat_id) DO UPDATE SET incremental_high_water=0,
   history_before_id=EXCLUDED.history_before_id,scan_high_water=0,history_complete=false,
   history_scanned_messages=0,last_scan_error=NULL,last_scan_error_at=NULL,
   scan_generation=sync_checkpoints.scan_generation+1,next_scan_at=now()`,id,before)
  if err!=nil{fail(w);return}
  if tx.Commit(ctx)!=nil{fail(w);return}
  reply(w,map[string]bool{"ok":true})
 })
 // Persist cancellation and signal active River transfers in the same transaction.
 // Lock the media first, as admission and stage handoff also update that row.
 r.Post("/tasks/{id}/cancel",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  ctx:=r.Context()
  tx,err:=a.Pool.Begin(ctx);if err!=nil{fail(w);return};defer tx.Rollback(ctx)
  var state string;var cancelled bool
  if err=tx.QueryRow(ctx,"SELECT state,cancelled_at IS NOT NULL FROM media_files WHERE id=$1 FOR UPDATE",id).Scan(&state,&cancelled);err!=nil{fail(w);return}
  if cancelled{
   var pending bool
   if err=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM river_job j WHERE j.state IN ('available','pending','running','retryable','scheduled') AND ((j.kind='media_download' AND j.args->>'media_id'=$1::bigint::text) OR (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=$1 AND p.id::text=j.args->>'replica_id'))))`,id).Scan(&pending);err!=nil{fail(w);return}
   reply(w,map[string]bool{"ok":true,"cancellation_pending":pending});return
  }
  if state=="completed"||state=="cleanup_pending"||state=="blocked"{http.Error(w,"task cannot be cancelled",409);return}
  running,err:=a.cancelMediaJobs(ctx,tx,id);if err!=nil{fail(w);return}
  if tx.Commit(ctx)!=nil{fail(w);return};reply(w,map[string]bool{"ok":true,"cancellation_pending":running})
 })
 // Permanently exclude only undispatched/unuploaded media. The exclusion and
 // queue cancellation are committed atomically; the cleanup worker waits for
 // any in-flight download to release its staging files.
 r.Post("/tasks/ignore",func(w http.ResponseWriter,r *http.Request){
  var req struct{IDs []int64 `json:"ids"`;Confirm bool `json:"confirm"`}
  if decode(w,r,&req)!=nil||!req.Confirm||len(req.IDs)==0||len(req.IDs)>50{fail(w);return}
  seen:=make(map[int64]bool,len(req.IDs))
  for _,id:=range req.IDs{if id<=0||seen[id]{fail(w);return};seen[id]=true}
  if a.Engine==nil||a.Engine.Jobs==nil{http.Error(w,"worker unavailable",503);return}
  ctx:=r.Context()
  tx,err:=a.Pool.Begin(ctx);if err!=nil{fail(w);return};defer tx.Rollback(ctx)
  rows,err:=tx.Query(ctx,`SELECT f.id,f.message_id,f.attachment_key,f.state,f.local_path IS NOT NULL,
   EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=f.id AND p.state<>'pending'),
   EXISTS(SELECT 1 FROM backup_exclusions x WHERE x.message_id=f.message_id
    AND x.attachment_key=CASE WHEN left(f.attachment_key,6)='photo:' THEN regexp_replace(f.attachment_key,'[^:]+$','') ELSE f.attachment_key END)
   FROM media_files f WHERE f.id=ANY($1::bigint[]) ORDER BY f.id FOR UPDATE OF f`,req.IDs)
  if err!=nil{fail(w);return}
  type candidate struct{id,message int64;key,state string;hasLocal,remoteTouched,excluded bool}
  var tasks []candidate
  for rows.Next(){
   var item candidate
   if err=rows.Scan(&item.id,&item.message,&item.key,&item.state,&item.hasLocal,&item.remoteTouched,&item.excluded);err!=nil{rows.Close();fail(w);return}
   tasks=append(tasks,item)
  }
  err=rows.Err();rows.Close();if err!=nil{fail(w);return}
  if len(tasks)!=len(req.IDs){http.Error(w,"ignore_task_not_found",404);return}
  for _,item:=range tasks{
   if item.excluded{http.Error(w,"task_already_excluded",409);return}
   if item.hasLocal||item.remoteTouched||(item.state!="failed"&&item.state!="blocked"&&item.state!="discovered"&&item.state!="downloading"&&item.state!="retry_wait"){
    http.Error(w,"ignore_task_not_eligible",409);return
   }
  }
  for _,item:=range tasks{
   if _,err=tx.Exec(ctx,`INSERT INTO backup_exclusions(message_id,attachment_key,reason)
    VALUES($1,$2,'user') ON CONFLICT(message_id,attachment_key) DO NOTHING`,item.message,backup.ExclusionKey(item.key));err!=nil{fail(w);return}
   if _,err=a.cancelMediaJobs(ctx,tx,item.id);err!=nil{fail(w);return}
   if err=queue.EnqueueTx(ctx,a.Engine.Jobs,tx,queue.CleanupArgs{MediaID:item.id});err!=nil{fail(w);return}
  }
  if tx.Commit(ctx)!=nil{fail(w);return}
  reply(w,map[string]any{"ok":true,"ignored_count":len(tasks),"cleanup_pending":true})
 })
 // Undoing an exclusion never auto-enqueues work. Cleanup must settle first;
 // the operator can then use the existing explicit retry action if desired.
 r.Post("/tasks/{id}/unignore",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  var req struct{Confirm bool `json:"confirm"`}
  if decode(w,r,&req)!=nil||!req.Confirm{fail(w);return}
  ctx:=r.Context()
  tx,err:=a.Pool.Begin(ctx);if err!=nil{fail(w);return};defer tx.Rollback(ctx)
  var message int64
  var key,local string
  err=tx.QueryRow(ctx,`SELECT f.message_id,f.attachment_key,coalesce(f.local_path,'')
   FROM media_files f JOIN backup_exclusions x ON x.message_id=f.message_id
    AND x.attachment_key=CASE WHEN left(f.attachment_key,6)='photo:' THEN regexp_replace(f.attachment_key,'[^:]+$','') ELSE f.attachment_key END
   WHERE f.id=$1 FOR UPDATE OF f`,id).Scan(&message,&key,&local)
  if errors.Is(err,pgx.ErrNoRows){http.NotFound(w,r);return}
  if err!=nil{fail(w);return}
  var cleanupPending bool
  err=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM river_job j WHERE j.kind='media_cleanup'
   AND j.args->>'media_id'=$1::bigint::text AND j.state IN ('available','pending','running','retryable','scheduled'))`,id).Scan(&cleanupPending)
  if err!=nil{fail(w);return}
  if cleanupPending||local!=""{http.Error(w,"ignore_cleanup_pending",409);return}
  tag,err:=tx.Exec(ctx,"DELETE FROM backup_exclusions WHERE message_id=$1 AND attachment_key=$2",message,backup.ExclusionKey(key))
  if err!=nil{fail(w);return}
  if tag.RowsAffected()!=1{http.NotFound(w,r);return}
  if tx.Commit(ctx)!=nil{fail(w);return}
  reply(w,map[string]bool{"ok":true})
 })
 // Explicitly discard only a cancelled, settled download's unpublished prefix.
 r.Post("/tasks/{id}/discard-partial",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  var req struct{Confirm bool `json:"confirm"`}
  if decode(w,r,&req)!=nil||!req.Confirm{fail(w);return}
  ctx:=r.Context()
  tx,err:=a.Pool.Begin(ctx);if err!=nil{fail(w);return};defer tx.Rollback(ctx)
  var state string;var cancelled,hasLocal bool
  if err=tx.QueryRow(ctx,"SELECT state,cancelled_at IS NOT NULL,local_path IS NOT NULL FROM media_files WHERE id=$1 FOR UPDATE",id).Scan(&state,&cancelled,&hasLocal);err!=nil{fail(w);return}
  if !cancelled||hasLocal||(state!="discovered"&&state!="downloading"&&state!="retry_wait"){http.Error(w,"only cancelled unpublished downloads can be cleared",409);return}
  var active bool
  if err=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM river_job j WHERE j.state IN ('available','pending','running','retryable','scheduled')
   AND ((j.kind IN ('media_download','media_cleanup') AND j.args->>'media_id'=$1::bigint::text)
   OR (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=$1 AND p.id::text=j.args->>'replica_id'))))`,id).Scan(&active);err!=nil{fail(w);return}
  if active{http.Error(w,"task still active",409);return}
  removed,err:=transfer.DiscardInactiveResume(a.Engine.Root,id)
  if err!=nil{http.Error(w,"partial cannot be safely discarded",409);return}
  if tx.Commit(ctx)!=nil{fail(w);return}
  reply(w,map[string]any{"ok":true,"removed_bytes":removed})
 })
 r.Post("/tasks/{id}/retry",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  tx,err:=a.Pool.Begin(r.Context());if err!=nil{fail(w);return};defer tx.Rollback(r.Context())
  // Acquire the shared admission lock before chat/media rows, matching
  // scheduler order. All manual downloads compete for the same windows.
  if err=backup.LockDownloadAdmission(r.Context(),tx);err!=nil{fail(w);return}
  // Serialize retry with group stop/restart before locking the media.
  var chatID int64
  if err=tx.QueryRow(r.Context(),`SELECT c.id FROM telegram_chats c JOIN messages m ON m.chat_id=c.id JOIN media_files f ON f.message_id=m.id WHERE f.id=$1 FOR UPDATE OF c`,id).Scan(&chatID);err!=nil{fail(w);return}
  var stopped bool
  if err=tx.QueryRow(r.Context(),"SELECT stopped_at IS NOT NULL FROM backup_policies WHERE chat_id=$1",chatID).Scan(&stopped);err!=nil{fail(w);return}
  if stopped{http.Error(w,"retry_group_stopped",409);return}
  var state string;var cancelled,enqueued,excluded bool
  if err=tx.QueryRow(r.Context(),`SELECT f.state,f.cancelled_at IS NOT NULL,f.download_enqueued,
   EXISTS(SELECT 1 FROM backup_exclusions x WHERE x.message_id=f.message_id
    AND x.attachment_key=CASE WHEN left(f.attachment_key,6)='photo:' THEN regexp_replace(f.attachment_key,'[^:]+$','') ELSE f.attachment_key END)
   FROM media_files f WHERE f.id=$1 FOR UPDATE`,id).Scan(&state,&cancelled,&enqueued,&excluded);err!=nil||state=="completed"||state=="blocked"{fail(w);return}
  if excluded{http.Error(w,"task_excluded",409);return}
  // A manual retry must respect the same provider and policy gates as a
  // scheduled retry. Worker-side gates remain authoritative if state changes.
  var blockedReason string
  err=tx.QueryRow(r.Context(),`SELECT CASE
   WHEN $2='cleanup_pending' THEN ''
   WHEN $2 IN ('discovered','downloading','retry_wait') THEN CASE
    WHEN NOT (p.desired_state='running' OR (p.desired_state='legacy_partial' AND p.download_enabled)) OR NOT c.enabled THEN 'retry_group_paused'
    WHEN NOT t.enabled THEN 'retry_account_disabled'
    WHEN t.auth_required THEN 'retry_telegram_auth'
    WHEN t.flood_wait_until>now() THEN 'retry_telegram_rate_limit'
    WHEN t.network_wait_until>now() THEN 'retry_telegram_network'
    WHEN NOT EXISTS(SELECT 1 FROM storage_remotes sr WHERE sr.id=p.remote_id AND sr.enabled) THEN 'retry_storage_disabled'
    WHEN EXISTS(SELECT 1 FROM storage_remotes sr WHERE sr.id=p.remote_id AND sr.cooldown_until>now()) THEN 'retry_storage_cooldown'
    ELSE '' END
   WHEN $2 IN ('downloaded','uploading','verifying') THEN CASE
    WHEN NOT (p.desired_state='running' OR (p.desired_state='legacy_partial' AND p.upload_enabled)) THEN 'retry_group_paused'
    WHEN EXISTS(SELECT 1 FROM media_replicas rp JOIN storage_remotes sr ON sr.id=rp.remote_id WHERE rp.media_id=$3 AND rp.state<>'verified' AND NOT sr.enabled) THEN 'retry_storage_disabled'
    WHEN EXISTS(SELECT 1 FROM media_replicas rp JOIN storage_remotes sr ON sr.id=rp.remote_id WHERE rp.media_id=$3 AND rp.state<>'verified' AND sr.cooldown_until>now()) THEN 'retry_storage_cooldown'
    ELSE '' END
   ELSE 'retry_stage_invalid' END FROM backup_policies p JOIN telegram_chats c ON c.id=p.chat_id
   JOIN telegram_accounts t ON t.id=c.account_id WHERE p.chat_id=$1`,chatID,state,id).Scan(&blockedReason)
  if err!=nil{fail(w);return}
  if blockedReason!=""{http.Error(w,blockedReason,409);return}
  if (state=="discovered"||state=="downloading"||state=="retry_wait")&&!(cancelled&&!enqueued&&state=="discovered"){
   room,err:=backup.ManualDownloadRoom(r.Context(),tx,chatID)
   if err!=nil{fail(w);return}
   if !room{http.Error(w,"retry_window_full",409);return}
  }
  // Never recreate work while an active job exists. A single delayed job
  // can be promoted through River's transactional retry API, preserving ID.
  active,err:=activeMediaJob(r.Context(),tx,id);if err!=nil{fail(w);return}
  if active{
   if cancelled{http.Error(w,"retry_task_active",409);return}
   var jobID int64
   err=tx.QueryRow(r.Context(),`SELECT j.id FROM river_job j WHERE
    j.state IN ('retryable','scheduled') AND j.attempted_at IS NOT NULL AND j.scheduled_at>now()
    AND ((j.kind='media_download' AND j.args->>'media_id'=$1::bigint::text AND $2 IN ('discovered','downloading','retry_wait'))
    OR (j.kind='media_upload' AND $2 IN ('downloaded','uploading','verifying') AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=$1 AND p.state<>'verified' AND p.id::text=j.args->>'replica_id'))
    OR (j.kind='media_cleanup' AND $2='cleanup_pending' AND j.args->>'media_id'=$1::bigint::text))
    ORDER BY j.id LIMIT 1 FOR UPDATE OF j`,id,state).Scan(&jobID)
   if errors.Is(err,pgx.ErrNoRows){http.Error(w,"retry_task_active",409);return}
   if err!=nil{fail(w);return}
   var count int
   err=tx.QueryRow(r.Context(),`SELECT count(*) FROM river_job j WHERE j.state IN ('available','pending','running','retryable','scheduled')
    AND ((j.kind IN ('media_download','media_cleanup') AND j.args->>'media_id'=$1::bigint::text)
    OR (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=$1 AND p.id::text=j.args->>'replica_id')))`,id).Scan(&count)
   if err!=nil{fail(w);return}
   if count!=1{http.Error(w,"retry_multiple_active",409);return}
   if _,err=a.Engine.Jobs.JobRetryTx(r.Context(),tx,jobID);err!=nil{fail(w);return}
   if tx.Commit(r.Context())!=nil{fail(w);return}
   reply(w,map[string]bool{"ok":true});return
  }
  if cancelled&&!enqueued&&state=="discovered"{
   if _,err=tx.Exec(r.Context(),"UPDATE media_files SET cancelled_at=NULL,updated_at=now() WHERE id=$1",id);err!=nil{fail(w);return}
   if tx.Commit(r.Context())!=nil{fail(w);return};reply(w,map[string]bool{"ok":true});return
  }
  var jobID int64
  err=tx.QueryRow(r.Context(),`SELECT j.id FROM river_job j WHERE j.state IN ('discarded','cancelled')
  AND (($2 IN ('discovered','downloading','retry_wait') AND j.kind='media_download' AND j.args->>'media_id'=$1::bigint::text)
  OR ($2 IN ('downloaded','uploading','verifying') AND j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=$1 AND p.state<>'verified' AND p.id::text=j.args->>'replica_id'))
  OR ($2='cleanup_pending' AND j.kind='media_cleanup' AND j.args->>'media_id'=$1::bigint::text))
  ORDER BY j.id DESC LIMIT 1 FOR UPDATE`,id,state).Scan(&jobID)
  if errors.Is(err,pgx.ErrNoRows)&&(cancelled||enqueued){
   // River may have expired a terminal job. Recreate the pending stage
   // from durable business state rather than the lifetime of a queue row.
   // An ordinary discovered item that has never been admitted stays under
   // normal scheduler control.
   switch state{
   case "discovered","downloading","retry_wait":
    if err=queue.EnqueueTx(r.Context(),a.Engine.Jobs,tx,queue.DownloadArgs{MediaID:id});err!=nil{fail(w);return}
    if _,err=tx.Exec(r.Context(),"UPDATE media_files SET download_enqueued=true WHERE id=$1",id);err!=nil{fail(w);return}
   case "downloaded","uploading","verifying":
    rows,err:=tx.Query(r.Context(),"SELECT id FROM media_replicas WHERE media_id=$1 AND state<>'verified'",id);if err!=nil{fail(w);return}
    var ids []int64
    for rows.Next(){var replica int64;if err=rows.Scan(&replica);err!=nil{rows.Close();fail(w);return};ids=append(ids,replica)}
    err=rows.Err();rows.Close();if err!=nil||len(ids)==0{fail(w);return}
    for _,replica:=range ids{if err=queue.EnqueueTx(r.Context(),a.Engine.Jobs,tx,queue.UploadArgs{ReplicaID:replica});err!=nil{fail(w);return}}
   case "cleanup_pending":
    if err=queue.EnqueueTx(r.Context(),a.Engine.Jobs,tx,queue.CleanupArgs{MediaID:id});err!=nil{fail(w);return}
   default:http.Error(w,"retry_stage_invalid",409);return
   }
   // River uniqueness can return an old job without inserting new work.
   // Do not clear durable cancellation or report success unless an active
   // stage exists after insertion, inside this same transaction.
   active,err=activeMediaJob(r.Context(),tx,id);if err!=nil{fail(w);return}
   if !active{http.Error(w,"retry_queue_rejected",409);return}
   if _,err=tx.Exec(r.Context(),"UPDATE media_files SET cancelled_at=NULL,updated_at=now() WHERE id=$1",id);err!=nil{fail(w);return}
   if tx.Commit(r.Context())!=nil{fail(w);return};reply(w,map[string]bool{"ok":true});return
  }
  if err!=nil{http.Error(w,"retry_no_terminal_job",409);return}
  if _,err=a.Engine.Jobs.JobRetryTx(r.Context(),tx,jobID);err!=nil{fail(w);return}
  if cancelled{if _,err=tx.Exec(r.Context(),"UPDATE media_files SET cancelled_at=NULL,updated_at=now() WHERE id=$1",id);err!=nil{fail(w);return}}
  if tx.Commit(r.Context())!=nil{fail(w);return};reply(w,map[string]bool{"ok":true})
 })
 r.Get("/tasks/{id}/errors",func(w http.ResponseWriter,r *http.Request){
  id,err:=idParam(r);if err!=nil{fail(w);return}
  ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
  var raw []byte
  err=a.Pool.QueryRow(ctx,`SELECT coalesce(json_agg(x ORDER BY x.id DESC),'[]'::json) FROM
   (SELECT id,stage,diagnostic,created_at FROM transfer_error_history WHERE media_id=$1
    AND created_at>=now()-interval '30 days' ORDER BY id DESC LIMIT 50) x`,id).Scan(&raw)
  if err!=nil{http.Error(w,"error history unavailable",503);return}
  w.Header().Set("Content-Type","application/json")
  w.Header().Set("Cache-Control","no-store")
  _,_=w.Write(raw)
 })
 r.Get("/capabilities",func(w http.ResponseWriter,r *http.Request){reply(w,map[string]any{"workers_enabled":true,"sync_mode":"realtime+polling","storage_config":"encrypted Drive OAuth token","google_oauth":a.OAuth!=nil})})
}

func(a *Actions)accountExists(ctx context.Context,id int64)bool{
 var exists bool
 return a.Pool.QueryRow(ctx,"SELECT EXISTS(SELECT 1 FROM telegram_accounts WHERE id=$1)",id).Scan(&exists)==nil&&exists
}

 // Caller holds the media row lock; this preserves the ordering with worker handoffs.
func(a *Actions)cancelMediaJobs(ctx context.Context,tx pgx.Tx,id int64)(bool,error){
 rows,err:=tx.Query(ctx,`SELECT j.id,j.state::text FROM river_job j
 WHERE j.state IN ('available','pending','running','retryable','scheduled')
 AND ((j.kind='media_download' AND j.args->>'media_id'=$1::bigint::text)
 OR (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=$1 AND p.id::text=j.args->>'replica_id')))
 ORDER BY j.id FOR UPDATE OF j`,id)
 if err!=nil{return false,err}
 var ids []int64;var running bool
 for rows.Next(){var jobID int64;var state string;if err=rows.Scan(&jobID,&state);err!=nil{rows.Close();return false,err};ids=append(ids,jobID);running=running||state=="running"}
 err=rows.Err();rows.Close();if err!=nil{return false,err}
 for _,jobID:=range ids{if _,err=a.Engine.Jobs.JobCancelTx(ctx,tx,jobID);err!=nil{return false,err}}
 _,err=tx.Exec(ctx,"UPDATE media_files SET cancelled_at=now(),updated_at=now() WHERE id=$1",id)
 return running,err
}

func activeMediaJob(ctx context.Context,tx pgx.Tx,id int64)(bool,error){
 var active bool
 err:=tx.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM river_job j
 WHERE j.state IN ('available','pending','running','retryable','scheduled')
 AND ((j.kind IN ('media_download','media_cleanup') AND j.args->>'media_id'=$1::bigint::text)
 OR (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=$1 AND p.id::text=j.args->>'replica_id'))))`,id).Scan(&active)
 return active,err
}
