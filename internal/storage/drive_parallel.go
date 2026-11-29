package storage

import (
 "context"
 "errors"
 "path"
 "strings"
 "sync"
 "unicode/utf8"

 "github.com/jackc/pgx/v5"
 "github.com/hctty27/telegram-backup/internal/monitor"
)

// Path gate protects an entire preflight/create/verify operation. Prefix
// conflicts also wait: a file and a folder cannot race for the same name.
// Unrelated files may upload at the same time. Entries are removed on release.
type drivePathGate struct{
 mu sync.Mutex
 active map[string]map[string]chan struct{}
}
func(g *drivePathGate)lock(ctx context.Context,remote,key string)(func(),error){
 for{
  if err:=ctx.Err();err!=nil{return nil,err}
  g.mu.Lock()
  var wait chan struct{}
  for k,ch:=range g.active[remote]{
   if k==key||strings.HasPrefix(k,key+"/")||strings.HasPrefix(key,k+"/"){wait=ch;break}
  }
  if wait==nil{
   if g.active==nil{g.active=make(map[string]map[string]chan struct{})}
   if g.active[remote]==nil{g.active[remote]=make(map[string]chan struct{})}
   done:=make(chan struct{});g.active[remote][key]=done
   g.mu.Unlock()
   var once sync.Once
   return func(){once.Do(func(){
    g.mu.Lock();defer g.mu.Unlock()
    delete(g.active[remote],key)
    if len(g.active[remote])==0{delete(g.active,remote)}
    close(done)
   })},nil
  }
  g.mu.Unlock()
  select{case <-wait:case <-ctx.Done():return nil,ctx.Err()}
 }
}
func(m *Managed)driveIntent(ctx context.Context,remote int64,parent,name,kind string)(string,error){
 var id,storedKind string
 err:=m.Pool.QueryRow(ctx,"SELECT object_id,kind FROM drive_object_intents WHERE remote_id=$1 AND parent_id=$2 AND object_name=$3",remote,parent,name).Scan(&id,&storedKind)
 if errors.Is(err,pgx.ErrNoRows){return "",nil}
 if err!=nil{return "",errors.New("could not read Drive object intent")}
 if storedKind!=kind||!validDriveID(id){return "",errors.New("Drive object intent conflicts with destination")}
 return id,nil
}
func(m *Managed)allocateDriveIntent(ctx context.Context,d *driveHTTP,remote int64,parent,name,kind string)(string,error){
 id,err:=m.driveIntent(ctx,remote,parent,name,kind)
 if err!=nil||id!=""{return id,err}
 id,err=d.generateID(ctx);if err!=nil{return "",err}
 // The generated ID is committed before any create request. A crash or
 // ambiguous provider response cannot authorize a replacement ID.
 _,err=m.Pool.Exec(ctx,"INSERT INTO drive_object_intents(remote_id,parent_id,object_name,object_id,kind) VALUES($1,$2,$3,$4,$5) ON CONFLICT(remote_id,parent_id,object_name) DO NOTHING",remote,parent,name,id,kind)
 if err!=nil{return "",errors.New("could not persist Drive object intent")}
 id,err=m.driveIntent(ctx,remote,parent,name,kind)
 if err==nil&&id==""{err=errors.New("Drive object intent missing")}
 return id,err
}
func folderMatches(f driveObject,parent,name,id string)bool{
 return validDriveID(f.ID)&&f.MIME==driveFolderMIME&&!f.Trashed&&f.Name==name&&len(f.Parents)==1&&f.Parents[0]==parent&&(id==""||id==f.ID)
}
func(m *Managed)resolveDriveFolder(ctx context.Context,d *driveHTTP,remote int64,parent,name string)(string,error){
 id,err:=m.driveIntent(ctx,remote,parent,name,"folder");if err!=nil{return "",err}
 matches,err:=d.find(ctx,parent,name);if err!=nil{return "",err}
 if len(matches)==1{
  if !folderMatches(matches[0],parent,name,id){return "",errors.New("Drive parent folder conflict")}
  return matches[0].ID,nil
 }
 if id==""{id,err=m.allocateDriveIntent(ctx,d,remote,parent,name,"folder");if err!=nil{return "",err}}
 f,err:=d.createFolder(ctx,id,parent,name);if err!=nil{return "",err}
 if !folderMatches(f,parent,name,id){return "",errors.New("Drive created folder identity mismatch")}
 // Re-list to detect an externally-created same-name directory. If the
 // provider has not exposed the directory yet, retry using the same ID.
 matches,err=d.find(ctx,parent,name);if err!=nil{return "",err}
 if len(matches)!=1||!folderMatches(matches[0],parent,name,id){return "",errors.New("Drive parent folder not uniquely visible")}
 return id,nil
}

