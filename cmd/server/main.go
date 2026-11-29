package main

import (
 "context"
 "errors"
 "encoding/json"
 "log/slog"
 "net"
 "net/http"
 "os"
 "os/signal"
 "path/filepath"
 "regexp"
 "strconv"
 "syscall"
 "time"

 "github.com/hctty27/telegram-backup/internal/api"
 "github.com/hctty27/telegram-backup/internal/backup"
 "github.com/hctty27/telegram-backup/internal/buildinfo"
 "github.com/hctty27/telegram-backup/internal/disk"
 "github.com/hctty27/telegram-backup/internal/monitor"
 "github.com/hctty27/telegram-backup/internal/queue"
 "github.com/hctty27/telegram-backup/internal/security"
 "github.com/hctty27/telegram-backup/internal/storage"
 "github.com/hctty27/telegram-backup/internal/telegram"
 "github.com/hctty27/telegram-backup/web"
 "github.com/jackc/pgx/v5/pgxpool"
)

func main(){
 if len(os.Args)==2&&(os.Args[1]=="--version"||os.Args[1]=="-version"){
  if err:=json.NewEncoder(os.Stdout).Encode(buildinfo.Current());err!=nil{os.Exit(1)};return
 }
 if len(os.Args)==2&&os.Args[1]=="-healthcheck"{
  c:=&http.Client{Timeout:3*time.Second}
  url,err:=healthcheckURL(httpAddress());if err!=nil{os.Exit(1)}
  resp,err:=c.Get(url)
  if err!=nil{os.Exit(1)}
  resp.Body.Close();if resp.StatusCode!=http.StatusNoContent{os.Exit(1)};return
 }
 if err:=run();err!=nil{slog.Error("server stopped","type","configuration or runtime failure");os.Exit(1)}
}
// Native development retains its unprivileged loopback default. The image
// sets TGB_HTTP_ADDR to 0.0.0.0:80; health checks follow the same address.
func httpAddress()string{
 if addr:=os.Getenv("TGB_HTTP_ADDR");addr!=""{return addr};return "127.0.0.1:8080"
}
func healthcheckURL(addr string)(string,error){
 host,port,err:=net.SplitHostPort(addr);if err!=nil{return "",err}
 if host==""||host=="0.0.0.0"{host="127.0.0.1"}else if host=="::"{host="::1"}
 return "http://"+net.JoinHostPort(host,port)+"/api/ready",nil
}
func run()error{
 ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt,syscall.SIGTERM);defer stop()
 addr:=httpAddress()
 var handler http.Handler
 if os.Getenv("TGB_DATABASE_URL")==""{slog.Error("TGB_DATABASE_URL is required");return errors.New("database required")}
 if url:=os.Getenv("TGB_DATABASE_URL");url!=""{
  pool,err:=pgxpool.New(ctx,url);if err!=nil{return err};defer pool.Close()
  check,cancel:=context.WithTimeout(ctx,10*time.Second)
  err=pool.Ping(check);cancel();if err!=nil{return err}
  assets,err:=web.Assets();if err!=nil{return err}
  if os.Getenv("TGB_ENABLE_WORKERS")=="true"{
   box,err:=security.NewBox(os.Getenv("TGB_ENCRYPTION_KEY"));if err!=nil{return err}
   root:=os.Getenv("TGB_DATA_DIR");if root==""{root="/var/lib/telegram-backup"}
   root,err=filepath.Abs(root);if err!=nil{return err}
   stage:=filepath.Join(root,"staging")
   if err=privateDir(root);err!=nil{return err}
   if err=privateDir(stage);err!=nil{return err}
   // A second process must not share this staging directory or account sessions.
   // Keep the OS lock for the complete server lifetime. Deploy exactly one app.
   lock,err:=os.OpenFile(filepath.Join(root,"server.lock"),os.O_CREATE|os.O_RDWR,0600)
   if err!=nil{return err};defer lock.Close()
   if err=syscall.Flock(int(lock.Fd()),syscall.LOCK_EX|syscall.LOCK_NB);err!=nil{return errors.New("another worker owns this data directory")}
   defer syscall.Flock(int(lock.Fd()),syscall.LOCK_UN)
   owner,err:=pool.Acquire(ctx);if err!=nil{return err};defer owner.Release()
   var acquired bool
   if err=owner.QueryRow(ctx,"SELECT pg_try_advisory_lock(7427611001)").Scan(&acquired);err!=nil||!acquired{return errors.New("another database worker owner exists")}
   defer func(){c,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel();_,_=owner.Exec(c,"SELECT pg_advisory_unlock(7427611001)") }()
   // Cancel all application work if the dedicated lock connection is lost.
   watchCtx,cancelWatch:=context.WithCancel(ctx)
   watchDone:=make(chan struct{})
   go func(){
    defer close(watchDone)
    ticker:=time.NewTicker(5*time.Second);defer ticker.Stop()
    for{select{
    case <-watchCtx.Done():return
    case <-ticker.C:
     check,cancel:=context.WithTimeout(watchCtx,3*time.Second)
     err:=owner.Conn().Ping(check);cancel()
     if err!=nil{if watchCtx.Err()==nil{slog.Error("database worker ownership connection lost");stop()};return}
    }}
   }()
   defer func(){cancelWatch();<-watchDone}()
   if err=clearPartials(stage);err!=nil{return err}
   quotaBytes,err:=gibSetting("TGB_CACHE_GIB",10);if err!=nil{return err}
   reserveBytes,err:=gibSetting("TGB_MIN_FREE_GIB",5);if err!=nil{return err}
   q,err:=disk.New(quotaBytes,reserveBytes,func()(disk.Usage,error){return disk.MeasureDirectory(stage)});if err!=nil{return err}
   service:=telegram.New(pool,box)
   login:=telegram.NewLoginManager(ctx,service)
   parallelDrive,err:=parallelDriveSetting();if err!=nil{return err}
   if !parallelDrive{
    var nativeIntents bool
    if err=pool.QueryRow(ctx,"SELECT EXISTS(SELECT 1 FROM drive_object_intents)").Scan(&nativeIntents);err!=nil{return err}
    if nativeIntents{slog.Error("native Drive intents exist; do not disable parallel Drive before reconciling them");return errors.New("parallel Drive required by persisted intents")}
   }
   cloud:=&storage.Managed{Pool:pool,Box:box,ParallelDrive:parallelDrive}
   engine:=&backup.Engine{Pool:pool,Telegram:service,Cloud:cloud,Quota:q,Progress:monitor.New(),Root:stage,MaxFile:quotaBytes}
   limits,err:=workerLimits();if err!=nil{return err}
   jobs,err:=queue.NewWithLimits(pool,engine.Handlers(),limits);if err!=nil{return err};engine.Jobs=jobs
   residentCtx,cancelResidents:=context.WithCancel(ctx)
   residents:=telegram.NewResidents(residentCtx,service,engine.IngestLive)
   service.Residents=residents
   defer func(){cancelResidents();residents.Wait()}()
   actions:=&api.Actions{Pool:pool,Telegram:service,Login:login,Engine:engine,Managed:cloud,CacheBytes:quotaBytes,ReserveBytes:reserveBytes,WorkerLimits:limits}
   if redirect:=os.Getenv("TGB_GOOGLE_REDIRECT_URI");redirect!=""{
    actions.OAuth,err=api.NewDriveOAuth(cloud,redirect);if err!=nil{return err}
   }
   handler,err=api.NewDashboardRouter(pool,os.Getenv("TGB_ADMIN_TOKEN"),assets,actions.Routes)
   if err!=nil{return err}
   if actions.OAuth!=nil{handler=actions.OAuth.Wrap(handler)}
   if err=jobs.Start(ctx);err!=nil{return err}
   defer func(){c,cancel:=context.WithTimeout(context.Background(),20*time.Second);defer cancel();_=jobs.Stop(c)}()
   schedulerCtx,cancelScheduler:=context.WithCancel(ctx)
   schedulerDone:=make(chan struct{})
   defer func(){cancelScheduler();<-schedulerDone}()
   go func(){
    defer close(schedulerDone)
    ticker:=time.NewTicker(backup.SchedulerInterval);defer ticker.Stop()
    for{
     if err:=residents.Reconcile(schedulerCtx);err!=nil&&residentCtx.Err()==nil{slog.Warn("Telegram connection reconciliation failed")}
     if err:=engine.Schedule(schedulerCtx);err!=nil&&ctx.Err()==nil{slog.Warn("backup scheduling failed","type","database or queue error")}
     select{case <-schedulerCtx.Done():return;case <-ticker.C:}
    }
   }()
   slog.Info("realtime and polling backup engine enabled")
  }else{
   handler,err=api.NewDashboardRouter(pool,os.Getenv("TGB_ADMIN_TOKEN"),assets)
   if err!=nil{return err}
   slog.Info("read-only dashboard; workers disabled")
  }
 }
 srv:=&http.Server{Addr:addr,Handler:handler,ReadHeaderTimeout:5*time.Second,ReadTimeout:15*time.Second,WriteTimeout:60*time.Second,IdleTimeout:60*time.Second,MaxHeaderBytes:32<<10}
 errs:=make(chan error,1)
 go func(){info:=buildinfo.Current();slog.Info("listening","addr",addr,"version",info.Version,"commit",info.Commit,"build_time",info.BuildTime);errs<-srv.ListenAndServe()}()
 select{
 case err:=<-errs:if errors.Is(err,http.ErrServerClosed){return nil};return err
 case <-ctx.Done():shutdown,cancel:=context.WithTimeout(context.Background(),10*time.Second);defer cancel();return srv.Shutdown(shutdown)
 }
}

