package monitor

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

var ErrIdle = errors.New("transfer made no progress")

const (
	DownloadIdleTimeout = 120 * time.Second
	UploadIdleTimeout = 180 * time.Second
)

// IdleWatch only observes forward progress. Repeated counters and resets
// do not postpone a stalled transfer indefinitely. Each operation owns its
// own watch; cancellation never schedules or starts a replacement worker.
type IdleWatch struct {
	mu sync.Mutex
	last time.Time
	bytes int64
	cancel context.CancelCauseFunc
	done chan struct{}
}

func WatchIdle(parent context.Context, timeout time.Duration) (context.Context, *IdleWatch) {
	if timeout <= 0 { panic("idle timeout must be positive") }
	ctx, cancel := context.WithCancelCause(parent)
	w := &IdleWatch{last:time.Now(),cancel:cancel,done:make(chan struct{})}
	go func(){
		defer close(w.done)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done(): return
			case <-timer.C:
				w.mu.Lock()
				remaining := timeout-time.Since(w.last)
				if remaining<=0 {
					cancel(ErrIdle)
					w.mu.Unlock()
					return
				}
				w.mu.Unlock()
				timer.Reset(remaining)
			}
		}
	}()
	return ctx,w
}

func (w *IdleWatch) Report(n int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if n>w.bytes {
		w.bytes=n
		w.last=time.Now()
	}
}

// Finish is called only after the operation has returned. Preserve parent
// cancellation and provider errors; distinguish cancellation caused by idle.
func (w *IdleWatch) Finish(ctx context.Context, err error) error {
	w.cancel(context.Canceled)
	<-w.done
	if err!=nil && errors.Is(context.Cause(ctx),ErrIdle) && (errors.Is(err,context.Canceled)||errors.Is(err,context.DeadlineExceeded)) {
		return ErrIdle
	}
	return err
}

type idleWriter struct { w io.Writer; watch *IdleWatch; bytes int64 }
func (w *idleWriter) Write(p []byte)(int,error){
	n,err:=w.w.Write(p)
	w.bytes+=int64(n)
	w.watch.Report(w.bytes)
	return n,err
}
func (w *IdleWatch) Writer(out io.Writer) io.Writer {
	return &idleWriter{w:out,watch:w}
}
