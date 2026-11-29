package storage

import (
 "context"
 "encoding/json"
 "errors"
 "fmt"
 "os"
 "path/filepath"
 "regexp"
 "strings"
 "sync"
 "syscall"
 "time"

 "github.com/hctty27/telegram-backup/internal/security"
 "github.com/jackc/pgx/v5/pgxpool"
)

type DriveConfig struct {
 Name string `json:"name"`
 ClientID string `json:"client_id"`
 ClientSecret string `json:"client_secret"`
 Token string `json:"token"`
 RootFolderID string `json:"root_folder_id"`
}
var safeCredential=regexp.MustCompile("^[A-Za-z0-9_.-]+$")
func ValidateDriveCredentials(c DriveConfig)error{
 if !remoteName.MatchString(c.Name)||len(c.ClientID)>256||len(c.ClientSecret)>256||
 !safeCredential.MatchString(c.ClientID)||!strings.HasSuffix(c.ClientID,".apps.googleusercontent.com")||
 !safeCredential.MatchString(c.ClientSecret)||
 (c.RootFolderID!=""&&(!safeCredential.MatchString(c.RootFolderID)||len(c.RootFolderID)>256)){
  return errors.New("invalid Drive configuration")
 }
 return nil
}
func driveINI(c DriveConfig)([]byte,error){
 if err:=ValidateDriveCredentials(c);err!=nil{return nil,err}
 if len(c.Token)>32<<10{return nil,errors.New("token too large")}
 var token struct{
  AccessToken string `json:"access_token"`
  RefreshToken string `json:"refresh_token"`
  TokenType string `json:"token_type"`
  Expiry time.Time `json:"expiry"`
 }
 if err:=json.Unmarshal([]byte(c.Token),&token);err!=nil||token.RefreshToken==""||token.AccessToken==""{
  return nil,errors.New("valid rclone OAuth token with refresh token required")
 }
 normalized,err:=json.Marshal(token);if err!=nil{return nil,err}
 return []byte(fmt.Sprintf("[%s]\ntype = drive\nclient_id = %s\nclient_secret = %s\nscope = drive\ntoken = %s\nroot_folder_id = %s\n",c.Name,c.ClientID,c.ClientSecret,normalized,c.RootFolderID)),nil
}