type driveTarget struct{remote int64;parent,name,id string;existing *driveObject}
func(m *Managed)prepareDriveTarget(ctx context.Context,d *driveHTTP,p preparedUpload)(driveTarget,error){
 var target driveTarget
 remote,root,err:=m.nativeRoot(ctx,p.remote);if err!=nil{return target,err}
 // Serialize folder resolution/creation and the preflight inventory. Do
 // not hold this gate while uploading file data.
 release,err:=m.lock(ctx,"\x00namespace:"+p.remote);if err!=nil{return target,err};defer release()
 obj,err:=d.get(ctx,root);if err!=nil{return target,err}
 if !validDriveID(obj.ID)||obj.Trashed||obj.MIME!=driveFolderMIME||(root!="root"&&root!=obj.ID){return target,errors.New("Drive root identity mismatch")}
 parent:=obj.ID
 components:=strings.Split(p.key,"/")
 for _,name:=range components[:len(components)-1]{
  parent,err=m.resolveDriveFolder(ctx,d,remote,parent,name);if err!=nil{return target,err}
 }
 target.remote=remote
 target.parent=parent
 target.name=path.Base(p.key)
 target.id,err=m.driveIntent(ctx,remote,parent,target.name,"file");if err!=nil{return target,err}
 matches,err:=d.find(ctx,parent,target.name);if err!=nil{return target,err}
 if len(matches)==1{
  if target.id!=""&&matches[0].ID!=target.id{return target,errors.New("Drive destination conflicts with persisted intent")}
  target.existing=&matches[0]
  return target,nil
 }
 if target.id==""{
  target.id,err=m.allocateDriveIntent(ctx,d,remote,parent,target.name,"file")
  if err!=nil{return target,err}
 }else{
  // A prior upload may have completed before its response was lost.
  // Do not create another object if the known ID already exists but
  // exact-name inventory has not caught up.
  _,err=d.get(ctx,target.id)
  if err==nil{return target,errors.New("Drive object not yet uniquely visible")}
  if !driveStatus(err,404){return target,err}
 }
 return target,nil
}
func(m *Managed)uploadDriveParallel(ctx context.Context,p preparedUpload)(Verified,error){
 if !utf8.ValidString(p.key){return Verified{},errors.New("invalid UTF-8 Drive destination")}
 monitor.SetPhase(ctx,monitor.WaitingStorage)
 release,err:=m.drivePaths.lock(ctx,p.remote,p.key);if err!=nil{return Verified{},err};defer release()
 monitor.SetPhase(ctx,monitor.CheckingRemote)
 d:=m.newManagedDrive(p.remote)
 target,err:=m.prepareDriveTarget(ctx,d,p);if err!=nil{return Verified{},err}
 if target.existing!=nil{
  monitor.SetPhase(ctx,monitor.Verifying)
  v,err:=d.verify(ctx,*target.existing,target.parent,target.name,p)
  if err!=nil{return Verified{},err}
  if target.id!=""{if err=m.clearDriveSession(ctx,target.remote,target.id);err!=nil{return Verified{},err}}
  return v,nil
 }
 // Each file has an independent upload session. Shared credential and
 // fault state is consulted before every HTTP request.
 store:=&managedDriveSession{m:m,remote:target.remote,id:target.id,prepared:p}
 f,err:=d.uploadResumable(ctx,target.id,target.parent,target.name,p,store);if err!=nil{return Verified{},err}
 if f.ID!=target.id{return Verified{},errors.New("Drive upload returned unexpected object")}
 monitor.SetPhase(ctx,monitor.Verifying)
 matches,err:=d.find(ctx,target.parent,target.name);if err!=nil{return Verified{},err}
 if len(matches)!=1||matches[0].ID!=target.id{return Verified{},errors.New("uploaded Drive object is not uniquely visible")}
 v,err:=d.verify(ctx,matches[0],target.parent,target.name,p)
 if err!=nil{return Verified{},err}
 if err=m.clearDriveSession(ctx,target.remote,target.id);err!=nil{return Verified{},err}
 return v,nil
}
