// Package retention delegates in-process work tracking to Octopus pkg/retention.
package retention

import (
	"context"

	octretention "github.com/SchemaBio/Octopus/pkg/retention"
)

func Track(ctx context.Context, task string) (context.Context, func()) {
	return octretention.Track(ctx, task)
}

func Stop(ctx context.Context, task string) error {
	return octretention.Stop(ctx, task)
}
