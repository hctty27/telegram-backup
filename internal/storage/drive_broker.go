package storage

import (
 "context"
 "errors"
 "net/http"
 "time"
)

// The existing per-remote lock now protects credentials and fault metadata,
// not file streaming. It also coordinates with legacy connection tests.
type driveRemoteState struct{
 id int64
 encrypted []byte
 wait float64
 code string
 failures,level int
 generation int64
}
func(m *Managed)loadDriveState(ctx context.Context,name string)(driveRemoteState,error){
 var s driveRemoteState
 err:=m.Pool.QueryRow(ctx,"SELECT id,config_ciphertext,CASE WHEN cooldown_until>now() THEN extract(epoch FROM cooldown_until-now())::float8 ELSE 0 END,cooldown_code,network_failures,cooldown_level,drive_fault_generation FROM storage_remotes WHERE name=$1 AND kind='drive' AND enabled AND key_version=1",name).Scan(&s.id,&s.encrypted,&s.wait,&s.code,&s.failures,&s.level,&s.generation)
 if err!=nil{return s,errors.New("managed remote unavailable")}
 return s,nil
}
func(s driveRemoteState)backoff()error{
 if s.wait>0{return &BackoffError{Code:FaultCode(s.code),Wait:time.Duration(s.wait*float64(time.Second))+time.Second}}
 return nil
}
func(m *Managed)driveCredentialsLocked(ctx context.Context,name string,s driveRemoteState)(driveCredentials,error){
 var c driveCredentials
 plain,err:=m.Box.Open(purpose(name),s.encrypted);if err!=nil{return c,errors.New("could not open managed Drive credentials")};defer clear(plain)
 c,err=parseDriveCredentials(name,plain);if err!=nil{return c,err}
 if c.fresh(time.Now())&&s.code!=string(Authorization){return c,nil}
 client:=&http.Client{Timeout:15*time.Second,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
 c,err=refreshDriveToken(ctx,client,c,time.Now())
 if err!=nil{return c,err}
 updated,err:=c.encode();if err!=nil{return c,err};defer clear(updated)
 sealed,err:=m.Box.Seal(purpose(name),updated);if err!=nil{return c,errors.New("could not seal refreshed Drive credentials")}
 // Do not discard a rotated refresh token merely because the caller stopped.
 save,cancel:=context.WithTimeout(context.WithoutCancel(ctx),5*time.Second);defer cancel()
 tag,err:=m.Pool.Exec(save,"UPDATE storage_remotes SET config_ciphertext=$2 WHERE id=$1 AND config_ciphertext=$3 AND key_version=1",s.id,sealed,s.encrypted)
 if err!=nil||tag.RowsAffected()!=1{return c,errors.New("could not persist refreshed Drive credentials")}
 return c,nil
}
func(m *Managed)recordDriveOutcomeLocked(ctx context.Context,s driveRemoteState,opErr error)error{
 if e:=s.backoff();e!=nil{return e}
 // Hold the remote gate while publishing the shared state, including when
 // the originating worker has been cancelled. The caller owns this gate.
 save,cancel:=context.WithTimeout(context.WithoutCancel(ctx),5*time.Second);defer cancel()
 var provider *ProviderError
 if errors.As(opErr,&provider){
  failures:=0
  if provider.Code==NetworkFailure{failures=networkFailureCount(s.failures,s.code!="")}
  level:=0
  if s.code!=""&&(provider.Code==RateLimited||provider.Code==NetworkFailure){level=min(5,s.level+1)}
  if wait:=recoveryDelay(provider.Code,level);wait>0&&(provider.Code!=NetworkFailure||failures>=3){
   tag,err:=m.Pool.Exec(save,"UPDATE storage_remotes SET cooldown_until=greatest(cooldown_until,now()+make_interval(secs=>$2)),cooldown_code=$3,network_failures=$4,cooldown_level=$5,drive_fault_generation=drive_fault_generation+1 WHERE id=$1 AND drive_fault_generation=$6",s.id,wait.Seconds(),string(provider.Code),failures,level,s.generation)
   if err!=nil||tag.RowsAffected()!=1{return errors.New("could not persist shared Drive cooldown")}
   return &BackoffError{Code:provider.Code,Wait:wait}
  }
  if provider.Code==NetworkFailure{
   tag,err:=m.Pool.Exec(save,"UPDATE storage_remotes SET network_failures=$2 WHERE id=$1 AND drive_fault_generation=$3",s.id,failures,s.generation)
   if err!=nil||tag.RowsAffected()!=1{return errors.New("could not persist Drive failure count")}
  }
 }else if opErr==nil{
  tag,err:=m.Pool.Exec(save,"UPDATE storage_remotes SET network_failures=0,cooldown_level=0,cooldown_code='',cooldown_until='-infinity' WHERE id=$1 AND drive_fault_generation=$2 AND cooldown_until<=now()",s.id,s.generation)
  if err!=nil||tag.RowsAffected()!=1{return errors.New("could not clear Drive fault state")}
 }else if s.failures>0&&s.code==""&&!errors.Is(opErr,context.Canceled){
  tag,err:=m.Pool.Exec(save,"UPDATE storage_remotes SET network_failures=0 WHERE id=$1 AND drive_fault_generation=$2",s.id,s.generation)
  if err!=nil||tag.RowsAffected()!=1{return errors.New("could not reset Drive failure count")}
 }
 return opErr
}
func(m *Managed)driveAccess(ctx context.Context,name string)(string,int64,error){
 release,err:=m.lock(ctx,name);if err!=nil{return "",0,err};defer release()
 if err=ctx.Err();err!=nil{return "",0,err}
 s,err:=m.loadDriveState(ctx,name);if err!=nil{return "",0,err}
 if err=s.backoff();err!=nil{return "",0,err}
 c,err:=m.driveCredentialsLocked(ctx,name,s)
 if err!=nil{return "",0,m.recordDriveOutcomeLocked(ctx,s,err)}
 // The first request after a cooldown performs one short recovery probe
 // under the credential gate. Other workers cannot bypass it.
 if s.code!=""{
  root:=c.config.RootFolderID;if root==""{root="root"}
  probe,cancel:=context.WithTimeout(ctx,20*time.Second)
  d:=newDriveHTTP(func(context.Context)(string,error){return c.token.Access,nil},nil)
  obj,probeErr:=d.get(probe,root);cancel()
  if probeErr==nil&&(!validDriveID(obj.ID)||obj.Trashed||obj.MIME!=driveFolderMIME){probeErr=errors.New("Drive root unavailable")}
  if err=m.recordDriveOutcomeLocked(ctx,s,probeErr);err!=nil{return "",0,err}
 }
 return c.token.Access,s.generation,nil
}

// Each file gets its own sequential request client. Sibling file uploads can
// execute HTTP requests at the same time, but all acquire fresh credentials
// from the same broker and publish their outcomes through one remote gate.
func(m *Managed)newManagedDrive(name string)*driveHTTP{
 var generation int64
 return newDriveHTTP(func(ctx context.Context)(string,error){
  token,g,err:=m.driveAccess(ctx,name);generation=g;return token,err
 },func(ctx context.Context,opErr error)error{
  save,cancel:=context.WithTimeout(context.WithoutCancel(ctx),5*time.Second);defer cancel()
  release,err:=m.lock(save,name);if err!=nil{return err};defer release()
  s,err:=m.loadDriveState(save,name);if err!=nil{return err}
  if backoff:=s.backoff();backoff!=nil{return backoff}
  // A response from before a circuit transition cannot clear or reopen
  // the newer generation. Successful data may be verified normally.
  if generation!=s.generation||s.code!=""{
   if opErr==nil&&s.code==""{return nil}
   code:=FaultCode(s.code);if code==""{code=NetworkFailure}
   return &BackoffError{Code:code,Wait:time.Second}
  }
  return m.recordDriveOutcomeLocked(save,s,opErr)
 })
}
func(m *Managed)nativeRoot(ctx context.Context,name string)(int64,string,error){
 release,err:=m.lock(ctx,name);if err!=nil{return 0,"",err};defer release()
 s,err:=m.loadDriveState(ctx,name);if err!=nil{return 0,"",err}
 if err=s.backoff();err!=nil{return 0,"",err}
 plain,err:=m.Box.Open(purpose(name),s.encrypted);if err!=nil{return 0,"",errors.New("could not open managed Drive credentials")};defer clear(plain)
 c,err:=parseDriveCredentials(name,plain);if err!=nil{return 0,"",err}
 root:=c.config.RootFolderID;if root==""{root="root"}
 return s.id,root,nil
}
