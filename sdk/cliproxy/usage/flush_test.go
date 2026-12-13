package usage

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type countingPlugin struct {
	count atomic.Int32
}

func (p *countingPlugin) HandleUsage(context.Context, Record) {
	p.count.Add(1)
}

func TestFlushDispatchesQueuedUsageAndHonorsCancellation(t *testing.T) {
	manager := NewManager(1)
	t.Cleanup(manager.Stop)
	first, second := &countingPlugin{}, &countingPlugin{}
	manager.Register(first)
	manager.Register(second)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 20 {
		manager.Publish(ctx, Record{})
	}
	if err := manager.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if first.count.Load() != 20 || second.count.Load() != 20 {
		t.Fatalf("flush returned before dispatch: first=%d second=%d", first.count.Load(), second.count.Load())
	}
	cancel()
	if err := manager.flush(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("flush error = %v, want canceled", err)
	}
	manager.Stop()
	if err := manager.flush(t.Context()); err == nil {
		t.Fatal("flush on stopped dispatcher succeeded")
	}
}
