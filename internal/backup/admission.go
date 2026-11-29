package backup

import (
 "context"
 "time"

 "github.com/hctty27/telegram-backup/internal/queue"
 "github.com/jackc/pgx/v5"
 "github.com/riverqueue/river"
)

const (
 HistoryHighWater = 500
 HistoryLowWater = 200
 DownloadWindow = 8
 ChatDownloadWindow = 4
 ChatDelayedDownloadLimit = 100
 HistoryPriorityAgeSeconds = 300
 RecoveryAdmissionWindow = 1
)

// The application owns these job kinds and numeric JSON IDs. Count only
// nonterminal River jobs; failed/discarded work must not permanently stall a scan.
const activeJobsSQL = `SELECT j.id,j.kind,j.state,j.scheduled_at,f.id AS media_id,m.chat_id
 FROM river_job j
 JOIN media_files f ON f.id=CASE
 WHEN j.kind IN ('media_download','media_cleanup') THEN (j.args->>'media_id')::bigint
 WHEN j.kind='media_upload' THEN (SELECT p.media_id FROM media_replicas p WHERE p.id=(j.args->>'replica_id')::bigint)
 END
 JOIN messages m ON m.id=f.message_id
 WHERE j.kind IN ('media_download','media_upload','media_cleanup')
 AND j.state IN ('available','pending','running','retryable','scheduled')`

// Admit only as much durable work as each chat has room for. Discovery does not
// insert jobs directly, so live events can be stored without overflowing River.
// The single scheduler owns admission; existing jobs survive upgrades and pauses.
// Serialize scheduler and administrator download admissions before either
// acquires media locks. This is an application-owned transaction lock; River
// still owns execution concurrency and due jobs can become runnable later.
func LockDownloadAdmission(ctx context.Context,tx pgx.Tx)error{
 _,err:=tx.Exec(ctx,"SELECT pg_advisory_xact_lock(7612943,1)")
 return err
}

// Caller holds LockDownloadAdmission. Manual promotion must not bypass the
// same runnable windows that normal discovery uses. Existing delayed jobs
// do not count until due, so promotion needs a free slot as well.
func ManualDownloadRoom(ctx context.Context,tx pgx.Tx,chat int64)(bool,error){
 settings,err:=LoadAdmissionSettings(ctx,tx);if err!=nil{return false,err}
 var allowed bool
 err=tx.QueryRow(ctx,`WITH active AS (`+activeJobsSQL+`), runnable AS (
 SELECT a.media_id,a.chat_id,c.account_id FROM active a JOIN backup_policies p ON p.chat_id=a.chat_id
 JOIN telegram_chats c ON c.id=a.chat_id JOIN telegram_accounts t ON t.id=c.account_id
 WHERE a.kind='media_download' AND NOT (a.state IN ('retryable','scheduled') AND a.scheduled_at>now())
 AND t.enabled AND NOT t.auth_required AND t.flood_wait_until<=now() AND t.network_wait_until<=now()
 AND (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.download_enabled))
 SELECT count(DISTINCT media_id)<$2 AND count(DISTINCT media_id) FILTER(WHERE chat_id=$1)<$3
 AND (NOT EXISTS(SELECT 1 FROM telegram_chats c JOIN telegram_accounts t ON t.id=c.account_id WHERE c.id=$1
 AND (t.network_wait_until>'-infinity'::timestamptz OR t.flood_wait_until>now()-interval '60 seconds'))
 OR (SELECT count(DISTINCT a.media_id) FROM active a JOIN telegram_chats c ON c.id=a.chat_id
 WHERE c.account_id=(SELECT account_id FROM telegram_chats WHERE id=$1)
 AND a.kind='media_download' AND NOT (a.state IN ('retryable','scheduled') AND a.scheduled_at>now()))<$4)
 FROM runnable`,chat,settings.DownloadWindow,settings.ChatDownloadWindow,RecoveryAdmissionWindow).Scan(&allowed)
 return allowed,err
}

