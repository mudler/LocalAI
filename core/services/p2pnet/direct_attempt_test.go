package p2pnet

import (
	"context"
	"testing"
	"time"
)

func TestDirectAttemptLeavesFallbackBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	direct, stop := directAttemptContext(ctx)
	defer stop()
	dl, _ := ctx.Deadline()
	probe, _ := direct.Deadline()
	if dl.Sub(probe) < 145*time.Millisecond {
		t.Fatalf("reserved only %v", dl.Sub(probe))
	}
	<-direct.Done()
	if ctx.Err() != nil {
		t.Fatal("direct attempt exhausted fallback context")
	}
}
