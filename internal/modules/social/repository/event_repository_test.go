package repository

import (
	"context"
	"testing"
	"time"
)

// A retention below one month would drop the current month's partition. The
// guard runs before any database access (nil pool here).
func TestEnsurePartitionsRejectsRetentionBelowOneMonth(t *testing.T) {
	r := &EventRepository{}
	for _, retain := range []int{0, -1} {
		if _, _, err := r.EnsurePartitions(context.Background(), time.Now(), 2, retain); err == nil {
			t.Fatalf("retainMonths=%d accepted, want error", retain)
		}
	}
}