func(e *Engine) admit(ctx context.Context,tx pgx.Tx)error{
 if err:=LockDownloadAdmission(ctx,tx);err!=nil{return err}
 settings,err:=LoadAdmissionSettings(ctx,tx);if err!=nil{return err}
 // Keep the normal download queue shallow. Future delayed jobs release
 // admission capacity, but remain active for total history/backlog budgets.
 // Due retries count again; River's fixed worker limit bounds execution.
 // The delayed cap stops unbounded admission when files repeatedly fail.
 rows,err:=tx.Query(ctx,`WITH active AS (`+activeJobsSQL+`),
 counts AS (SELECT chat_id,count(DISTINCT media_id) AS n,
 count(DISTINCT media_id) FILTER(WHERE kind='media_download' AND NOT (state IN ('retryable','scheduled') AND scheduled_at>now())) AS downloads,
 count(DISTINCT media_id) FILTER(WHERE kind='media_download' AND state IN ('retryable','scheduled') AND scheduled_at>now()) AS delayed FROM active GROUP BY chat_id),
 global_capacity AS (SELECT greatest(0,$2-count(DISTINCT a.media_id)) AS n FROM active a
 JOIN backup_policies p ON p.chat_id=a.chat_id
 JOIN telegram_chats c ON c.id=a.chat_id JOIN telegram_accounts t ON t.id=c.account_id
 WHERE a.kind='media_download' AND NOT (a.state IN ('retryable','scheduled') AND a.scheduled_at>now()) AND t.enabled AND NOT t.auth_required AND t.flood_wait_until<=now() AND t.network_wait_until<=now() AND (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.download_enabled)),
 account_counts AS (
 SELECT c.account_id,count(DISTINCT a.media_id) AS downloads FROM active a JOIN telegram_chats c ON c.id=a.chat_id
 WHERE a.kind='media_download' AND NOT (a.state IN ('retryable','scheduled') AND a.scheduled_at>now()) GROUP BY c.account_id),
 candidates AS (
 SELECT f.id,m.chat_id,c.account_id,
 (t.network_wait_until>'-infinity'::timestamptz OR t.flood_wait_until>now()-interval '60 seconds') AS recovering,
 row_number() OVER(PARTITION BY m.chat_id ORDER BY
 CASE WHEN f.discovered_live OR f.created_at<=now()-make_interval(secs=>$4) THEN 0 ELSE 1 END,f.id) AS rn
 FROM media_files f JOIN messages m ON m.id=f.message_id
 JOIN backup_policies p ON p.chat_id=m.chat_id
 JOIN telegram_chats c ON c.id=m.chat_id JOIN telegram_accounts t ON t.id=c.account_id
 JOIN storage_remotes r ON r.id=p.remote_id
 WHERE r.enabled AND r.cooldown_until<=now() AND t.enabled AND c.enabled AND NOT t.auth_required AND t.flood_wait_until<=now() AND t.network_wait_until<=now() AND NOT f.download_enqueued AND f.state='discovered' AND f.cancelled_at IS NULL AND (p.desired_state='running' OR p.desired_state='legacy_partial' AND p.download_enabled)
 ),
 eligible AS (
 SELECT c.*,coalesce(a.downloads,0) AS chat_downloads,
 row_number() OVER(PARTITION BY c.account_id ORDER BY c.rn,coalesce(a.downloads,0),c.id) AS account_rank
 FROM candidates c LEFT JOIN counts a ON a.chat_id=c.chat_id
 WHERE coalesce(a.delayed,0)<$5 AND c.rn<=greatest(0,least($1-coalesce(a.n,0),$3-coalesce(a.downloads,0))))
 SELECT c.id FROM eligible c LEFT JOIN account_counts ac ON ac.account_id=c.account_id
 WHERE NOT c.recovering OR c.account_rank<=greatest(0,$6-coalesce(ac.downloads,0))
 ORDER BY c.rn,c.chat_downloads,c.id LIMIT (SELECT n FROM global_capacity)`,HistoryHighWater,settings.DownloadWindow,settings.ChatDownloadWindow,settings.HistoryPriorityAgeSeconds,ChatDelayedDownloadLimit,RecoveryAdmissionWindow)
 if err!=nil{return err}
 var ids []int64
 for rows.Next(){var id int64;if err=rows.Scan(&id);err!=nil{rows.Close();return err};ids=append(ids,id)}
 err=rows.Err();rows.Close();if err!=nil{return err}
 for _,id:=range ids{
  tag,err:=tx.Exec(ctx,`UPDATE media_files SET download_enqueued=true WHERE id=$1 AND NOT download_enqueued AND state='discovered' AND cancelled_at IS NULL`,id)
  if err!=nil{return err}
  if tag.RowsAffected()==1{if err=queue.EnqueueTx(ctx,e.Jobs,tx,queue.DownloadArgs{MediaID:id});err!=nil{return err}}
 }
 return nil
}

func historyWait(backpressured bool,pending int64)bool{
 if backpressured{return pending>HistoryLowWater}
 return pending>=HistoryHighWater
}