func privateDir(p string)error{
 if err:=os.MkdirAll(p,0700);err!=nil{return err}
 info,err:=os.Lstat(p)
 if err!=nil{return err}
 if !info.IsDir()||info.Mode().Perm()&0077!=0{return errors.New("data directory must be private")}
 return nil
}
// Only obsolete random staging files and incomplete checkpoint writes are removed.
// Stable .resume.part/.resume.json files survive restart.
var partialName=regexp.MustCompile("^([1-9][0-9]*-[0-9]+[.]part|resume-checkpoint-[0-9]+[.]tmp)$")
func clearPartials(root string)error{
 entries,err:=os.ReadDir(root);if err!=nil{return err}
 for _,entry:=range entries{
  if !partialName.MatchString(entry.Name())||!entry.Type().IsRegular(){continue}
  if err=os.Remove(filepath.Join(root,entry.Name()));err!=nil{return err}
 }
 return nil
}

func gibSetting(name string,fallback int64)(int64,error){
 raw:=os.Getenv(name)
 if raw==""{return fallback<<30,nil}
 value,err:=strconv.ParseInt(raw,10,64)
 if err!=nil||value<1||value>1048576{return 0,errors.New("invalid positive GiB setting: "+name)}
 return value<<30,nil
}

func workerLimits()(queue.WorkerLimits,error){
 limits:=queue.DefaultWorkerLimits()
 for _,v:=range []struct{name string;dest *int}{{"TGB_DOWNLOAD_WORKERS",&limits.Download},{"TGB_UPLOAD_WORKERS",&limits.Upload}}{
  if raw:=os.Getenv(v.name);raw!=""{n,err:=strconv.Atoi(raw);if err!=nil{return limits,errors.New("invalid worker setting: "+v.name)};*v.dest=n}
 }
 return limits,limits.Validate()
}

func parallelDriveSetting()(bool,error){
 switch os.Getenv("TGB_DRIVE_PARALLEL_UPLOADS"){
 case "","false":return false,nil
 case "true":return true,nil
 default:return false,errors.New("TGB_DRIVE_PARALLEL_UPLOADS must be true or false")
 }
}
