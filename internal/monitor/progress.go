// Package monitor tracks ephemeral progress. PostgreSQL/River remain the
// authoritative source of durable task status.
package monitor

import (
	"context"
	"io"
	"sort"
	"sync"
	"time"
)

// Phase describes the current in-process step, not the durable River state.
type Phase string

const (
	Preparing               Phase = "preparing"
	WaitingTelegram         Phase = "waiting_telegram"
	MessageLookup           Phase = "message_lookup"
	ConnectingDC            Phase = "connecting_dc"
	Downloading             Phase = "downloading"
	WaitingStorage          Phase = "waiting_storage"
	Hashing                 Phase = "hashing"
	CheckingRemote          Phase = "checking_remote"
	Uploading               Phase = "uploading"
	AwaitingAcknowledgement Phase = "awaiting_acknowledgement"
	Verifying               Phase = "verifying"
	Finalizing              Phase = "finalizing"
)

const progressSampleInterval = 250 * time.Millisecond

func moving(phase Phase) bool {
	return phase == Downloading || phase == Uploading
}

type Progress struct {
	ID         string    `json:"id"`
	MediaID    int64     `json:"media_id,string"`
	Stage      string    `json:"stage"`
	Phase      Phase     `json:"phase"`
	PhaseSince time.Time `json:"phase_since"`
	Bytes      int64     `json:"bytes"`
	// SentBytes is the source byte count consumed by the transfer writer.
	// Bytes remains the locally completed or provider-acknowledged count.
	SentBytes int64     `json:"sent_bytes"`
	Total     int64     `json:"total"`
	Speed     float64   `json:"speed"`
	Updated   time.Time `json:"updated_at"`

	sampleBytes int64
	sampleAt    time.Time
}

type Tracker struct {
	mu     sync.Mutex
	active map[string]*Progress
}

func New() *Tracker {
	return &Tracker{active: make(map[string]*Progress)}
}

type key struct{}
type callbacks struct {
	report     func(int64)
	reportSent func(int64)
	phase      func(Phase)
}

// Begin associates callbacks with this operation only. End removes only its
// own record, even if the same job is restarted.
func (t *Tracker) Begin(ctx context.Context, id string, mediaID int64, stage string, total int64) (context.Context, func()) {
	if t == nil {
		return ctx, func() {}
	}
	now := time.Now()
	p := &Progress{
		ID: id, MediaID: mediaID, Stage: stage, Total: total,
		Phase: Preparing, PhaseSince: now, Updated: now, sampleAt: now,
	}
	t.mu.Lock()
	t.active[id] = p
	t.mu.Unlock()

	report := func(n int64) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.active[id] != p || n < 0 || n > p.Total || n < p.Bytes {
			return
		}
		now := time.Now()
		if n < p.SentBytes {
			// The provider acknowledged fewer bytes than the client sent.
			// Roll the visible in-flight counter back to the durable offset.
			p.SentBytes = n
			p.Speed = 0
			p.sampleBytes = n
			p.sampleAt = now
		} else if n > p.SentBytes {
			p.SentBytes = n
			updateSpeed(p, n, now, true)
		}
		p.Bytes = n
		p.Updated = now
	}

	reportSent := func(n int64) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.active[id] != p || n < p.Bytes || n < p.SentBytes || n > p.Total {
			return
		}
		if n == p.SentBytes {
			return
		}
		now := time.Now()
		p.SentBytes = n
		updateSpeed(p, n, now, false)
		p.Updated = now
	}

	phase := func(next Phase) {
		switch next {
		case Preparing, WaitingTelegram, MessageLookup, ConnectingDC, Downloading,
			WaitingStorage, Hashing, CheckingRemote, Uploading, AwaitingAcknowledgement,
			Verifying, Finalizing:
		default:
			return
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.active[id] != p || p.Phase == next {
			return
		}
		now := time.Now()
		p.Phase = next
		p.PhaseSince = now
		p.Speed = 0
		p.sampleBytes = p.SentBytes
		p.sampleAt = now
		p.Updated = now
	}

	return context.WithValue(ctx, key{}, callbacks{report: report, reportSent: reportSent, phase: phase}), func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.active[id] == p {
			delete(t.active, id)
		}
	}
}

// updateSpeed uses a short EWMA so the UI does not jump between individual
// read sizes. Download writers can be very chatty, so their samples are
// throttled; upload readers already report at a bounded interval.
func updateSpeed(p *Progress, n int64, now time.Time, throttle bool) {
	if !moving(p.Phase) {
		p.Speed = 0
		p.sampleBytes = n
		p.sampleAt = now
		return
	}
	elapsed := now.Sub(p.sampleAt).Seconds()
	delta := n - p.sampleBytes
	if elapsed <= 0 || delta <= 0 {
		return
	}
	if throttle && elapsed < progressSampleInterval.Seconds() && n != p.Total {
		return
	}
	rate := float64(delta) / elapsed
	if p.Speed <= 0 {
		p.Speed = rate
	} else {
		p.Speed = 0.3*rate + 0.7*p.Speed
	}
	p.sampleBytes = n
	p.sampleAt = now
}

func Report(ctx context.Context, n int64) {
	if c, ok := ctx.Value(key{}).(callbacks); ok {
		c.report(n)
	}
}

// ReportSent tracks bytes consumed from the source by the HTTP transport. It
// is intentionally separate from Report, which records completed/acknowledged
// progress.
func ReportSent(ctx context.Context, n int64) {
	if c, ok := ctx.Value(key{}).(callbacks); ok {
		c.reportSent(n)
	}
}

func SetPhase(ctx context.Context, phase Phase) {
	if c, ok := ctx.Value(key{}).(callbacks); ok {
		c.phase(phase)
	}
}

func (t *Tracker) Snapshot() []Progress {
	out := []Progress{}
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range t.active {
		copy := *p
		if time.Since(copy.Updated) > 3*time.Second {
			copy.Speed = 0
		}
		out = append(out, copy)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

type countWriter struct {
	ctx   context.Context
	w     io.Writer
	total int64
}

func (w *countWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	w.total += int64(n)
	Report(w.ctx, w.total)
	return n, err
}

// The Telegram Stream method writes sequentially; this wrapper does not
// support concurrent writes or random access.
func Writer(ctx context.Context, w io.Writer) io.Writer {
	return WriterFrom(ctx, w, 0)
}

func WriterFrom(ctx context.Context, w io.Writer, offset int64) io.Writer {
	return &countWriter{ctx: ctx, w: w, total: offset}
}