// Called while the policy and checkpoint are locked. Never move the cursor
// when deferring a page; the same page will be fetched after capacity returns.
func(e *Engine) historyBudget(ctx context.Context,tx pgx.Tx,chat int64)(bool,error){
 var held bool
 var pending int64
 err:=tx.QueryRow(ctx,`WITH active AS (`+activeJobsSQL+`)
 SELECT s.history_backpressured,
 (SELECT count(DISTINCT media_id) FROM active WHERE chat_id=$1)+
 (SELECT count(*) FROM media_files f JOIN messages m ON m.id=f.message_id
 WHERE m.chat_id=$1 AND NOT f.download_enqueued AND f.state='discovered' AND f.cancelled_at IS NULL)
 FROM sync_checkpoints s WHERE s.chat_id=$1`,chat).Scan(&held,&pending)
 if err!=nil{return false,err}
 wait:=historyWait(held,pending)
 _,err=tx.Exec(ctx,`UPDATE sync_checkpoints SET history_backpressured=$2,
 next_scan_at=CASE WHEN $2 THEN now()+interval '30 seconds' ELSE next_scan_at END WHERE chat_id=$1`,chat,wait)
 return wait,err
}

func transferPaused(enabled bool)error{
 if !enabled{return river.JobSnooze(30*time.Second)}
 return nil
}

type QueueStats struct{
 WaitingDownload int64 `json:"waiting_download"`
 Downloading int64 `json:"downloading"`
 WaitingUpload int64 `json:"waiting_upload"`
 Uploading int64 `json:"uploading"`
 Cleanup int64 `json:"cleanup"`
 Completed int64 `json:"completed"`
 Failed int64 `json:"failed"`
 Cancelled int64 `json:"cancelled"`
 Cancelling int64 `json:"cancelling"`
 PendingBytes int64 `json:"pending_bytes"`
 Backpressured bool `json:"backpressured"`
 HistoryPending int64 `json:"history_pending"`
 HistoryHighWater int `json:"history_high_water"`
 HistoryLowWater int `json:"history_low_water"`
}

func(e *Engine) ChatQueueStats(ctx context.Context,chat int64)(QueueStats,error){
 s:=QueueStats{HistoryHighWater:HistoryHighWater,HistoryLowWater:HistoryLowWater}
 err:=e.Pool.QueryRow(ctx,`WITH active AS (`+activeJobsSQL+`),
 media AS (SELECT f.* FROM media_files f JOIN messages m ON m.id=f.message_id WHERE m.chat_id=$1),
 status AS (SELECT media_id,
 bool_or(kind='media_download' AND state='running') AS downloading,
 bool_or(kind='media_download' AND state<>'running') AS waiting_download,
 bool_or(kind='media_upload' AND state='running') AS uploading,
 bool_or(kind='media_upload' AND state<>'running') AS waiting_upload,
 bool_or(kind='media_cleanup') AS cleanup
 FROM active WHERE chat_id=$1 GROUP BY media_id)
 SELECT
 count(*) FILTER(WHERE f.cancelled_at IS NULL AND ((NOT f.download_enqueued AND f.state='discovered') OR coalesce(j.waiting_download,false))),
 count(*) FILTER(WHERE f.cancelled_at IS NULL AND coalesce(j.downloading,false)),
 count(*) FILTER(WHERE f.cancelled_at IS NULL AND coalesce(j.waiting_upload,false)),
 count(*) FILTER(WHERE f.cancelled_at IS NULL AND coalesce(j.uploading,false)),
 count(*) FILTER(WHERE coalesce(j.cleanup,false)),
 count(*) FILTER(WHERE f.state='completed'),
 count(*) FILTER(WHERE f.cancelled_at IS NULL AND (f.state IN ('failed','blocked') OR (f.download_enqueued AND f.state<>'completed' AND j.media_id IS NULL))),
 count(*) FILTER(WHERE f.cancelled_at IS NOT NULL AND j.media_id IS NULL),
 count(*) FILTER(WHERE f.cancelled_at IS NOT NULL AND j.media_id IS NOT NULL),
 coalesce(sum(f.expected_bytes) FILTER(WHERE f.cancelled_at IS NULL AND f.state NOT IN ('completed','blocked','failed') AND (j.media_id IS NOT NULL OR NOT f.download_enqueued)),0)::bigint,
 coalesce((SELECT history_backpressured FROM sync_checkpoints WHERE chat_id=$1),false),
 count(*) FILTER(WHERE j.media_id IS NOT NULL OR (NOT f.download_enqueued AND f.state='discovered' AND f.cancelled_at IS NULL))
 FROM media f LEFT JOIN status j ON j.media_id=f.id`,chat).Scan(&s.WaitingDownload,&s.Downloading,&s.WaitingUpload,&s.Uploading,&s.Cleanup,&s.Completed,&s.Failed,&s.Cancelled,&s.Cancelling,&s.PendingBytes,&s.Backpressured,&s.HistoryPending)
 return s,err
}
