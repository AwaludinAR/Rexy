package capture

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AwaludinAR/rexy/internal/proxy"
	"github.com/AwaludinAR/rexy/internal/store"
)

const (
	queueSize    = 1024
	batchSize    = 100
	flushEvery   = 250 * time.Millisecond
	flushTimeout = 5 * time.Second
)

// Recorder queues captured traffic and writes it to the store in batches.
type Recorder struct {
	st *store.Store
	ch chan store.Flow
	// onError hears about the first of a run of failed writes.
	onError func(error)

	mu     sync.RWMutex
	closed bool
	wg     sync.WaitGroup

	dropped atomic.Int64
	err     error
}

func NewRecorder(st *store.Store, onError func(error)) *Recorder {
	r := &Recorder{st: st, ch: make(chan store.Flow, queueSize), onError: onError}
	r.wg.Add(1)
	go r.loop()
	return r
}

// Plain never blocks the proxy. If the queue is full, the flow is lost and
// Dropped counts it.
func (r *Recorder) Plain(ex proxy.Exchange) { r.enqueue(toFlow(ex)) }

// Tunnel drops flows the same way Plain does.
func (r *Recorder) Tunnel(t proxy.Tunnel) { r.enqueue(toTunnelFlow(t)) }

func (r *Recorder) enqueue(f store.Flow) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return
	}
	select {
	case r.ch <- f:
	default:
		r.dropped.Add(1)
	}
}

// Dropped returns how many flows were lost to a full queue or a failed write.
func (r *Recorder) Dropped() int64 { return r.dropped.Load() }

// Close writes what is still queued and returns the first write error.
func (r *Recorder) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	close(r.ch)
	r.mu.Unlock()
	r.wg.Wait()
	return r.err
}

func (r *Recorder) loop() {
	defer r.wg.Done()
	ticker := time.NewTicker(flushEvery)
	defer ticker.Stop()

	batch := make([]store.Flow, 0, batchSize)
	failing := false
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
		err := r.st.InsertFlows(ctx, batch)
		cancel()
		if err != nil {
			r.dropped.Add(int64(len(batch)))
			if r.err == nil {
				r.err = err
			}
			if !failing {
				r.onError(err)
			}
		}
		failing = err != nil
		batch = batch[:0]
	}
	for {
		select {
		case f, ok := <-r.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, f)
			if len(batch) >= batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func toFlow(ex proxy.Exchange) store.Flow {
	host, port := ex.Target, 0
	if h, p, err := net.SplitHostPort(ex.Target); err == nil {
		host = h
		if n, err := strconv.Atoi(p); err == nil {
			port = n
		}
	}
	return store.Flow{
		StartedAt:    ex.StartedAt,
		EndedAt:      ex.StartedAt.Add(ex.Duration),
		DurationMs:   ex.Duration.Milliseconds(),
		SourceIP:     ex.ClientIP,
		Provider:     ex.Provider,
		Label:        ex.Label,
		Mode:         "plain",
		Host:         host,
		Port:         port,
		Method:       ex.Method,
		URL:          ex.URL,
		Status:       ex.Status,
		ReqHeaders:   headersJSON(ex.ReqHeaders),
		ReqBody:      ex.ReqBody,
		ReqTruncated: ex.ReqTruncated,
		ResHeaders:   headersJSON(ex.ResHeaders),
		ResBody:      ex.ResBody,
		ResTruncated: ex.ResTruncated,
		ReqBytes:     ex.ReqBytes,
		ResBytes:     ex.ResBytes,
	}
}

func toTunnelFlow(t proxy.Tunnel) store.Flow {
	return store.Flow{
		StartedAt:  t.StartedAt,
		EndedAt:    t.StartedAt.Add(t.Duration),
		DurationMs: t.Duration.Milliseconds(),
		SourceIP:   t.ClientIP,
		Provider:   t.Provider,
		Label:      t.Label,
		Mode:       "tunnel",
		Host:       t.Host,
		Port:       t.Port,
		SNI:        t.SNI,
		ALPN:       t.ALPN,
		TLSVersion: t.TLSVersion,
		Cipher:     t.Cipher,
		JA3:        t.JA3,
		JA3Hash:    t.JA3Hash,
		ReqBytes:   t.BytesUp,
		ResBytes:   t.BytesDown,
	}
}

func headersJSON(h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	b, err := json.Marshal(h)
	if err != nil {
		return ""
	}
	return string(b)
}
