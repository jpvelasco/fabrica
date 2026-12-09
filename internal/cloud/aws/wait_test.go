package aws

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSleepCtxWaitsForTheInterval(t *testing.T) {
	if err := sleepCtx(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("sleepCtx = %v, want nil", err)
	}
}

func TestSleepCtxReturnsAtOnceWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err := sleepCtx(ctx, time.Hour)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("sleepCtx = %v, want context.Canceled", err)
	}
	if time.Since(start) > time.Minute {
		t.Fatal("sleepCtx waited out the interval despite a cancelled context")
	}
}
