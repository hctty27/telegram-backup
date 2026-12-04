package api

import(
 "context"
 "encoding/json"
 "errors"
 "io/fs"
 "net/http"
 "strings"
 "strconv"
 "time"

 "github.com/hctty27/telegram-backup/internal/buildinfo"
 "github.com/go-chi/chi/v5"
 "github.com/jackc/pgx/v5/pgxpool"
)

func NewDashboardRouter(pool *pgxpool.Pool,token string,assets fs.FS, additional ...func(chi.Router))(http.Handler,error){
 return NewApplicationRouter(pool,token,assets,nil,additional...)
}

func NewApplicationRouter(pool *pgxpool.Pool,token string,adminAssets,siteAssets fs.FS, additional ...func(chi.Router))(http.Handler,error){
 if pool==nil||adminAssets==nil{return nil,errors.New("database and admin assets required")}
 if len(token)<8{return nil,errors.New("admin token must be at least 8 bytes")}
 auth,err:=newAdminAuth(pool,token);if err!=nil{return nil,err}
 r:=chi.NewRouter()
 r.Get("/api/health",NewRouter().ServeHTTP)
 r.Get("/api/ready",func(w http.ResponseWriter,r *http.Request){
  ctx,cancel:=context.WithTimeout(r.Context(),3*time.Second);defer cancel()
  if pool.Ping(ctx)!=nil{http.Error(w,"database unavailable",503);return}
  w.WriteHeader(204)
 })
 r.Route("/api",func(r chi.Router){
  r.Group(func(r chi.Router){
  r.Use(auth.require)
  r.Get("/auth/session",func(w http.ResponseWriter,r *http.Request){w.WriteHeader(http.StatusNoContent)})
  r.Get("/version",func(w http.ResponseWriter,r *http.Request){
   w.Header().Set("Content-Type","application/json")
   _=json.NewEncoder(w).Encode(buildinfo.Current())
  })
  r.Get("/overview",jsonQuery(pool,`SELECT json_build_object(
   'accounts',(SELECT count(*) FROM telegram_accounts),
   'chats',(SELECT count(*) FROM backup_policies p JOIN telegram_chats c ON c.id=p.chat_id WHERE p.desired_state='running' AND c.enabled AND NOT (p.backup_mode='history' AND EXISTS(SELECT 1 FROM sync_checkpoints sc WHERE sc.chat_id=c.id AND sc.history_complete) AND NOT EXISTS(SELECT 1 FROM media_files f JOIN messages m ON m.id=f.message_id WHERE m.chat_id=c.id AND f.state<>'completed'))),
   'completed',(SELECT count(*) FROM media_files WHERE state='completed'),
   'active',(SELECT count(DISTINCT f.id) FROM media_files f JOIN river_job j ON
    (j.kind='media_download' AND j.args->>'media_id'=f.id::text) OR
    (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=f.id AND p.id::text=j.args->>'replica_id'))
    WHERE f.cancelled_at IS NULL AND j.state='running'),
   'failed',(SELECT count(*) FROM media_files WHERE cancelled_at IS NULL AND state IN ('failed','blocked')),
   'staged_bytes',(SELECT coalesce(sum(staged_bytes),0) FROM media_files),
   'verified_bytes',(SELECT coalesce(sum(m.expected_bytes),0) FROM media_files m WHERE m.state='completed')
  )`))
  r.Get("/accounts",recordPageQuery(pool,`SELECT id::text,display_name,enabled,created_at,
   CASE WHEN NOT enabled THEN 'disabled' WHEN auth_required THEN 'telegram_auth_required' WHEN flood_wait_until>now() AND flood_wait_until>=network_wait_until THEN 'telegram_rate_limit'
   WHEN network_wait_until>now() THEN 'telegram_network' ELSE 'ready' END AS service_state,
   CASE WHEN greatest(flood_wait_until,network_wait_until)>now() THEN greatest(flood_wait_until,network_wait_until) END AS cooldown_until_at FROM telegram_accounts`,"display_name","enabled::text"))
  r.Get("/chats",recordPageQuery(pool,`SELECT * FROM (SELECT c.id::text,c.title,c.peer_kind,c.enabled,p.remote_id::text,p.scan_interval_seconds,p.download_enabled,p.upload_enabled,p.stopped_at,p.desired_state,p.backup_mode,p.boundary_message_id,p.media_mask,
 coalesce(sc.history_complete,false) AS history_complete,
 sc.history_before_id,sc.incremental_high_water,sc.history_scanned_messages,sc.scan_generation,
 sc.updated_at AS checkpoint_updated_at,sc.next_scan_at,sc.last_scan_error,sc.last_scan_error_at,
 CASE WHEN p.chat_id IS NULL THEN 'unconfigured'
 WHEN p.backup_mode='new' THEN 'new_only'
 WHEN sc.history_complete THEN 'complete'
 WHEN p.desired_state NOT IN ('running','legacy_partial') OR NOT c.enabled OR NOT a.enabled OR NOT r.enabled THEN 'paused'
 WHEN a.auth_required THEN 'auth_required'
 WHEN greatest(a.flood_wait_until,a.network_wait_until)>now() THEN 'cooldown'
 WHEN sc.history_backpressured THEN 'backpressure'
 WHEN sj.state='running' THEN 'scanning'
 WHEN sj.state='retryable' OR (sj.state='scheduled' AND sj.attempted_at IS NOT NULL) THEN 'retry_wait'
 WHEN sc.last_scan_error IS NOT NULL THEN 'scan_error'
 ELSE 'waiting' END AS history_scan_state,
 CASE WHEN greatest(a.flood_wait_until,a.network_wait_until)>now() THEN greatest(a.flood_wait_until,a.network_wait_until) END AS history_cooldown_until_at,
 CASE WHEN sj.state IN ('scheduled','retryable') THEN sj.scheduled_at END AS scan_retry_at,
 (p.desired_state='paused' AND EXISTS(
 SELECT 1 FROM media_files pf JOIN messages pm ON pm.id=pf.message_id JOIN river_job pj ON
 ((pj.kind='media_download' AND pj.args->>'media_id'=pf.id::text) OR
 (pj.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas pr WHERE pr.media_id=pf.id AND pr.id::text=pj.args->>'replica_id')))
 WHERE pm.chat_id=c.id AND pj.state='running')) AS pause_pending,
 (p.backup_mode='history' AND EXISTS(SELECT 1 FROM sync_checkpoints sc WHERE sc.chat_id=c.id AND sc.history_complete)) AS history_scan_complete,
 (p.backup_mode='history' AND EXISTS(SELECT 1 FROM sync_checkpoints sc WHERE sc.chat_id=c.id AND sc.history_complete)
 AND NOT EXISTS(SELECT 1 FROM media_files hf JOIN messages hm ON hm.id=hf.message_id WHERE hm.chat_id=c.id AND hf.state<>'completed')) AS history_backup_complete,
 EXISTS(SELECT 1 FROM media_files f JOIN messages m ON m.id=f.message_id JOIN river_job j ON
 ((j.kind='media_download' AND j.args->>'media_id'=f.id::text) OR (j.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas rp WHERE rp.media_id=f.id AND rp.id::text=j.args->>'replica_id')))
 WHERE m.chat_id=c.id AND f.cancelled_at IS NOT NULL AND j.state IN ('available','pending','running','retryable','scheduled')) AS cancellation_pending FROM telegram_chats c LEFT JOIN backup_policies p ON p.chat_id=c.id
 LEFT JOIN sync_checkpoints sc ON sc.chat_id=c.id
 LEFT JOIN telegram_accounts a ON a.id=c.account_id LEFT JOIN storage_remotes r ON r.id=p.remote_id
 LEFT JOIN LATERAL(SELECT j.state,j.attempted_at,j.scheduled_at FROM river_job j WHERE j.kind='telegram_sync'
 AND j.args->>'chat_id'=c.id::text AND j.state IN ('available','pending','running','retryable','scheduled')
 ORDER BY j.id DESC LIMIT 1) sj ON true) AS chats`,"title",`CASE
 WHEN remote_id IS NULL THEN '未配置'
 WHEN desired_state='stopped' THEN CASE WHEN cancellation_pending THEN '停止中' ELSE '已停止' END
 WHEN desired_state='running' THEN CASE WHEN history_backup_complete THEN '已完成' ELSE '已启用' END
 WHEN desired_state='paused' THEN CASE WHEN pause_pending THEN '暂停中' ELSE '已暂停' END
 ELSE '旧策略部分启用' END`))
  taskRecords:=`SELECT f.id::text,f.filename,CASE WHEN ex.excluded IS TRUE THEN 'excluded' WHEN f.cancelled_at IS NOT NULL AND EXISTS(SELECT 1 FROM river_job cj WHERE cj.state IN ('available','pending','running','retryable','scheduled') AND ((cj.kind='media_download' AND cj.args->>'media_id'=f.id::text) OR (cj.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas cp WHERE cp.media_id=f.id AND cp.id::text=cj.args->>'replica_id')))) THEN 'cancel_requested' WHEN f.cancelled_at IS NOT NULL THEN 'cancelled'
   WHEN f.state NOT IN ('blocked','completed') AND f.download_enqueued AND NOT coalesce(j.state IN ('available','pending','running','retryable','scheduled'),false) THEN 'failed'
   WHEN f.state IN ('blocked','completed') THEN f.state
   WHEN j.state='running' THEN CASE j.kind WHEN 'media_download' THEN 'downloading' WHEN 'media_upload' THEN 'uploading' ELSE 'cleanup_pending' END
   WHEN j.state='retryable' OR (j.state='scheduled' AND j.attempted_at IS NOT NULL) THEN 'retry_wait'
   WHEN j.state IN ('available','pending','scheduled') THEN CASE j.kind WHEN 'media_download' THEN 'waiting_download' WHEN 'media_upload' THEN 'waiting_upload' ELSE 'cleanup_pending' END
   ELSE f.state END AS state,f.expected_bytes,f.updated_at,
   CASE WHEN ex.excluded IS TRUE THEN '用户已永久忽略'
    WHEN f.cancelled_at IS NULL AND f.state NOT IN ('blocked','completed') AND f.download_enqueued AND NOT coalesce(j.state IN ('available','pending','running','retryable','scheduled'),false)
    THEN coalesce(nullif(f.last_error,''),CASE WHEN j.state='discarded' THEN '旧版本未记录具体失败原因' ELSE 'task inactive; retry required' END)
    WHEN j.state='retryable' OR (j.state='scheduled' AND j.attempted_at IS NOT NULL) THEN coalesce(nullif(f.last_error,''), '等待队列重试或延迟执行；未记录具体原因')
    ELSE f.last_error END AS last_error,c.title AS chat_title,
   m.telegram_message_id::text AS telegram_message_id,m.sent_at,m.grouped_id::text AS grouped_id,m.message_text,c.id::text AS chat_id,c.account_id::text AS account_id,
   (SELECT display_name FROM telegram_accounts WHERE id=c.account_id) AS account_name,
   CASE WHEN c.peer_kind='channel' AND c.peer_id>0 THEN 'https://t.me/c/'||c.peer_id::text||'/'||m.telegram_message_id::text||CASE WHEN coalesce(m.grouped_id,0)<>0 THEN '?single' ELSE '' END END AS message_link,
   (ex.excluded IS NULL AND f.state NOT IN ('blocked','completed') AND (f.cancelled_at IS NOT NULL OR f.download_enqueued) AND NOT coalesce(j.state IN ('available','pending','running','retryable','scheduled'),false)) AS can_retry,
   (ex.excluded IS NULL AND f.cancelled_at IS NOT NULL AND f.local_path IS NULL AND f.state IN ('discovered','downloading','retry_wait')) AS can_discard_partial,
   (ex.excluded IS NULL AND f.state IN ('failed','blocked','discovered','downloading','retry_wait') AND f.local_path IS NULL
    AND NOT EXISTS(SELECT 1 FROM media_replicas ip WHERE ip.media_id=f.id AND ip.state<>'pending')) AS can_ignore,
   j.state::text AS queue_state,j.attempt,j.max_attempts,j.kind AS task_stage,j.attempted_at AS last_attempt_at,
   CASE WHEN j.state IN ('retryable','scheduled') THEN j.scheduled_at END AS next_retry_at FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id
   LEFT JOIN LATERAL(SELECT rj.state,rj.attempt,rj.max_attempts,rj.kind,rj.attempted_at,rj.scheduled_at FROM river_job rj
   WHERE (rj.kind IN ('media_download','media_cleanup') AND rj.args->>'media_id'=f.id::text)
   OR (rj.kind='media_upload' AND EXISTS(SELECT 1 FROM media_replicas p WHERE p.media_id=f.id AND p.id::text=rj.args->>'replica_id'))
   ORDER BY (rj.state IN ('available','pending','running','retryable','scheduled')) DESC,(rj.state='running') DESC,rj.id DESC LIMIT 1) j ON true
   LEFT JOIN LATERAL(SELECT true AS excluded FROM backup_exclusions x WHERE x.message_id=m.id
    AND x.attachment_key=CASE WHEN left(f.attachment_key,6)='photo:' THEN regexp_replace(f.attachment_key,'[^:]+$','') ELSE f.attachment_key END LIMIT 1) ex ON true`
  r.Get("/tasks",recordPageQuery(pool,taskRecords+` WHERE f.state<>'completed'`,"concat_ws(' ',filename,chat_title,telegram_message_id,account_name,message_text,grouped_id)","state"))
  r.Get("/tasks/{id}/source",taskSourceQuery(pool,taskRecords))
  r.Get("/archive",mediaPageQuery(pool,`SELECT f.id::text,f.filename,f.state,f.expected_bytes,f.updated_at,c.title AS chat_title FROM media_files f JOIN messages m ON m.id=f.message_id JOIN telegram_chats c ON c.id=m.chat_id WHERE f.state='completed'`))
  for _,register:=range additional{register(r)}
  r.Get("/storage",recordPageQuery(pool,`SELECT id::text,name,kind,enabled,
   CASE WHEN NOT enabled THEN 'disabled' WHEN cooldown_until>now() THEN cooldown_code ELSE 'ready' END AS service_state,
   CASE WHEN cooldown_until>now() THEN cooldown_until END AS cooldown_until_at FROM storage_remotes`,"name","enabled::text"))
  })
  r.Post("/auth/login",auth.login)
  r.Post("/auth/logout",auth.logout)
 })
 adminFileServer:=http.StripPrefix("/admin/",http.FileServerFS(adminAssets))
 adminHandler:=http.HandlerFunc(func(w http.ResponseWriter,req *http.Request){
  setAdminHeaders(w)
  relative:=strings.TrimPrefix(req.URL.Path,"/admin/")
  if relative!=""&&relative!="index.html"{
   if info,statErr:=fs.Stat(adminAssets,relative);statErr==nil&&!info.IsDir(){
    if strings.HasPrefix(relative,"assets/"){w.Header().Set("Cache-Control","public, max-age=31536000, immutable")}
    adminFileServer.ServeHTTP(w,req)
    return
   }
   if strings.HasPrefix(relative,"assets/")||strings.Contains(relative,"."){http.NotFound(w,req);return}
  }
  http.ServeFileFS(w,req,adminAssets,"index.html")
 })
 redirectAdmin:=func(w http.ResponseWriter,req *http.Request){http.Redirect(w,req,"/admin/",http.StatusPermanentRedirect)}
 r.Get("/admin",redirectAdmin)
 r.Head("/admin",redirectAdmin)
 r.Get("/admin/*",adminHandler)
 r.Head("/admin/*",adminHandler)

 if siteAssets!=nil{
  siteFileServer:=http.FileServerFS(siteAssets)
  siteHandler:=http.HandlerFunc(func(w http.ResponseWriter,req *http.Request){
   w.Header().Set("X-Content-Type-Options","nosniff")
   w.Header().Set("X-Frame-Options","DENY")
   w.Header().Set("Referrer-Policy","strict-origin-when-cross-origin")
   w.Header().Set("Permissions-Policy","camera=(), microphone=(), geolocation=()")
   target:=req.Clone(req.Context())
   u:=*req.URL
   switch u.Path{
   case "/":u.Path="/index.html"
   case "/privacy","/privacy/":u.Path="/privacy.html"
   }
   target.URL=&u
   switch req.URL.Path{
   case "/","/privacy","/privacy/":
    w.Header().Set("Content-Security-Policy","default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
    w.Header().Set("Cache-Control","public, max-age=300")
   case "/robots.txt":
    w.Header().Set("Cache-Control","public, max-age=3600")
   default:
    w.Header().Set("Cache-Control","public, max-age=3600")
   }
   siteFileServer.ServeHTTP(w,target)
  })
  r.Get("/",siteHandler)
  r.Head("/",siteHandler)
  r.Get("/*",siteHandler)
  r.Head("/*",siteHandler)
 }else{
  r.Get("/*",http.NotFoundHandler().ServeHTTP)
  r.Head("/*",http.NotFoundHandler().ServeHTTP)
 }
 return r,nil
}

func setAdminHeaders(w http.ResponseWriter){
 w.Header().Set("X-Content-Type-Options","nosniff")
 w.Header().Set("Referrer-Policy","no-referrer")
 w.Header().Set("X-Frame-Options","DENY")
 w.Header().Set("Cache-Control","no-store")
}

// The source view is local database only; never performs a Telegram RPC.
func taskSourceQuery(pool *pgxpool.Pool,base string)http.HandlerFunc{
 return func(w http.ResponseWriter,r *http.Request){
  id,err:=strconv.ParseInt(chi.URLParam(r,"id"),10,64);if err!=nil||id<=0{http.Error(w,"invalid task id",400);return}
  ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
  var data []byte
  err=pool.QueryRow(ctx,`WITH target AS (
   SELECT m.id,m.chat_id,m.grouped_id FROM media_files f JOIN messages m ON m.id=f.message_id WHERE f.id=$1
  ), records AS (`+base+` WHERE EXISTS(SELECT 1 FROM target t WHERE m.chat_id=t.chat_id AND (m.id=t.id OR (t.grouped_id<>0 AND m.grouped_id=t.grouped_id))))
  SELECT json_build_object('rows',coalesce((SELECT json_agg(x ORDER BY x.id::bigint) FROM (SELECT * FROM records ORDER BY id::bigint LIMIT 100)x),'[]'::json),'total',(SELECT count(*) FROM records))`,id).Scan(&data)
  if err!=nil||!json.Valid(data){http.Error(w,"database query unavailable",503);return}
  w.Header().Set("Content-Type","application/json");w.Header().Set("Cache-Control","no-store");_,_=w.Write(data)
 }
}

func jsonQuery(pool *pgxpool.Pool,sql string)http.HandlerFunc{
 return func(w http.ResponseWriter,r *http.Request){
  ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
  var data []byte
  if err:=pool.QueryRow(ctx,sql).Scan(&data);err!=nil||!json.Valid(data){
   http.Error(w,"database query unavailable",503);return
  }
  w.Header().Set("Content-Type","application/json")
  _,_=w.Write(data)
 }
}

 // The legacy no-parameter endpoint returns the most recent 100 rows.
 // The console requests a bounded page with filters applied before pagination.
func mediaPageQuery(pool *pgxpool.Pool,base string)http.HandlerFunc{
 return recordPageQuery(pool,base,"filename||' '||chat_title","state")
}
// searchExpr and stateExpr are fixed SQL expressions supplied by the route,
// never request parameters. Every record projection exposes a numeric ID.
func recordPageQuery(pool *pgxpool.Pool,base,searchExpr,stateExpr string)http.HandlerFunc{
 legacy:=jsonQuery(pool,`SELECT coalesce(json_agg(x ORDER BY x.id::bigint DESC),'[]'::json) FROM (SELECT * FROM (`+base+`) AS records ORDER BY id::bigint DESC LIMIT 100)x`)
 paged:=`WITH records AS (`+base+`), filtered AS (
 SELECT * FROM records WHERE ($1='' OR strpos(lower(coalesce((`+searchExpr+`),'')),lower($1))>0)
 AND ($2='' OR (`+stateExpr+`)=$2)
 ), page AS (SELECT * FROM filtered ORDER BY id::bigint DESC LIMIT $3 OFFSET $4)
 SELECT json_build_object('rows',coalesce((SELECT json_agg(page ORDER BY id::bigint DESC) FROM page),'[]'::json),'total',(SELECT count(*) FROM filtered))`
 return func(w http.ResponseWriter,r *http.Request){
  q:=r.URL.Query()
  if !q.Has("limit")&&!q.Has("offset")&&!q.Has("search")&&!q.Has("state"){legacy(w,r);return}
  limit,offset,err:=mediaPageBounds(q.Get("limit"),q.Get("offset"))
  search,state:=strings.TrimSpace(q.Get("search")),q.Get("state")
  if err!=nil||len(search)>512||len(state)>32{http.Error(w,"invalid media page",400);return}
  ctx,cancel:=context.WithTimeout(r.Context(),10*time.Second);defer cancel()
  var data []byte
  if err=pool.QueryRow(ctx,paged,search,state,limit,offset).Scan(&data);err!=nil||!json.Valid(data){http.Error(w,"database query unavailable",503);return}
  w.Header().Set("Content-Type","application/json")
  w.Header().Set("Cache-Control","no-store")
  _,_=w.Write(data)
 }
}
func mediaPageBounds(rawLimit,rawOffset string)(int64,int64,error){
 limit,offset:=int64(25),int64(0)
 var err error
 if rawLimit!=""{limit,err=strconv.ParseInt(rawLimit,10,64);if err!=nil{return 0,0,err}}
 if rawOffset!=""{offset,err=strconv.ParseInt(rawOffset,10,64);if err!=nil{return 0,0,err}}
 if limit<1||limit>100||offset<0{return 0,0,errors.New("invalid media pagination")}
 return limit,offset,nil
}
