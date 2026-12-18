package model

import (
	"testing"
	"time"
)

func TestRetryCompletionTime(t *testing.T) {
	failed := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	task := Task{Status: TaskStatusFailed, FinishedAt: &failed}
	check := func(want string) {
		t.Helper()
		list, detail := task.ToResponse().CompletedAt, task.ToDetailResponse().CompletedAt
		if list != want || detail != want {
			t.Fatalf("%s: list %q, detail %q, want %q", task.Status, list, detail, want)
		}
	}
	check(failed.Format(time.RFC3339))
	retry := failed.Add(time.Minute)
	task.RecordRetry(retry)
	if task.FinishedAt != nil || task.RetryStartedAt == nil || !task.RetryStartedAt.Equal(retry) {
		t.Fatal("retry did not reset attempt timestamps")
	}
	task.Status = TaskStatusRunning
	check("")

	// Tasks retried before the fix can still have a stale database value.
	task.FinishedAt = &failed
	for _, status := range []TaskStatus{TaskStatusQueued, TaskStatusWaitingData, TaskStatusRunning} {
		task.Status = status
		check("")
	}
	finished := retry.Add(time.Hour)
	task.FinishedAt = &finished
	for _, status := range []TaskStatus{TaskStatusCompleted, TaskStatusFailed, TaskStatusCancelled} {
		task.Status = status
		check(finished.Format(time.RFC3339))
	}
}
