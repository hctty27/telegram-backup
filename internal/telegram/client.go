package telegram

import(
 "context"
 "errors"
 "fmt"
 "net"
 "sync"
 "syscall"
 "time"
 "github.com/gotd/td/tgerr"

 gotd "github.com/gotd/td/telegram"
 "github.com/gotd/td/tg"
 "github.com/hctty27/telegram-backup/internal/security"
 "github.com/jackc/pgx/v5/pgxpool"
)

type BackoffError struct{ Wait time.Duration; Network bool; Auth bool }
func(e *BackoffError)Error()string{if e.Auth{return "Telegram reauthorization required"};if e.Network{return "Telegram network cooldown active"};return "Telegram rate limit active"}
var errAuthorizationRequired=errors.New("Telegram account not authorized")
func authBackoff()*BackoffError{return &BackoffError{Wait:5*time.Minute,Auth:true}}
func authorizationLost(err error)bool{
 if errors.Is(err,errAuthorizationRequired){return true}
 return tgerr.Is(err,"AUTH_KEY_UNREGISTERED","AUTH_KEY_INVALID","AUTH_KEY_DUPLICATED","SESSION_REVOKED","SESSION_EXPIRED","USER_DEACTIVATED","USER_DEACTIVATED_BAN")
}

type Service struct{
 Pool *pgxpool.Pool
 Box *security.Box
 Residents *Residents
 mu sync.Mutex
 gates map[int64]chan struct{}
}

func New(pool *pgxpool.Pool,box *security.Box)*Service{
 return &Service{Pool:pool,Box:box,gates:make(map[int64]chan struct{})}
}
func(s *Service)gate(id int64)chan struct{}{
 s.mu.Lock();defer s.mu.Unlock()
 if s.gates[id]==nil{s.gates[id]=make(chan struct{},1)}
 return s.gates[id]
}
func(s *Service)CreateAccount(ctx context.Context,appID int,appHash,label string)(int64,error){
 if appID<=0||len(appHash)!=32||len(label)>200{return 0,errors.New("invalid Telegram credentials")}
 tx,err:=s.Pool.Begin(ctx);if err!=nil{return 0,err};defer tx.Rollback(ctx)
 var id int64
 if err=tx.QueryRow(ctx,"INSERT INTO telegram_accounts(api_id,api_hash_ciphertext,display_name) VALUES($1,$2,$3) RETURNING id",appID,[]byte{},label).Scan(&id);err!=nil{return 0,err}
 data,err:=s.Box.Seal(fmt.Sprintf("telegram-api:%d:v1",id),[]byte(appHash));if err!=nil{return 0,err}
 if _,err=tx.Exec(ctx,"UPDATE telegram_accounts SET api_hash_ciphertext=$2 WHERE id=$1",id,data);err!=nil{return 0,err}
 return id,tx.Commit(ctx)
}

