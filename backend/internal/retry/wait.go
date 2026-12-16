package retry

import (
	"context"
	"time"
)

// Wait returns false when cancellation interrupts the delay before a retry.
func Wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
