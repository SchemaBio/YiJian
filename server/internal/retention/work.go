// Package retention delegates in-process work tracking to Octopus pkg/retention.
// When the application boots via Octopus pkg/app, BindTracker attaches the
// kernel's explicit *retention.Tracker so HTTP ResearchPolicy middleware,
// background workers, and RetentionService all coordinate on the exact same
// tracker instance.
package retention

import (
	"context"
	"sync/atomic"

	octretention "github.com/SchemaBio/Octopus/pkg/retention"
)

var activeTracker atomic.Pointer[octretention.Tracker]

// BindTracker binds tracker as the active in-process retention tracker and
// returns the previously bound tracker (or nil if none was explicitly bound).
func BindTracker(tracker *octretention.Tracker) *octretention.Tracker {
	return activeTracker.Swap(tracker)
}

// Tracker returns the currently bound retention tracker, falling back to
// Octopus pkg/retention's process default when not explicitly bound.
func Tracker() *octretention.Tracker {
	if t := activeTracker.Load(); t != nil {
		return t
	}
	return octretention.DefaultTracker()
}

func Track(ctx context.Context, task string) (context.Context, func()) {
	return Tracker().Track(ctx, task)
}

func Stop(ctx context.Context, task string) error {
	return Tracker().Stop(ctx, task)
}
