package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadRequestTraceWriterConfig(t *testing.T) {
	t.Setenv(requestTraceQueueSizeEnv, "")
	t.Setenv(requestTraceWorkersEnv, "")
	assert.Equal(t, requestTraceWriterConfig{queueSize: 500, workers: 1}, loadRequestTraceWriterConfig())

	t.Setenv(requestTraceQueueSizeEnv, "17")
	t.Setenv(requestTraceWorkersEnv, "3")
	assert.Equal(t, requestTraceWriterConfig{queueSize: 17, workers: 3}, loadRequestTraceWriterConfig())

	t.Setenv(requestTraceQueueSizeEnv, "0")
	t.Setenv(requestTraceWorkersEnv, "-2")
	assert.Equal(t, requestTraceWriterConfig{queueSize: 500, workers: 1}, loadRequestTraceWriterConfig())
}

func TestRequestTraceWriterStatsAndShutdown(t *testing.T) {
	w := newRequestTraceWriter(requestTraceWriterConfig{queueSize: 2, workers: 3}, func(context.Context, *model.RequestTrace, []byte) error {
		return nil
	})

	require.True(t, w.Enqueue(model.RequestTrace{RequestID: "persisted"}, []byte("payload")))
	require.NoError(t, w.Shutdown(context.Background()))

	stats := w.Stats()
	assert.Equal(t, 2, stats.QueueCapacity)
	assert.Equal(t, 3, stats.WorkerCount)
	assert.Equal(t, int64(1), stats.Enqueued)
	assert.Equal(t, int64(1), stats.Persisted)
	assert.Zero(t, stats.Failed)
	assert.Zero(t, stats.Dropped)

	assert.False(t, w.Enqueue(model.RequestTrace{RequestID: "closed"}, nil))
	assert.Equal(t, int64(1), w.Stats().Dropped)
}

func TestRequestTraceWriterCountsPersistenceFailures(t *testing.T) {
	w := newRequestTraceWriter(requestTraceWriterConfig{queueSize: 1, workers: 1}, func(context.Context, *model.RequestTrace, []byte) error {
		return errors.New("test failure")
	})
	require.True(t, w.Enqueue(model.RequestTrace{RequestID: "failed"}, nil))
	require.NoError(t, w.Shutdown(context.Background()))
	assert.Equal(t, int64(1), w.Stats().Failed)
}

func TestRequestTraceWriterDropsWhenQueueIsFull(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	w := newRequestTraceWriter(requestTraceWriterConfig{queueSize: 2, workers: 1}, func(context.Context, *model.RequestTrace, []byte) error {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		return nil
	})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		_ = w.Shutdown(context.Background())
	})

	require.True(t, w.Enqueue(model.RequestTrace{RequestID: "in-flight"}, nil))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("writer did not begin persisting")
	}
	require.True(t, w.Enqueue(model.RequestTrace{RequestID: "queued-1"}, nil))
	require.True(t, w.Enqueue(model.RequestTrace{RequestID: "queued-2"}, nil))
	assert.False(t, w.Enqueue(model.RequestTrace{RequestID: "dropped"}, nil))

	stats := w.Stats()
	assert.Equal(t, 2, stats.QueueLength)
	assert.Equal(t, int64(3), stats.Enqueued)
	assert.Equal(t, int64(1), stats.Dropped)

	close(release)
	require.NoError(t, w.Shutdown(context.Background()))
	assert.Equal(t, int64(3), w.Stats().Persisted)
}

func BenchmarkRequestTraceWriterEnqueue(b *testing.B) {
	writer := newRequestTraceWriter(requestTraceWriterConfig{queueSize: 1 << 20, workers: 1}, func(context.Context, *model.RequestTrace, []byte) error {
		return nil
	})
	payload := []byte(`{"client_request":{"body":"benchmark"}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		writer.Enqueue(model.RequestTrace{RequestID: "benchmark"}, payload)
	}
	b.StopTimer()
	if err := writer.Shutdown(context.Background()); err != nil {
		b.Fatal(err)
	}
	stats := writer.Stats()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "attempts/s")
	b.ReportMetric(float64(stats.Enqueued)/float64(b.N)*100, "accepted-%")
	b.ReportMetric(float64(stats.Dropped), "dropped")
}
