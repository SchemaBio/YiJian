package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/sepiida"
	"github.com/SchemaBio/YiJian/server/internal/workflow"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// StartSepiidaSync begins periodic syncing of task status from Sepiida.
// Should be called once at server startup.
func (s *TaskService) StartSepiidaSync(ctx context.Context, interval time.Duration) func() {
	eng := s.getEngine()
	if eng == nil || eng.Sepiida() == nil {
		return func() {}
	}
	return eng.StartSepiidaSyncLoop(ctx, interval, func(context.Context) {
		s.syncRunningTaskStatuses()
	})
}

// syncRunningTaskStatuses queries Sepiida for all "running" tasks in Octopus DB
// and updates their status based on Sepiida's authoritative workflow state.
func (s *TaskService) syncRunningTaskStatuses() {
	var tasks []model.Task
	query := s.getDB().Where("status = ? OR (executor = ? AND status = ? AND execution_phase IN ?)", model.TaskStatusRunning, model.ExecutorCVM, model.TaskStatusQueued, []string{"bootstrapping", "running", "archiving"})
	if !s.cfg.IsSaaS() {
		// A completed local workflow can still be waiting for Agent archiving.
		// Keep observing it until the first import, without retrying real errors.
		query = query.Or("status = ? AND executor IN ? AND result_import_status IN ?", model.TaskStatusCompleted,
			[]model.ExecutorType{model.ExecutorLocal, model.ExecutorSlurm, model.ExecutorLSF},
			[]model.ResultImportStatus{model.ResultImportStatusPending, ""})
	}
	err := query.Find(&tasks).Error
	if err != nil {
		return
	}

	for _, task := range tasks {
		s.syncTaskFromSepiida(&task)
	}

	pending, err := s.repo.FindPendingCVMArchiveTermination()
	if err != nil {
		return
	}
	for i := range pending {
		s.notifyCVMArchiveCompletion(&pending[i])
	}
}

// applySepiidaWorkflowStatus copies MiniWDL/Sepiida status onto an Octopus
// task. CVM executions do not take a business terminal state from Sepiida
// failed/cancelled reports: those can be replayed with a stolen task token.
// Local executors still treat Sepiida as authoritative.
func applySepiidaWorkflowStatus(task *model.Task, status model.SepiidaStatus) (changed bool, completedNow bool) {
	if task == nil {
		return false, false
	}
	phaseChanged := false
	if task.Executor != model.ExecutorCVM &&
		(status == model.SepiidaStatusSuccess || status == model.SepiidaStatusFailed || status == model.SepiidaStatusCancelled) && task.ExecutionPhase != "terminal" {
		now := time.Now().UTC()
		task.ExecutionPhase = "terminal"
		task.PhaseUpdatedAt = &now
		phaseChanged = true
	}
	switch status {
	case model.SepiidaStatusRunning:
		// A delayed progress report must not undo the newer CVM archive phase.
		if task.Executor == model.ExecutorCVM && task.ExecutionPhase == "archiving" {
			return false, false
		}
		phaseChanged := task.ExecutionPhase != "running"
		if task.Status != model.TaskStatusRunning || phaseChanged || task.StartedAt == nil {
			task.Status = model.TaskStatusRunning
			task.ExecutionPhase = "running"
			if phaseChanged {
				now := time.Now().UTC()
				task.PhaseUpdatedAt = &now
			}
			if task.StartedAt == nil {
				now := time.Now().UTC()
				task.StartedAt = &now
			}
			return true, false
		}
	case model.SepiidaStatusSuccess:
		if task.Status != model.TaskStatusCompleted {
			task.Status = model.TaskStatusCompleted
			task.Progress = 100
			task.Error = ""
			now := time.Now()
			task.FinishedAt = &now
			return true, true
		}
	case model.SepiidaStatusFailed:
		if task.Executor == model.ExecutorCVM {
			const msg = "Sepiida reported workflow failure; waiting for CVM lifecycle"
			if task.Error != msg {
				task.Error = msg
				return true, false
			}
			return false, false
		}
		if task.Status != model.TaskStatusFailed {
			task.Status = model.TaskStatusFailed
			task.Error = "Workflow failed (reported by Sepiida)"
			now := time.Now()
			task.FinishedAt = &now
			return true, false
		}
	case model.SepiidaStatusCancelled:
		if task.Executor == model.ExecutorCVM {
			const msg = "Sepiida reported workflow cancellation; waiting for CVM lifecycle"
			if task.Error != msg {
				task.Error = msg
				return true, false
			}
			return false, false
		}
		if task.Status != model.TaskStatusCancelled {
			task.Status = model.TaskStatusCancelled
			now := time.Now()
			task.FinishedAt = &now
			return true, false
		}
	}
	return phaseChanged, false
}

