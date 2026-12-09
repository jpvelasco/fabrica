package aws

import (
	"context"
	"time"
)

// sleepCtx waits d or until ctx is done, returning ctx.Err() on cancellation.
// internal/cloud cannot import cmd/internal/provision, so this is the aws
// package's counterpart to provision.WaitInterval. Bare time.Sleep is banned
// by the forbidigo rule because it ignores Ctrl+C for the whole interval.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
