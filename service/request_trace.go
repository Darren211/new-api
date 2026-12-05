package service

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type requestTraceWrite struct {
	trace   model.RequestTrace
	payload []byte
}

const (
	requestTraceQueueSizeEnv     = "REQUEST_TRACE_QUEUE_SIZE"
	requestTraceWorkersEnv       = "REQUEST_TRACE_WORKERS"
	defaultRequestTraceQueueSize = 500
	defaultRequestTraceWorkers   = 1
	requestTraceDropLogInterval  = time.Minute
)

// RequestTraceWriterStats is a point-in-time view for operational monitoring.
type RequestTraceWriterStats struct {
	QueueCapacity int
	QueueLength   int
	WorkerCount   int
	Enqueued      int64
	Persisted     int64
	Failed        int64
	Dropped       int64
}

type requestTracePersistFunc func(context.Context, *model.RequestTrace, []byte) error

// RequestTraceWriter persists queued snapshots independently of HTTP requests.
type RequestTraceWriter struct {
	mu          sync.Mutex
	closed      bool
	queue       chan requestTraceWrite
	done        chan struct{}
	monitorDone chan struct{}
	cancel      context.CancelFunc
	config      requestTraceWriterConfig
	persist     requestTracePersistFunc
	enqueued    atomic.Int64
	persisted   atomic.Int64
	failed      atomic.Int64
	dropped     atomic.Int64
	lastDropLog atomic.Int64
}

type requestTraceWriterConfig struct {
	queueSize int
	workers   int
}

func loadRequestTraceWriterConfig() requestTraceWriterConfig {
	queueSize := common.GetEnvOrDefault(requestTraceQueueSizeEnv, defaultRequestTraceQueueSize)
	if queueSize < 1 {
		common.SysError(common.LogText("invalid %s=%d, using default value: %d", requestTraceQueueSizeEnv, queueSize, defaultRequestTraceQueueSize))
		queueSize = defaultRequestTraceQueueSize
	}
	workers := common.GetEnvOrDefault(requestTraceWorkersEnv, defaultRequestTraceWorkers)
	if workers < 1 {
		common.SysError(common.LogText("invalid %s=%d, using default value: %d", requestTraceWorkersEnv, workers, defaultRequestTraceWorkers))
		workers = defaultRequestTraceWorkers
	}
	return requestTraceWriterConfig{queueSize: queueSize, workers: workers}
}

func NewRequestTraceWriter() *RequestTraceWriter {
	return newRequestTraceWriter(loadRequestTraceWriterConfig(), model.StoreRequestTrace)
}

func newRequestTraceWriter(config requestTraceWriterConfig, persist requestTracePersistFunc) *RequestTraceWriter {
	if config.queueSize < 1 {
		config.queueSize = defaultRequestTraceQueueSize
	}
	if config.workers < 1 {
		config.workers = defaultRequestTraceWorkers
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &RequestTraceWriter{
		queue: make(chan requestTraceWrite, config.queueSize), done: make(chan struct{}),
		monitorDone: make(chan struct{}), cancel: cancel, config: config, persist: persist,
	}
	go func() {
		defer close(w.monitorDone)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		var previousDropped, previousFailed int64
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				stats := w.Stats()
				if stats.QueueLength == 0 && stats.Dropped == previousDropped && stats.Failed == previousFailed {
					continue
				}
				common.SysLog(common.LogText("request trace writer stats: enqueued=%d persisted=%d failed=%d dropped=%d queue=%d/%d workers=%d", stats.Enqueued, stats.Persisted, stats.Failed, stats.Dropped, stats.QueueLength, stats.QueueCapacity, stats.WorkerCount))
				previousDropped, previousFailed = stats.Dropped, stats.Failed
			}
		}
	}()
	var workers sync.WaitGroup
	workers.Add(config.workers)
	for range config.workers {
		go func() {
			defer workers.Done()
			for item := range w.queue {
				if ctx.Err() != nil {
					w.recordDrop("shutdown")
					continue
				}
				writeCtx, writeCancel := context.WithTimeout(ctx, 3*time.Second)
				err := w.persist(writeCtx, &item.trace, item.payload)
				writeCancel()
				if err != nil {
					w.failed.Add(1)
					common.SysError("request trace persistence failed (request_id=" + item.trace.RequestID + ")")
					continue
				}
				w.persisted.Add(1)
			}
		}()
	}
	go func() {
		workers.Wait()
		cancel()
		<-w.monitorDone
		close(w.done)
	}()
	return w
}

// Enqueue takes ownership of payload. A full or stopped queue never blocks the request.
func (w *RequestTraceWriter) Enqueue(trace model.RequestTrace, payload []byte) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		w.recordDrop("writer closed")
		return false
	}
	select {
	case w.queue <- requestTraceWrite{trace: trace, payload: payload}:
		w.enqueued.Add(1)
		return true
	default:
		w.recordDrop("queue full")
		return false
	}
}

func (w *RequestTraceWriter) recordDrop(reason string) {
	dropped := w.dropped.Add(1)
	now := time.Now().UnixNano()
	last := w.lastDropLog.Load()
	if last != 0 && now-last < requestTraceDropLogInterval.Nanoseconds() {
		return
	}
	if !w.lastDropLog.CompareAndSwap(last, now) {
		return
	}
	common.SysError(common.LogText("request trace dropped: reason=%s dropped=%d queue=%d/%d workers=%d", reason, dropped, len(w.queue), cap(w.queue), w.config.workers))
}

// Stats returns counters without exposing queued payloads or mutable state.
func (w *RequestTraceWriter) Stats() RequestTraceWriterStats {
	return RequestTraceWriterStats{
		QueueCapacity: cap(w.queue),
		QueueLength:   len(w.queue),
		WorkerCount:   w.config.workers,
		Enqueued:      w.enqueued.Load(),
		Persisted:     w.persisted.Load(),
		Failed:        w.failed.Load(),
		Dropped:       w.dropped.Load(),
	}
}

// Shutdown stops admission and drains accepted traces before the database closes.
func (w *RequestTraceWriter) Shutdown(ctx context.Context) error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()
	select {
	case <-w.done:
		w.cancel()
		return nil
	case <-ctx.Done():
		w.cancel()
		<-w.done
		return ctx.Err()
	}
}

// StartRequestTraceCleanup bounds each retention run and keeps trace storage
// maintenance independent of session/security artifact cleanup.
func StartRequestTraceCleanup() {
	if !common.IsMasterNode {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if err := model.PurgeExpiredRequestTraces(ctx); err != nil {
				common.SysError("request trace retention cleanup failed")
			}
			cancel()
			<-ticker.C
		}
	}()
}
