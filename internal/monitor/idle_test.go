package monitor

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestIdleTimeout(t *testing.T) {
	ctx,w:=WatchIdle(context.Background(),20*time.Millisecond)
	defer w.Finish(ctx,nil)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second): t.Fatal("idle cancellation did not fire")
	}
	if !errors.Is(w.Finish(ctx,ctx.Err()),ErrIdle){t.Fatal("missing idle cause")}
}

func TestIdleForwardProgress(t *testing.T) {
	ctx,w:=WatchIdle(context.Background(),200*time.Millisecond)
	defer w.Finish(ctx,nil)
	for i:=0;i<5;i++{
		if _,err:=w.Writer(io.Discard).Write([]byte("x"));err!=nil{t.Fatal(err)}
		w.Report(int64(i+2))
		select{
		case <-ctx.Done():t.Fatal("forward progress incorrectly cancelled")
		case <-time.After(50*time.Millisecond):
		}
	}
}

func TestIdleRepeatedCounter(t *testing.T) {
	ctx,w:=WatchIdle(context.Background(),30*time.Millisecond)
	defer w.Finish(ctx,nil)
	w.Report(5)
	tick:=time.NewTicker(5*time.Millisecond)
	defer tick.Stop()
	limit:=time.NewTimer(time.Second)
	defer limit.Stop()
	for {
		select{
		case <-tick.C:w.Report(5)
		case <-ctx.Done():
			if !errors.Is(context.Cause(ctx),ErrIdle){t.Fatal("wrong cancellation cause")}
			return
		case <-limit.C:t.Fatal("duplicate progress prevented timeout")
		}
	}
}

func TestIdleParentCancellation(t *testing.T) {
	parent,cancel:=context.WithCancel(context.Background())
	ctx,w:=WatchIdle(parent,time.Second)
	cancel()
	<-ctx.Done()
	if !errors.Is(w.Finish(ctx,ctx.Err()),context.Canceled){t.Fatal("parent cancellation misclassified")}
}