func (s *TaskService) syncTaskFromSepiida(task *model.Task) {
	if s.sepiida == nil || task.UUID == "" {
		return
	}
	attemptID := task.ExecutionAttemptID
	// A user cancellation (or a completed cleanup) owns the attempt lifecycle.
	// Sepiida may still report the last workflow state for a short time, but it
	// must not resurrect a terminating CVM execution or stage a second archive.
	if task.Executor == model.ExecutorCVM && (task.ExecutionPhase == "terminating" || task.ExecutionPhase == "terminal") {
		return
	}

	sepiidaWorkflow, tasks, err := s.sepiida.GetWorkflowWithTasks(task.UUID, sepiidaWorkflowAgentID(task))
	var agentSession *model.SepiidaAgentSession
	if task.Executor == model.ExecutorCVM {
		if session, statusErr := s.sepiida.GetAgentStatus(task.UUID, attemptID); statusErr == nil {
			agentSession = session
		}
	}
	if task.Executor == model.ExecutorCVM {
		latest, latestErr := s.repo.FindByUUID(task.UUID)
		if latestErr != nil || latest == nil || latest.ExecutionAttemptID != attemptID || latest.ExecutionPhase == "terminating" || latest.ExecutionPhase == "terminal" {
			return
		}
		*task = *latest
	}
	if agentSession != nil && agentSession.LastProgressPushAt != nil {
		s.recordSepiidaFirstReport(task, agentSession.LastProgressPushAt)
	}
	if err != nil {
		if errors.Is(err, sepiida.ErrNotFound) {
			s.clearSepiidaQueryDegraded(task)
			s.timeoutMissingSepiidaFirstReport(task, false)
		} else {
			s.timeoutMissingSepiidaFirstReport(task, true)
		}
		return
	}
	if sepiidaWorkflow == nil {
		s.clearSepiidaQueryDegraded(task)
		s.timeoutMissingSepiidaFirstReport(task, false)
		return
	}
	if !s.currentWorkflowReport(task, sepiidaWorkflow) {
		return
	}
	s.reconcileLocalCachedCalls(task, sepiidaWorkflow, tasks)
	s.clearSepiidaQueryDegraded(task)
	s.recordSepiidaFirstReport(task, nil)
	previousStatus := task.Status
	archiveMetadata := sepiidaWorkflow.NormalizedArchiveMetadata()
	if task.Executor == model.ExecutorCVM && sepiidaWorkflow.Status == model.SepiidaStatusSuccess {
		if !archiveMetadata.Archived {
			// Sepiida can report workflow success before the archive callback is
			// accepted by Sepiida. Keep the business status stable until the
			// archive is verified, but expose the actual lifecycle phase so a
			// dropped callback does not leave the UI showing "calculating".
			changedPhase := task.ExecutionPhase != "archiving"
			if changedPhase {
				task.ExecutionPhase = "archiving"
				now := time.Now().UTC()
				task.PhaseUpdatedAt = &now
			}
			if task.Progress < 99 {
				task.Progress = 99
				changedPhase = true
			}
			if changedPhase {
				task.UpdatedAt = time.Now()
				if err := s.repo.Update(task); err != nil {
					fmt.Printf("WARNING: persist CVM archive phase for task %s: %v\\n", task.UUID, err)
				}
			}
			return
		}
		if err := s.stageCVMArchive(task, archiveMetadata); err != nil {
			fmt.Printf("WARNING: stage COS archive for task %s: %v\n", task.UUID, err)
			return
		}
	}

	s.mu.Lock()
	changed, completedNow := applySepiidaWorkflowStatus(task, sepiidaWorkflow.Status)
	if sepiidaWorkflow.Status == model.SepiidaStatusRunning {
		analysis := workflow.CalculateAnalysisProgress(task.Template, tasks, false)
		if task.Progress < analysis.Percent {
			task.Progress = analysis.Percent
			changed = true
		}
	}

	if changed {
		task.UpdatedAt = time.Now()
		if err := s.repo.Update(task); err != nil {
			s.mu.Unlock()
			fmt.Printf("WARNING: persist Sepiida task status for %s: %v\n", task.UUID, err)
			return
		}
		s.syncCNVBaselineOutput(task, sepiidaWorkflow.OutputsJSON)
		s.emitStatusEvent(task, previousStatus)
	}
	s.mu.Unlock()

	if completedNow || (!s.cfg.IsSaaS() && task.Executor != model.ExecutorCVM && task.Status == model.TaskStatusCompleted &&
		(task.ResultImportStatus == model.ResultImportStatusPending || task.ResultImportStatus == "")) {
		s.importTaskArchive(task)
	}
	if task.Executor == model.ExecutorCVM {
		s.notifyCVMArchiveCompletion(task)
	}
}

