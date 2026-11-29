package telegram

import (
 "context"
 "errors"
 "sync/atomic"
 "testing"
 "time"
)

func testResidentRequest(ctx context.Context, parallel bool) request {
 return request{ctx:ctx,parallel:parallel,result:make(chan error,1)}
}
func sendResidentRequest(t *testing.T, ch chan<- request, req request) {
 t.Helper()
 select {
 case ch<-req:
 case <-time.After(3*time.Second):t.Fatal("dispatcher did not accept request")
 }
}
func awaitResidentSignal(t *testing.T, ch <-chan struct{}) {
 t.Helper()
 select {
 case <-ch:
 case <-time.After(3*time.Second):t.Fatal("expected signal")
 }
}
func awaitResidentResult(t *testing.T, ch <-chan error) error {
 t.Helper()
 select {
 case err:=<-ch:return err
 case <-time.After(3*time.Second):t.Fatal("request did not return");return nil
 }
}

func TestResidentDownloadsOverlapAndControlIsExclusive(t *testing.T) {
 life,cancel:=context.WithCancel(context.Background())
 defer cancel()
 requests:=make(chan request)
 started:=make(chan struct{},2)
 control:=make(chan struct{},1)
 release:=make(chan struct{})
 defer func(){select{case <-release:default:close(release)}}()
 var running atomic.Int32
 done:=make(chan error,1)
 go func(){done<-serveRequests(life,requests,func(context.Context)bool{return true},func(req request)error{
  if req.parallel{
   running.Add(1)
   defer running.Add(-1)
   started<-struct{}{}
   select{case <-release:return nil;case <-life.Done():return life.Err()}
  }
  if running.Load()!=0{return errors.New("exclusive operation overlapped download")}
  control<-struct{}{}
  return nil
 })}()
 a,b,c:=testResidentRequest(life,true),testResidentRequest(life,true),testResidentRequest(life,false)
 sendResidentRequest(t,requests,a)
 awaitResidentSignal(t,started)
 sendResidentRequest(t,requests,b)
 awaitResidentSignal(t,started)
 sendResidentRequest(t,requests,c)
 if running.Load()!=2{t.Fatal("downloads are not concurrent")}
 select{case <-control:t.Fatal("exclusive request ran during downloads");default:}
 close(release)
 if err:=awaitResidentResult(t,a.result);err!=nil{t.Fatal(err)}
 if err:=awaitResidentResult(t,b.result);err!=nil{t.Fatal(err)}
 if err:=awaitResidentResult(t,c.result);err!=nil{t.Fatal(err)}
 awaitResidentSignal(t,control)
 cancel()
 if err:=awaitResidentResult(t,done);!errors.Is(err,context.Canceled){t.Fatal(err)}
}

func TestResidentRecoveryProbeAndCancellation(t *testing.T) {
 life,cancel:=context.WithCancelCause(context.Background())
 defer cancel(nil)
 requests:=make(chan request)
 started:=make(chan struct{},2)
 release:=make(chan struct{})
 var healthy atomic.Bool
 done:=make(chan error,1)
 go func(){done<-serveRequests(life,requests,func(context.Context)bool{return healthy.Load()},func(req request)error{
  started<-struct{}{}
  select{case <-release:healthy.Store(true);return nil;case <-life.Done():return context.Cause(life)}
 })}()
 a,b:=testResidentRequest(context.Background(),true),testResidentRequest(context.Background(),true)
 sendResidentRequest(t,requests,a)
 awaitResidentSignal(t,started)
 select{case requests<-b:t.Fatal("recovery probe was not exclusive");case <-time.After(30*time.Millisecond):}
 release<-struct{}{}
 if err:=awaitResidentResult(t,a.result);err!=nil{t.Fatal(err)}
 sendResidentRequest(t,requests,b)
 awaitResidentSignal(t,started)
 fault:=&BackoffError{Wait:time.Minute}
 cancel(fault)
 if err:=awaitResidentResult(t,b.result);!errors.Is(err,fault){t.Fatalf("callback cause: %v",err)}
 if err:=awaitResidentResult(t,done);!errors.Is(err,fault){t.Fatalf("shutdown cause: %v",err)}
}