// Managed stores one encrypted rclone INI per remote. Each invocation uses a
// private directory on tmpfs and persists refreshed OAuth tokens even when
// an upload fails. Serializing by name avoids stale-token write races.
type Managed struct{
 Pool *pgxpool.Pool
 Box *security.Box
 TempRoot string
 mu sync.Mutex
 gates map[string]chan struct{}
 drivePaths drivePathGate
 ParallelDrive bool
}
func(m *Managed)lock(ctx context.Context,name string)(func(),error){
 m.mu.Lock()
 if m.gates==nil{m.gates=make(map[string]chan struct{})}
 g:=m.gates[name];if g==nil{g=make(chan struct{},1);m.gates[name]=g}
 m.mu.Unlock()
 select{case g<-struct{}{}:return func(){<-g},nil;case <-ctx.Done():return nil,ctx.Err()}
}
func purpose(name string)string{return "rclone-remote:"+name+":v1"}
func(m *Managed)tempConfig(plain []byte)(string,func(),error){
 root:=m.TempRoot;if root==""{root="/dev/shm"}
 var stat syscall.Statfs_t
 if err:=syscall.Statfs(root,&stat);err!=nil||stat.Type!=0x01021994{return "",nil,errors.New("rclone credential temp root must be tmpfs")}
 dir,err:=os.MkdirTemp(root,"tgb-rclone-");if err!=nil{return "",nil,err}
 cleanup:=func(){_ = os.RemoveAll(dir)}
 path:=filepath.Join(dir,"rclone.conf")
 if err=os.WriteFile(path,plain,0600);err!=nil{cleanup();return "",nil,err}
 return path,cleanup,nil
}
func readConfig(path string)([]byte,error){
 st,err:=os.Lstat(path)
 if err!=nil||!st.Mode().IsRegular()||st.Mode().Perm()&0077!=0||st.Size()>128<<10||st.Size()==0{return nil,errors.New("invalid refreshed config")}
 return os.ReadFile(path)
}
func(m *Managed)CreateDrive(ctx context.Context,c DriveConfig)error{
 plain,err:=driveINI(c);if err!=nil{return err};defer clear(plain)
 release,err:=m.lock(ctx,c.Name);if err!=nil{return err};defer release()
 var exists bool
 if err=m.Pool.QueryRow(ctx,"SELECT EXISTS(SELECT 1 FROM storage_remotes WHERE name=$1)",c.Name).Scan(&exists);err!=nil{return err}
 if exists{return errors.New("remote already exists; create a new unique name")}
 p,cleanup,err:=m.tempConfig(plain);if err!=nil{return err};defer cleanup()
 r:=&Rclone{Config:p}
 if err=r.TestRemote(ctx,c.Name);err!=nil{return err}
 refreshed,err:=readConfig(p);if err!=nil{return err};defer clear(refreshed)
 encrypted,err:=m.Box.Seal(purpose(c.Name),refreshed);if err!=nil{return err}
 _,err=m.Pool.Exec(ctx,"INSERT INTO storage_remotes(name,kind,config_ciphertext,key_version,enabled) VALUES($1,'drive',$2,1,true)",c.Name,encrypted)
 return err
}
func(m *Managed)withRemote(ctx context.Context,name string,fn func(*Rclone)error)error{
 if !remoteName.MatchString(name){return errors.New("invalid remote name")}
 release,err:=m.lock(ctx,name);if err!=nil{return err};defer release()
 var encrypted []byte
 var waitSeconds float64
 var cooldownCode string
 var networkFailures,cooldownLevel int
 if err=m.Pool.QueryRow(ctx,"SELECT config_ciphertext,CASE WHEN cooldown_until>now() THEN extract(epoch FROM cooldown_until-now())::float8 ELSE 0 END,cooldown_code,network_failures,cooldown_level FROM storage_remotes WHERE name=$1 AND kind='drive' AND enabled AND key_version=1",name).Scan(&encrypted,&waitSeconds,&cooldownCode,&networkFailures,&cooldownLevel);err!=nil{return errors.New("managed remote unavailable")}
 if waitSeconds>0{return &BackoffError{Code:FaultCode(cooldownCode),Wait:time.Duration(waitSeconds*float64(time.Second))+time.Second}}
 plain,err:=m.Box.Open(purpose(name),encrypted);if err!=nil{return err};defer clear(plain)
 p,cleanup,err:=m.tempConfig(plain);if err!=nil{return err};defer cleanup()
 opErr:=fn(&Rclone{Config:p})
 // Publish the shared deadline while still holding the per-remote lock,
 // before another upload can make a provider request.
 var provider *ProviderError
 if errors.As(opErr,&provider){
  if provider.Code==NetworkFailure{
   // The existing per-remote lock serializes the first operation after
   // expiration, so a failed probe reopens immediately.
   networkFailures=networkFailureCount(networkFailures,cooldownCode!="")
  }else{networkFailures=0}
  if cooldownCode!=""&&(provider.Code==RateLimited||provider.Code==NetworkFailure){cooldownLevel=min(5,cooldownLevel+1)}else{cooldownLevel=0}
  if wait:=recoveryDelay(provider.Code,cooldownLevel);wait>0&&(provider.Code!=NetworkFailure||networkFailures>=3){
   save,cancel:=context.WithTimeout(context.Background(),5*time.Second)
   tag,dbErr:=m.Pool.Exec(save,"UPDATE storage_remotes SET cooldown_until=greatest(cooldown_until,now()+make_interval(secs=>$2)),cooldown_code=$3,network_failures=$4,cooldown_level=$5,drive_fault_generation=drive_fault_generation+1 WHERE name=$1",name,wait.Seconds(),string(provider.Code),networkFailures,cooldownLevel)
   cancel()
   if dbErr!=nil||tag.RowsAffected()!=1{return errors.New("could not persist storage cooldown")}
   opErr=&BackoffError{Code:provider.Code,Wait:wait}
  }else if provider.Code==NetworkFailure{
   save,cancel:=context.WithTimeout(context.Background(),5*time.Second)
   tag,dbErr:=m.Pool.Exec(save,"UPDATE storage_remotes SET network_failures=$2 WHERE name=$1",name,networkFailures)
   cancel()
   if dbErr!=nil||tag.RowsAffected()!=1{return errors.New("could not persist storage failure count")}
  }
 }else if opErr==nil{
  // Close only on a successful provider operation, not a cancelled or
  // unknown failure. Never shorten an active cooldown.
  save,cancel:=context.WithTimeout(context.Background(),5*time.Second)
  tag,dbErr:=m.Pool.Exec(save,"UPDATE storage_remotes SET network_failures=0,cooldown_level=0,cooldown_code='',cooldown_until='-infinity' WHERE name=$1 AND cooldown_until<=now()",name)
  cancel()
  if dbErr!=nil||tag.RowsAffected()!=1{return errors.New("could not clear storage fault state")}
 }else if networkFailures>0&&cooldownCode==""&&!errors.Is(opErr,context.Canceled){
  save,cancel:=context.WithTimeout(context.Background(),5*time.Second)
  _,dbErr:=m.Pool.Exec(save,"UPDATE storage_remotes SET network_failures=0 WHERE name=$1",name)
  cancel()
  if dbErr!=nil{return errors.New("could not reset storage failure count")}
 }
 // Once the cooldown is persisted, a credential refresh error must not
 // turn a known shared fault into a normal per-file failed attempt.
 refreshError:=func(err error)error{
  var backoff *BackoffError
  if errors.As(opErr,&backoff){return opErr}
  return err
 }
 updated,err:=readConfig(p);if err!=nil{return refreshError(err)};defer clear(updated)
 sealed,err:=m.Box.Seal(purpose(name),updated);if err!=nil{return refreshError(err)}
 // The operation may have been cancelled after OAuth refreshed the token.
 // Persist the refreshed configuration with a separate bounded context.
 save,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
 tag,err:=m.Pool.Exec(save,"UPDATE storage_remotes SET config_ciphertext=$2 WHERE name=$1 AND config_ciphertext=$3 AND key_version=1",name,sealed,encrypted)
 if err!=nil||tag.RowsAffected()!=1{return refreshError(errors.New("could not persist remote credential refresh"))}
 return opErr
}
func(m *Managed)TestRemote(ctx context.Context,name string)error{
 return m.withRemote(ctx,name,func(r *Rclone)error{return r.TestRemote(ctx,name)})
}
func(m *Managed)UploadVerified(ctx context.Context,source,name,key string)(v Verified,err error){
 // Hashing is local and can overlap across upload workers. Native Drive
 // holds the remote gate only for credentials and short metadata operations;
 // legacy rclone remains serialized and must not bypass native intents.
 p,err:=prepareUpload(ctx,source,name,key);if err!=nil{return v,err}
 if m.ParallelDrive{return m.uploadDriveParallel(ctx,p)}
 err=m.withRemote(ctx,name,func(r *Rclone)error{var e error;v,e=r.uploadPrepared(ctx,p);return e})
 return v,err
}