func (s *TaskService) timeoutMissingSepiidaFirstReport(task *model.Task, queryUnavailable bool) {
	if task == nil || s.getDB() == nil {
		return
	}
	attemptID := task.ExecutionAttemptID
	timeout := s.cfg.Sepiida.FirstReportTimeout
	grace := s.cfg.Sepiida.QueryGracePeriod
	if queryUnavailable {
		if task.SepiidaQueryDegradedAt == nil {
			now := time.Now().UTC()
			query := s.getDB().Model(&model.Task{}).Where("uuid = ? AND execution_attempt_id = ? AND sepiida_query_degraded_at IS NULL", task.UUID, task.ExecutionAttemptID)
			if err := query.Update("sepiida_query_degraded_at", now).Error; err == nil {
				task.SepiidaQueryDegradedAt = &now
			}
		}
		if !sepiidaQueryUnavailableOverdue(task, timeout, grace, time.Now().UTC()) {
			return
		}
	} else if !sepiidaFirstReportOverdue(task, timeout, time.Now().UTC()) {
		return
	}

	reasonCode := "SEPIIDA_FIRST_REPORT_TIMEOUT"
	message := "Sepiida did not receive the first workflow progress report before the deadline"
	if queryUnavailable {
		reasonCode = "SEPIIDA_QUERY_UNAVAILABLE"
		message = "Sepiida remained unavailable while confirming the first workflow progress report"
	}
	var current model.Task
	err := s.getDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("uuid = ? AND execution_attempt_id = ?", task.UUID, attemptID).First(&current).Error; err != nil {
			return err
		}
		overdue := sepiidaFirstReportOverdue(&current, timeout, time.Now().UTC())
		if queryUnavailable {
			overdue = sepiidaQueryUnavailableOverdue(&current, timeout, grace, time.Now().UTC())
		}
		if current.ExecutionAttemptID != attemptID || attemptID == "" || !overdue || current.Status != model.TaskStatusRunning {
			return nil
		}
		now := time.Now().UTC()
		current.Status = model.TaskStatusFailed
		current.FinishedAt = &now
		current.ExecutionPhase = "terminating"
		current.ExecutionReasonCode = reasonCode
		current.Error = message
		current.VMStatus = "TERMINATING"
		current.PhaseUpdatedAt = &now
		current.Version++
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		request := model.CVMCancelRequest{TaskUUID: current.UUID, AttemptID: current.ExecutionAttemptID, Reason: model.OverlayTaskEventFailed}
		payload, err := json.Marshal(request)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.CVMCancellation{
			AttemptID: current.ExecutionAttemptID, TaskUUID: current.UUID, Payload: string(payload), NextRetryAt: now,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&model.CVMSubmission{}).Where("attempt_id = ? AND delivered = FALSE", current.ExecutionAttemptID).Updates(map[string]interface{}{
			"delivered": true, "last_error": "dispatch cancelled after Sepiida first-report timeout",
		}).Error
	})
	if err != nil {
		fmt.Printf("WARNING: enforce Sepiida first-report timeout for task %s: %v\n", task.UUID, err)
		return
	}
	if current.UUID != "" {
		*task = current
	}
}

func sepiidaQueryUnavailableOverdue(task *model.Task, timeout, grace time.Duration, now time.Time) bool {
	if task == nil || grace < 0 || !sepiidaFirstReportEligible(task) || timeout <= 0 {
		return false
	}
	return !now.Before(task.SepiidaFirstReportExpectedAt.Add(timeout + grace))
}

func sepiidaFirstReportEligible(task *model.Task) bool {
	return task != nil && task.Executor == model.ExecutorCVM && task.SepiidaFirstReportedAt == nil &&
		task.SepiidaFirstReportExpectedAt != nil && (task.ExecutionPhase == "running" || task.ExecutionPhase == "archiving")
}