// Run owns the session for the duration of one operation. Initially serialize
// account operations, including login; never run two clients on one session.
func(s *Service)Run(ctx context.Context,id int64,updates gotd.UpdateHandler,fn func(context.Context,*gotd.Client)error)error{
 return s.run(ctx,id,updates,false,fn)
}
// Login is the only path permitted through the authorization gate. It still
// honors flood/network cooldowns and owns the same exclusive client lock.
func(s *Service)run(ctx context.Context,id int64,updates gotd.UpdateHandler,login bool,fn func(context.Context,*gotd.Client)error)error{
 g:=s.gate(id)
 select{case g<-struct{}{}:defer func(){<-g}();case <-ctx.Done():return ctx.Err()}
 var appID int
 var enc []byte
 var waitSeconds float64
 var network,authRequired bool
 if err:=s.Pool.QueryRow(ctx,"SELECT api_id,api_hash_ciphertext,CASE WHEN greatest(flood_wait_until,network_wait_until)>now() THEN extract(epoch FROM greatest(flood_wait_until,network_wait_until)-now())::float8 ELSE 0 END,network_wait_until>flood_wait_until,auth_required FROM telegram_accounts WHERE id=$1",id).Scan(&appID,&enc,&waitSeconds,&network,&authRequired);err!=nil{return err}
 if waitSeconds>0{return &BackoffError{Wait:time.Duration(waitSeconds*float64(time.Second))+time.Second,Network:network}}
 if authRequired&&!login{return authBackoff()}
 // A user-initiated login after confirmed authorization loss must use a new
 // key. Do not touch identity binding, cursors, media, or other accounts.
 if authRequired&&login{
  if _,err:=s.Pool.Exec(ctx,"DELETE FROM telegram_sessions WHERE account_id=$1",id);err!=nil{return err}
 }
 secret,err:=s.Box.Open(fmt.Sprintf("telegram-api:%d:v1",id),enc);if err!=nil{return err}
 defer clear(secret)
 client:=gotd.NewClient(appID,string(secret),gotd.Options{UpdateHandler:updates,NoUpdates:updates==nil,SessionStorage:&SessionStore{Pool:s.Pool,Box:s.Box,AccountID:id}})
 err=client.Run(ctx,func(ctx context.Context)error{return fn(ctx,client)})
 return s.recordBackoff(id,err)
}
func(s *Service)checkBackoff(ctx context.Context,id int64)error{
 var seconds float64
 var network,authRequired bool
 if err:=s.Pool.QueryRow(ctx,"SELECT CASE WHEN greatest(flood_wait_until,network_wait_until)>now() THEN extract(epoch FROM greatest(flood_wait_until,network_wait_until)-now())::float8 ELSE 0 END,network_wait_until>flood_wait_until,auth_required FROM telegram_accounts WHERE id=$1 AND enabled",id).Scan(&seconds,&network,&authRequired);err!=nil{return err}
 if authRequired{return authBackoff()}
 if seconds>0{return &BackoffError{Wait:time.Duration(seconds*float64(time.Second))+time.Second,Network:network}}
 return nil
}
func(s *Service)recordBackoff(id int64,err error)error{
 var existing *BackoffError
 if errors.As(err,&existing){return err}
 wait,ok:=tgerr.AsFloodWait(err)
 if !ok{if rpc,found:=tgerr.As(err);found&&rpc.Type=="FLOOD_PREMIUM_WAIT"&&rpc.Argument>0{wait=time.Duration(rpc.Argument)*time.Second;ok=true}}
 if ok{
  wait=max(wait,time.Second)+time.Second
  save,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel()
  if _,dbErr:=s.Pool.Exec(save,"UPDATE telegram_accounts SET flood_wait_until=greatest(flood_wait_until,now()+make_interval(secs=>$2)) WHERE id=$1",id,wait.Seconds());dbErr!=nil{return dbErr}
  return &BackoffError{Wait:wait}
 }
 if errors.Is(err,context.Canceled){return err}
 save,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel()
 if authorizationLost(err){
  if _,dbErr:=s.Pool.Exec(save,"UPDATE telegram_accounts SET auth_required=true WHERE id=$1",id);dbErr!=nil{return dbErr}
  return authBackoff()
 }
 if sharedNetworkFailure(err){
  // Account operations are serialized by the client owner. A typed network
  // failure during recovery immediately reopens the circuit.
  var seconds float64
  dbErr:=s.Pool.QueryRow(save,`UPDATE telegram_accounts SET
   network_failures=CASE WHEN network_wait_until>'-infinity'::timestamptz THEN 3 ELSE least(3,network_failures+1) END,
   network_backoff_level=CASE WHEN network_wait_until>'-infinity'::timestamptz THEN least(5,network_backoff_level+1) ELSE 0 END,
   network_wait_until=CASE WHEN network_wait_until>'-infinity'::timestamptz OR network_failures>=2 THEN greatest(network_wait_until,now()+make_interval(secs=>least(900.0,60.0*power(2::double precision,CASE WHEN network_wait_until>'-infinity'::timestamptz THEN least(5,network_backoff_level+1) ELSE 0 END)*(1.0+random()*0.1)))) ELSE network_wait_until END
   WHERE id=$1 RETURNING CASE WHEN network_wait_until>now() THEN extract(epoch FROM network_wait_until-now())::float8 ELSE 0 END`,id).Scan(&seconds)
  if dbErr!=nil{return dbErr}
  if seconds>0{return &BackoffError{Wait:time.Duration(seconds*float64(time.Second))+time.Second,Network:true}}
 }else if err==nil{
  if _,dbErr:=s.Pool.Exec(save,"UPDATE telegram_accounts SET network_failures=0,network_backoff_level=0,network_wait_until='-infinity' WHERE id=$1 AND network_wait_until<=now() AND (network_failures<>0 OR network_wait_until>'-infinity')",id);dbErr!=nil{return dbErr}
 }else{
  // Non-network errors break the consecutive-failure sequence without
  // prematurely clearing an existing cooldown.
  if _,dbErr:=s.Pool.Exec(save,"UPDATE telegram_accounts SET network_failures=0 WHERE id=$1 AND network_wait_until='-infinity' AND network_failures<>0",id);dbErr!=nil{return dbErr}
 }
 return err
}

// Only transport-typed failures count towards the shared circuit. A media
// lookup failure, local I/O error or generic task timeout is not sufficient.
func sharedNetworkFailure(err error)bool{
 if err==nil||errors.Is(err,context.Canceled){return false}
 var dns *net.DNSError
 if errors.As(err,&dns){return true}
 var op *net.OpError
 if errors.As(err,&op){return op.Timeout()||errors.Is(op,syscall.ECONNRESET)||errors.Is(op,syscall.ECONNREFUSED)||errors.Is(op,syscall.ENETUNREACH)||errors.Is(op,syscall.EHOSTUNREACH)||errors.Is(op,syscall.EPIPE)}
 return false
}
func(s *Service)Authorized(ctx context.Context,id int64,fn func(context.Context,*gotd.Client)error)error{
 if s.Residents!=nil{return s.Residents.Do(ctx,id,fn)}
 return s.Run(ctx,id,nil,func(ctx context.Context,c *gotd.Client)error{
  status,err:=c.Auth().Status(ctx);if err!=nil{return err}
  if !status.Authorized{return errAuthorizationRequired}
  return fn(ctx,c)
 })
}
// authorizedConcurrent permits audited independent RPC operations (media
// fetch, history pagination and chat import) to share a resident client.
// Login and arbitrary Authorized callbacks retain exclusive ownership.
func(s *Service)authorizedConcurrent(ctx context.Context,id int64,fn func(context.Context,*gotd.Client)error)error{
 if s.Residents!=nil{return s.Residents.do(ctx,id,true,fn)}
 return s.Authorized(ctx,id,fn)
}
func Peer(kind string,id,hash int64)(tg.InputPeerClass,error){
 switch kind{
 case "self":return &tg.InputPeerSelf{},nil
 case "chat":return &tg.InputPeerChat{ChatID:id},nil
 case "channel":return &tg.InputPeerChannel{ChannelID:id,AccessHash:hash},nil
 case "user":return &tg.InputPeerUser{UserID:id,AccessHash:hash},nil
 default:return nil,errors.New("unsupported peer")
 }
}
