package model

import (
	"time"

	"github.com/SchemaBio/Octopus/pkg/coremodel"
)

// RetentionJob is aliased to Octopus pkg/coremodel (single authoritative schema).
type RetentionJob = coremodel.RetentionJob

func TaskRetentionDeadline(created time.Time) time.Time {
	return coremodel.TaskRetentionDeadline(created)
}
