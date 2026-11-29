package telegram

import (
 "context"
 "errors"
 "sync"
 "time"

 gotd "github.com/gotd/td/telegram"
 "github.com/gotd/td/telegram/query/messages"
 "github.com/gotd/td/telegram/updates"
 "github.com/gotd/td/tg"
 "github.com/gotd/td/tgerr"
)

type LiveEvent struct {
 AccountID int64
 PeerKind string
 PeerID int64
 Media Media
}
type LiveHandler func(context.Context,LiveEvent)error
type request struct{
 ctx context.Context
 parallel bool
 fn func(context.Context,*gotd.Client)error
 result chan error
}
type resident struct{
 cancel context.CancelFunc
 done chan struct{}
 requests chan request
}
type Residents struct{
 service *Service
 root context.Context
 handler LiveHandler
 mu sync.Mutex
 clients map[int64]*resident
 suspended map[int64]bool
 wg sync.WaitGroup
}
func NewResidents(ctx context.Context,s *Service,h LiveHandler)*Residents{
 return &Residents{service:s,root:ctx,handler:h,clients:make(map[int64]*resident),suspended:make(map[int64]bool)}
}
func(r *Residents)get(id int64)(*resident,error){
 r.mu.Lock();defer r.mu.Unlock()
 if r.root.Err()!=nil{return nil,r.root.Err()}
 if r.suspended[id]{return nil,errors.New("account login in progress")}
 if c:=r.clients[id];c!=nil{return c,nil}
 ctx,cancel:=context.WithCancel(r.root)
 c:=&resident{cancel:cancel,done:make(chan struct{}),requests:make(chan request)}
 r.clients[id]=c
 r.wg.Add(1)
 go r.run(ctx,id,c)
 return c,nil
}
func(r *Residents)Do(ctx context.Context,id int64,fn func(context.Context,*gotd.Client)error)error{
 return r.do(ctx,id,false,fn)
}
func(r *Residents)do(ctx context.Context,id int64,parallel bool,fn func(context.Context,*gotd.Client)error)error{
 if err:=r.service.checkBackoff(ctx,id);err!=nil{return err}
 c,err:=r.get(id);if err!=nil{return err}
 req:=request{ctx:ctx,parallel:parallel,fn:fn,result:make(chan error,1)}
 select{case c.requests<-req:case <-c.done:if err:=r.service.checkBackoff(ctx,id);err!=nil{return err};return errors.New("Telegram connection unavailable");case <-ctx.Done():return ctx.Err()}
 // Wait for accepted operations to exit before releasing their writer or file.
 // The operation context is cancelled when the client or caller stops.
 return <-req.result
}
// Suspend prevents a resident from reconnecting while QR authorization owns
// the same account. Service.Run's gate is the final ownership barrier.
func(r *Residents)Suspend(id int64)func(){
 r.mu.Lock();r.suspended[id]=true
 c:=r.clients[id];if c!=nil{c.cancel()}
 r.mu.Unlock()
 return func(){r.mu.Lock();delete(r.suspended,id);r.mu.Unlock()}
}
func(r *Residents)run(ctx context.Context,id int64,c *resident){
 defer r.wg.Done()
 defer func(){r.mu.Lock();if r.clients[id]==c{delete(r.clients,id)};close(c.done);r.mu.Unlock()}()
 d:=tg.NewUpdateDispatcher()
 deliver:=func(ctx context.Context,msg tg.MessageClass)error{
  m,ok:=msg.(*tg.Message);if !ok{return nil}
  media,ok:=extract(messages.Elem{Msg:m});if !ok{return nil}
  e:=LiveEvent{AccountID:id,Media:media}
  switch p:=m.PeerID.(type){
  case *tg.PeerChat:e.PeerKind="chat";e.PeerID=p.ChatID
  case *tg.PeerChannel:e.PeerKind="channel";e.PeerID=p.ChannelID
  case *tg.PeerUser:e.PeerKind="user";e.PeerID=p.UserID
  default:return nil
  }
  if r.handler==nil{return nil}
  call,cancel:=context.WithTimeout(ctx,5*time.Second);defer cancel()
  return r.handler(call,e)
 }
 d.OnNewMessage(func(ctx context.Context,_ tg.Entities,u *tg.UpdateNewMessage)error{return deliver(ctx,u.Message)})
 d.OnNewChannelMessage(func(ctx context.Context,_ tg.Entities,u *tg.UpdateNewChannelMessage)error{return deliver(ctx,u.Message)})
 store:=&UpdateStore{Pool:r.service.Pool,AccountID:id}
 rescan:=func(){
  call,cancel:=context.WithTimeout(ctx,5*time.Second);defer cancel()
  _,_=r.service.Pool.Exec(call,`UPDATE sync_checkpoints s SET next_scan_at=now() FROM telegram_chats c WHERE c.id=s.chat_id AND c.account_id=$1 AND c.enabled`,id)
 }
 gaps:=updates.New(updates.Config{Handler:d,Storage:store,AccessHasher:store,UserAccessHasher:store,StopOnApplyError:true,BeforeRun:updates.BeforeRunBuffer,MaxChannelDifferenceConcurrency:2,OnTooLong:rescan,OnLoadUserStateFailed:rescan,OnChannelTooLong:func(int64){rescan()},OnLoadChannelStateFailed:func(int64){rescan()}})
 err:=r.service.Run(ctx,id,gaps,func(life context.Context,client *gotd.Client)(result error){
  status,err:=client.Auth().Status(life);if err!=nil{return err}
  if !status.Authorized{return errAuthorizationRequired}
  self,err:=client.Self(life);if err!=nil{return err}
  var expected int64
  if err=r.service.Pool.QueryRow(life,"SELECT telegram_user_id FROM telegram_accounts WHERE id=$1 AND enabled",id).Scan(&expected);err!=nil{return err}
  if self.ID!=expected||self.Bot{return errors.New("resident identity mismatch")}
  life,cancelLife:=context.WithCancel(life)
  gapDone:=make(chan error,1)
  go func(){err:=gaps.Run(life,client.API(),self.ID,updates.AuthOptions{});gapDone<-err;cancelLife()}()
  defer func(){cancelLife();if gapErr:=<-gapDone;gapErr!=nil&&!errors.Is(gapErr,context.Canceled){var backoff *BackoffError;if !errors.As(result,&backoff){result=gapErr}}}()
  // Stop admission and cancel sibling downloads when an account-wide
  // backoff is published. Do not let the client exit until writers stop.
  requestLife,stopRequests:=context.WithCancelCause(life)
  defer stopRequests(nil)
  var faultMu sync.Mutex
  return serveRequests(requestLife,c.requests,func(ctx context.Context)bool{
   // After a network circuit opens, the first operation after expiry is
   // an exclusive recovery probe. Database errors also fail closed.
   var healthy bool
   err:=r.service.Pool.QueryRow(ctx,"SELECT network_wait_until='-infinity'::timestamptz AND flood_wait_until<=now() AND NOT auth_required FROM telegram_accounts WHERE id=$1 AND enabled",id).Scan(&healthy)
   return err==nil&&healthy
  },func(req request)error{
   op,cancel:=context.WithCancelCause(req.ctx)
   stop:=context.AfterFunc(requestLife,func(){cancel(context.Cause(requestLife))})
   defer func(){stop();cancel(nil)}()
   // Admission and outcome publication share a mutex. Preflight cannot
   // pass while a shared fault is being committed.
   faultMu.Lock()
   if err:=req.ctx.Err();err!=nil{faultMu.Unlock();return err}
   if requestLife.Err()!=nil{faultMu.Unlock();return context.Cause(requestLife)}
   err:=r.service.checkBackoff(op,id)
   if err!=nil{
    var backoff *BackoffError
    if errors.As(err,&backoff){stopRequests(err)}
    faultMu.Unlock()
    if req.ctx.Err()==nil&&requestLife.Err()!=nil&&errors.Is(err,context.Canceled){return context.Cause(requestLife)}
    return err
   }
   faultMu.Unlock()
   if requestLife.Err()!=nil{return context.Cause(requestLife)}
   if err:=op.Err();err!=nil{return context.Cause(op)}
   err=req.fn(op,client)
   faultMu.Lock()
   defer faultMu.Unlock()
   // Finished successful streams remain valid. Sibling outcomes after
   // shared shutdown must not clear or extend the original fault.
   if requestLife.Err()!=nil{
    if err==nil{return nil}
    if req.ctx.Err()!=nil{return req.ctx.Err()}
    return context.Cause(requestLife)
   }
   raw:=err
   err=r.service.recordBackoff(id,err)
   // A failure to persist a shared fault must stop further admission.
   _,flood:=tgerr.AsFloodWait(raw)
   if (sharedNetworkFailure(raw)||flood||tgerr.Is(raw,"FLOOD_PREMIUM_WAIT")||authorizationLost(raw))&&err!=nil&&!errors.Is(err,raw){
    stopRequests(err)
   }
   var backoff *BackoffError
   if errors.As(err,&backoff){stopRequests(err)}
   return err
  })
 })
 _=err // Reconcile retries; never log potentially secret-bearing RPC errors.
}
// Reconcile periodically starts listeners for enabled accounts, even if no
// backup task is currently running. Failed clients retry on the next tick.
func(r *Residents)Reconcile(ctx context.Context)error{
 rows,err:=r.service.Pool.Query(ctx,"SELECT id FROM telegram_accounts WHERE enabled AND NOT auth_required AND flood_wait_until<=now() AND network_wait_until<=now()");if err!=nil{return err}
 ids:=map[int64]bool{}
 for rows.Next(){var id int64;if err=rows.Scan(&id);err!=nil{rows.Close();return err};ids[id]=true}
 err=rows.Err();rows.Close();if err!=nil{return err}
 r.mu.Lock()
 for id,c:=range r.clients{if !ids[id]{c.cancel()}}
 r.mu.Unlock()
 for id:=range ids{_,_=r.get(id)}
 return nil
}
func(r *Residents)Wait(){r.mu.Lock();r.mu.Unlock();r.wg.Wait()}
