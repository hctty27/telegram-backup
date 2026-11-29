package telegram

import (
 "context"
 "sync"
)

// Reserve room for the single history worker and chat import in addition
// to the global maximum of 16 download workers. River still limits actual
// file downloads; this is a separate per-resident total callback bound.
const residentConcurrentLimit = 18

// serveRequests runs audited independent callbacks concurrently on one live
// client. Arbitrary control callbacks and recovery probes remain exclusive. The caller owns
// life and must cancel it to interrupt operations on account loss or shutdown.
// Accepted requests always receive exactly one result, and the client cannot
// close until all accepted callbacks have released their writers.
func serveRequests(life context.Context, requests <-chan request, canParallel func(context.Context)bool, execute func(request)error)error {
 var wg sync.WaitGroup
 defer wg.Wait()
 finished:=make(chan struct{},residentConcurrentLimit)
 active:=0
 outer:
 for {
  select {
  case <-life.Done():return context.Cause(life)
  case <-finished:active--
  case req:=<-requests:
   parallel:=req.parallel&&canParallel(req.ctx)
   limit:=1
   if parallel{limit=residentConcurrentLimit}
   for active>=limit {
    select{
    case <-finished:active--
    case <-req.ctx.Done():req.result<-req.ctx.Err();continue outer
    case <-life.Done():req.result<-context.Cause(life);return context.Cause(life)
    }
   }
   if err:=req.ctx.Err();err!=nil{req.result<-err;continue}
   if life.Err()!=nil{req.result<-context.Cause(life);return context.Cause(life)}
   // Recheck after waiting, so a newly opened circuit cannot admit work.
   if parallel&&!canParallel(req.ctx){
    for active>0{
     select{
     case <-finished:active--
     case <-req.ctx.Done():req.result<-req.ctx.Err();continue outer
     case <-life.Done():req.result<-context.Cause(life);return context.Cause(life)
     }
    }
    parallel=false
   }
   if !parallel{req.result<-execute(req);continue}
   active++
   wg.Add(1)
   go func(req request){
    defer wg.Done()
    defer func(){finished<-struct{}{}}()
    req.result<-execute(req)
   }(req)
  }
 }
}