func (s *TaskService) recordSepiidaFirstReport(task *model.Task, reportedAt *time.Time) {
	if task == nil || task.SepiidaFirstReportedAt != nil || s.getDB() == nil {
		return
	}
	now := time.Now().UTC()
	if reportedAt != nil {
		now = reportedAt.UTC()
	}
	query := s.getDB().Model(&model.Task{}).Where("uuid = ? AND sepiida_first_reported_at IS NULL", task.UUID)
	if task.Executor == model.ExecutorCVM {
		query = query.Where("execution_attempt_id = ?", task.ExecutionAttemptID)
	}
	result := query.Update("sepiida_first_reported_at", now)
	if result.Error == nil && result.RowsAffected == 1 {
		task.SepiidaFirstReportedAt = &now
	} else if result.Error == nil && task.Executor == model.ExecutorCVM {
		var current model.Task
		if s.getDB().Where("uuid = ? AND execution_attempt_id = ?", task.UUID, task.ExecutionAttemptID).First(&current).Error == nil {
			task.SepiidaFirstReportedAt = current.SepiidaFirstReportedAt
		}
	}
}

func (s *TaskService) clearSepiidaQueryDegraded(task *model.Task) {
	if task == nil || task.SepiidaQueryDegradedAt == nil || s.getDB() == nil {
		return
	}
	if err := s.getDB().Model(&model.Task{}).Where("uuid = ? AND execution_attempt_id = ?", task.UUID, task.ExecutionAttemptID).Update("sepiida_query_degraded_at", nil).Error; err == nil {
		task.SepiidaQueryDegradedAt = nil
	}
}

func sepiidaFirstReportOverdue(task *model.Task, timeout time.Duration, now time.Time) bool {
	if task == nil || timeout <= 0 || task.Executor != model.ExecutorCVM || task.SepiidaFirstReportedAt != nil || task.SepiidaFirstReportExpectedAt == nil {
		return false
	}
	if task.ExecutionPhase != "running" && task.ExecutionPhase != "archiving" {
		return false
	}
	return !now.Before(task.SepiidaFirstReportExpectedAt.Add(timeout))
}

func (s *TaskService) stageCVMArchive(task *model.Task, metadata model.SepiidaArchiveMetadata) error {
	if task == nil || task.Executor != model.ExecutorCVM {
		return fmt.Errorf("CVM task is required")
	}
	if task.CVMArchiveStagedAt != nil {
		return nil
	}
	if task.ExecutionPhase != "archiving" || task.Progress < 99 {
		now := time.Now().UTC()
		task.ExecutionPhase = "archiving"
		task.PhaseUpdatedAt = &now
		task.UpdatedAt = now
		if task.Progress < 99 {
			task.Progress = 99
		}
		if err := s.repo.Update(task); err != nil {
			return fmt.Errorf("persist archive phase: %w", err)
		}
	}
	if err := s.stageCOSArchive(task, metadata); err != nil {
		return err
	}
	now := time.Now()
	task.CVMArchiveStagedAt = &now
	task.ExecutionPhase = "archiving"
	if task.Progress < 99 {
		task.Progress = 99
	}
	task.PhaseUpdatedAt = &now
	task.UpdatedAt = now
	return s.repo.Update(task)
}

func (s *TaskService) notifyCVMArchiveCompletion(task *model.Task) {
	if !cvmArchiveTerminationPending(task) {
		return
	}
	if err := s.emitTaskEventWithError(model.OverlayTaskEventArchiveCompleted, model.OverlayActor{}, task, model.TaskStatusCompleted, "COS archive staged"); err != nil {
		fmt.Printf("WARNING: notify CVM archive completion for task %s: %v\n", task.UUID, err)
		return
	}
	now := time.Now()
	task.CVMArchiveTerminationNotifiedAt = &now
	task.UpdatedAt = now
	if err := s.repo.Update(task); err != nil {
		// The event is idempotent for its attempt. Leave the timestamp unset so
		// the next sync retransmits it rather than leaking the spot instance.
		task.CVMArchiveTerminationNotifiedAt = nil
		fmt.Printf("WARNING: persist CVM archive completion for task %s: %v\n", task.UUID, err)
	}
}

func cvmArchiveTerminationPending(task *model.Task) bool {
	return task != nil && task.Executor == model.ExecutorCVM && task.CVMArchiveStagedAt != nil && task.CVMArchiveTerminationNotifiedAt == nil && task.ExecutionAttemptID != ""
}

func sepiidaWorkflowUUID(task *model.Task) string {
	if task == nil {
		return ""
	}
	return task.UUID
}
func sepiidaWorkflowAgentID(task *model.Task) string {
	if task != nil && task.Executor == model.ExecutorCVM {
		return task.ExecutionAttemptID
	}
	return ""
}
