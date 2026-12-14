package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	octoverlay "github.com/SchemaBio/Octopus/pkg/overlay"
	octtask "github.com/SchemaBio/Octopus/pkg/taskengine"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *TaskService) claimLocalStart(ctx context.Context, id string) (*model.Task, model.TaskStatus, error) {
	var task model.Task
	var previous model.TaskStatus
	err := s.getDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("uuid = ?", id).First(&task).Error; err != nil {
			return fmt.Errorf("task not found: %s", id)
		}
		if task.Executor == model.ExecutorCVM {
			return fmt.Errorf("task cannot be started from status: %s", task.Status)
		}
		if task.ExecutionPhase == "starting" || task.ExecutionPhase == "running" {
			return fmt.Errorf("task cannot be started from status: %s", task.Status)
		}
		if task.Status != model.TaskStatusQueued &&
			task.Status != model.TaskStatusFailed &&
			task.Status != model.TaskStatusWaitingData {
			return fmt.Errorf("task cannot be started from status: %s", task.Status)
		}
		if task.Status == model.TaskStatusWaitingData {
			if ready, reason := s.checkDataReady(&task); !ready {
				return fmt.Errorf("data not ready: %s", reason)
			}
		}
		if err := validateSavedTaskResources(tx, &task); err != nil {
			return err
		}
		if task.Template == "trio" && s.supportsWaitingTrio() {
			if err := s.bindWaitingTrio(tx, &task); err != nil {
				return err
			}
		}
		previous = task.Status
		if task.ExecutionAttemptID == "" || previous == model.TaskStatusFailed || previous == model.TaskStatusCancelled {
			task.ExecutionAttemptID = uuid.New().String()
		}
		now := time.Now()
		task.ExecutionPhase = "starting"
		task.PhaseUpdatedAt = &now
		task.UpdatedAt = now
		return tx.Save(&task).Error
	})
	if err != nil {
		return nil, "", err
	}
	return &task, previous, nil
}

func (s *TaskService) releaseLocalStart(task *model.Task) {
	if task == nil {
		return
	}
	now := time.Now()
	task.ExecutionPhase = "idle"
	task.PhaseUpdatedAt = &now
	task.UpdatedAt = now
	_ = s.repo.Update(task)
}

func (s *TaskService) enqueueCVM(ctx context.Context, id string, actor model.OverlayActor) (*model.Task, error) {
	var task model.Task
	err := s.getDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("uuid = ?", id).First(&task).Error; err != nil {
			return err
		}
		if err := requireAnalysisAvailable(task.Template); err != nil {
			return err
		}
		if task.ExecutionPhase != "" && task.ExecutionPhase != "idle" && task.ExecutionPhase != "terminal" {
			if cvmPhaseNeedsSubmission(task.ExecutionPhase) && task.ExecutionAttemptID != "" {
				now := time.Now().UTC()
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.CVMSubmission{
					AttemptID: task.ExecutionAttemptID, TaskUUID: task.UUID, NextRetryAt: now,
				}).Error; err != nil {
					return err
				}
			}
			return nil
		}
		if task.Status != model.TaskStatusQueued && task.Status != model.TaskStatusFailed && task.Status != model.TaskStatusCancelled && task.Status != model.TaskStatusWaitingData {
			return fmt.Errorf("task cannot be started from %s", task.Status)
		}
		if task.Status == model.TaskStatusWaitingData {
			if ready, reason := s.checkDataReady(&task); !ready {
				return fmt.Errorf("data not ready: %s", reason)
			}
		}
		if err := validateSavedTaskResources(tx, &task); err != nil {
			return err
		}
		retrying := task.Status == model.TaskStatusFailed || task.Status == model.TaskStatusCancelled
		if task.ExecutionAttemptID == "" || cvmAttemptStateTerminal(task.VMStatus) || task.ExecutionPhase == "terminal" {
			task.ExecutionAttemptID = uuid.NewString()
			task.LastCVMEventVersion = 0
			task.CVMInstanceID = ""
			task.VMStatus = ""
			task.CVMDispatchNextRetryAt = nil
			task.CVMDispatchRetryDeadlineAt = nil
			task.CVMDispatchRetryCount = 0
			task.StartedAt = nil
			task.FinishedAt = nil
			resetCVMWorkflowObservation(&task)
		}
		task.Status = model.TaskStatusQueued
		task.ExecutionPhase = "dispatching"
		task.VMStatus = "DISPATCHING"
		task.Error = ""
		task.ExecutionReasonCode = ""
		task.CVMArchiveStagedAt = nil
		task.CVMArchiveTerminationNotifiedAt = nil
		task.Version++
		now := time.Now().UTC()
		task.PhaseUpdatedAt = &now
		if retrying {
			task.RetryStartedAt = &now
		}
		if err := tx.Save(&task).Error; err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.CVMSubmission{AttemptID: task.ExecutionAttemptID, TaskUUID: task.UUID, NextRetryAt: now}).Error
	})
	return &task, err
}

func resetCVMWorkflowObservation(task *model.Task) {
	task.SepiidaFirstReportExpectedAt = nil
	task.SepiidaFirstReportedAt = nil
	task.BootstrapPhase = ""
	task.BootstrapLastHeartbeatAt = nil
	task.DiagnosticHoldUntil = nil
	task.DiagnosticSummary = ""
}

func cvmPhaseNeedsSubmission(phase string) bool {
	return octtask.CVMPhaseNeedsSubmission(phase)
}

func cvmTerminationReason(task *model.Task, fallback string) string {
	if task != nil {
		switch task.Status {
		case model.TaskStatusCompleted:
			return model.OverlayTaskEventCompleted
		case model.TaskStatusFailed:
			return model.OverlayTaskEventFailed
		case model.TaskStatusCancelled:
			return model.OverlayTaskEventCancelled
		}
	}
	if strings.TrimSpace(fallback) == "" {
		return model.OverlayTaskEventCancelled
	}
	return fallback
}

func (s *TaskService) cancelCVM(ctx context.Context, id string, requests ...model.CVMCancelRequest) (*model.Task, error) {
	var task model.Task
	err := s.getDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("uuid = ?", id).First(&task).Error; err != nil {
			return err
		}
		request := model.CVMCancelRequest{Product: model.GermlineProduct, TaskUUID: task.UUID, AttemptID: task.ExecutionAttemptID, Reason: model.OverlayTaskEventCancelled}
		if len(requests) > 0 {
			request = requests[0]
			if request.Product == "" {
				request.Product = model.GermlineProduct
			}
			if request.TaskUUID == "" {
				request.TaskUUID = task.UUID
			}
			if request.AttemptID == "" {
				request.AttemptID = task.ExecutionAttemptID
			}
			if request.Reason == "" {
				request.Reason = model.OverlayTaskEventCancelled
			}
		}
		if request.TaskUUID != task.UUID {
			return fmt.Errorf("cancellation task_uuid does not match task")
		}
		if request.AttemptID != task.ExecutionAttemptID {
			return fmt.Errorf("cancellation attempt_id does not match current execution")
		}
		if task.ExecutionPhase == "terminal" {
			return nil
		}
		if task.ExecutionPhase == "terminating" {
			if task.ExecutionAttemptID == "" {
				return nil
			}
			payload, err := json.Marshal(request)
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.CVMCancellation{
				AttemptID: task.ExecutionAttemptID, TaskUUID: task.UUID, Payload: string(payload), NextRetryAt: now,
			}).Error; err != nil {
				return err
			}
			return tx.Model(&model.CVMSubmission{}).Where("attempt_id = ? AND delivered = FALSE", task.ExecutionAttemptID).Updates(map[string]interface{}{
				"delivered":  true,
				"last_error": "dispatch cancelled before acknowledgement",
			}).Error
		}
		if task.ExecutionAttemptID == "" {
			now := time.Now().UTC()
			task.Status = model.TaskStatusCancelled
			task.ExecutionPhase = "terminal"
			task.FinishedAt = &now
			task.Version++
			return tx.Save(&task).Error
		}
		task.ExecutionPhase = "terminating"
		task.VMStatus = "TERMINATING"
		task.Version++
		now := time.Now().UTC()
		task.PhaseUpdatedAt = &now
		if err := tx.Save(&task).Error; err != nil {
			return err
		}
		payload, err := json.Marshal(request)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.CVMCancellation{
			AttemptID: task.ExecutionAttemptID, TaskUUID: task.UUID, Payload: string(payload), NextRetryAt: now,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&model.CVMSubmission{}).Where("attempt_id = ? AND delivered = FALSE", task.ExecutionAttemptID).Updates(map[string]interface{}{
			"delivered":  true,
			"last_error": "dispatch cancelled before acknowledgement",
		}).Error
	})
	return &task, err
}

// StartExecutionDelivery delegates durable ExecutionOutbox, CVMSubmission, and
// CVMCancellation delivery to the Octopus core taskengine.Engine.
func (s *TaskService) StartExecutionDelivery(ctx context.Context) func() {
	eng := s.getEngine()
	if eng == nil || eng.Overlay() == nil {
		return func() {}
	}
	return eng.StartDeliveryWorkers(ctx, octtask.DeliveryOptions{
		Interval:    5 * time.Second,
		Limit:       100,
		AdoptLegacy: s.adoptLegacyExecutions,
		Submissions: s.cvmSubmissionCallbacks(),
	})
}

func (s *TaskService) cvmSubmissionCallbacks() octtask.SubmissionCallbacks {
	return octtask.SubmissionCallbacks{
		LoadTask: func(_ context.Context, taskUUID string) (string, bool, bool, error) {
			task, err := s.repo.FindByUUID(taskUUID)
			if err != nil || task == nil {
				return "", false, false, err
			}
			return task.ExecutionAttemptID, !cvmAttemptNoLongerDispatchable(task), true, nil
		},
		BuildRequest: func(ctx context.Context, taskUUID string) (octoverlay.CVMDispatchRequest, error) {
			task, err := s.repo.FindByUUID(taskUUID)
			if err != nil {
				return octoverlay.CVMDispatchRequest{}, err
			}
			req, err := s.buildCVMDispatchRequest(ctx, model.OverlayActor{UserID: task.CreatedBy, OrgID: task.ExternalOrgID}, task)
			if err != nil {
				return octoverlay.CVMDispatchRequest{}, err
			}
			return req.ToOctopus(), nil
		},
		OnRejected: func(_ context.Context, taskUUID, attemptID string, dispatchErr error) bool {
			latest, findErr := s.repo.FindByUUID(taskUUID)
			if findErr != nil || latest == nil || latest.ExecutionAttemptID != attemptID {
				return false
			}
			if cvmAttemptNoLongerDispatchable(latest) {
				return true
			}
			latest.ExecutionReasonCode = cvmDispatchFailureReason(dispatchErr)
			latest.Status = model.TaskStatusFailed
			latest.ExecutionPhase = "terminal"
			latest.VMStatus = "LAUNCH_FAILED"
			latest.StartedAt = nil
			latest.Error = dispatchErr.Error()
			now := time.Now().UTC()
			latest.FinishedAt = &now
			latest.PhaseUpdatedAt = &now
			return s.repo.Update(latest) == nil
		},
	}
}

func (s *TaskService) deliverExecutions(ctx context.Context) {
	if eng := s.getEngine(); eng != nil {
		_, _ = eng.DeliverCVMSubmissions(ctx, 100, s.cvmSubmissionCallbacks())
	}
}

const cvmQueuePausedReason = octtask.CVMQueuePausedReason

func cvmDispatchQueuePaused(err error) bool {
	return octtask.CVMDispatchQueuePaused(err)
}

func cvmDispatchFailureReason(err error) string {
	var inputObjectError *CVMInputObjectError
	if errors.As(err, &inputObjectError) && inputObjectError.ReasonCode != "" {
		return inputObjectError.ReasonCode
	}
	return "DISPATCH_FAILED"
}

func cvmAttemptNoLongerDispatchable(task *model.Task) bool {
	if task == nil {
		return true
	}
	phase := strings.ToLower(strings.TrimSpace(task.ExecutionPhase))
	if phase == "terminating" || phase == "terminal" {
		return true
	}
	switch task.Status {
	case model.TaskStatusCompleted, model.TaskStatusFailed, model.TaskStatusCancelled:
		return true
	default:
		return false
	}
}

func (s *TaskService) loadOrPersistCVMSubmissionRequest(ctx context.Context, db *gorm.DB, job *model.CVMSubmission, task *model.Task) (model.CVMDispatchRequest, error) {
	eng := s.getEngine()
	req, err := eng.LoadOrPersistCVMSubmissionRequest(ctx, db, job, func(c context.Context) (octoverlay.CVMDispatchRequest, error) {
		built, err := s.buildCVMDispatchRequest(c, model.OverlayActor{UserID: task.CreatedBy, OrgID: task.ExternalOrgID}, task)
		if err != nil {
			return octoverlay.CVMDispatchRequest{}, err
		}
		return built.ToOctopus(), nil
	})
	if err != nil {
		return model.CVMDispatchRequest{}, err
	}
	var out model.CVMDispatchRequest
	raw, _ := json.Marshal(req)
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func (s *TaskService) deliverExecutionEvents(ctx context.Context) {
	if eng := s.getEngine(); eng != nil {
		_, _ = eng.DeliverExecutionEvents(ctx, 100)
	}
}

func (s *TaskService) deliverCVMCancellations(ctx context.Context) {
	if eng := s.getEngine(); eng != nil {
		_, _ = eng.DeliverCVMCancellations(ctx, 100)
	}
}

// Upgrade recovery adopts stored attempt identities without fabricating new attempts.
func (s *TaskService) adoptLegacyExecutions(ctx context.Context) {
	db := s.getDB().WithContext(ctx)
	var tasks []model.Task
	recoveryPhases := []string{
		"dispatching", "waiting_quota", "waiting_capacity",
		"bootstrapping", "running", "archiving", "terminating", "terminal",
	}
	if db.Where("executor = ? AND execution_attempt_id <> '' AND (COALESCE(execution_phase, '') = '' OR (execution_phase IN ? AND last_cvm_event_version = 0))", model.ExecutorCVM, recoveryPhases).Find(&tasks).Error != nil {
		return
	}
	for _, candidate := range tasks {
		_ = db.Transaction(func(tx *gorm.DB) error {
			var task model.Task
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", candidate.ID).First(&task).Error; err != nil {
				return err
			}
			phase := strings.ToLower(strings.TrimSpace(task.ExecutionPhase))
			legacyTerminal := cvmTerminalTaskStatus(task.Status)
			dispatchPhase := cvmPhaseNeedsSubmission(phase) || cvmDispatchVMStatus(task.VMStatus)
			needsSave := false

			if legacyTerminal {
				releaseConfirmed := phase == "terminal" ||
					(task.Status == model.TaskStatusCancelled && task.FinishedAt != nil)
				if releaseConfirmed {
					if phase != "terminal" || !cvmAttemptStateTerminal(task.VMStatus) {
						task.ExecutionPhase = "terminal"
						if !cvmAttemptStateTerminal(task.VMStatus) {
							task.VMStatus = "TERMINATED"
						}
						needsSave = true
					}
				} else if phase != "terminating" {
					task.ExecutionPhase = "terminating"
					task.VMStatus = "TERMINATING"
					needsSave = true
				}
			} else if phase == "" {
				switch {
				case dispatchPhase:
					task.ExecutionPhase = "dispatching"
				case task.Status == model.TaskStatusRunning:
					task.ExecutionPhase = "running"
				default:
					task.ExecutionPhase = "bootstrapping"
				}
				needsSave = true
			} else if dispatchPhase && phase != "dispatching" {
				task.ExecutionPhase = "dispatching"
				needsSave = true
			}

			if needsSave {
				now := time.Now().UTC()
				task.PhaseUpdatedAt = &now
				task.Version++
				if err := tx.Save(&task).Error; err != nil {
					return err
				}
			} else if err := ensureLegacyExecutionOutbox(tx, &task); err != nil {
				return err
			}
			if task.ExecutionPhase == "dispatching" {
				now := time.Now().UTC()
				return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.CVMSubmission{TaskUUID: task.UUID, AttemptID: task.ExecutionAttemptID, NextRetryAt: now}).Error
			}
			return nil
		})
	}
}

func cvmTerminalTaskStatus(status model.TaskStatus) bool {
	return octtask.CVMTerminalTaskStatus(status)
}

func cvmDispatchVMStatus(status string) bool {
	return octtask.CVMDispatchVMStatus(status)
}

func ensureLegacyExecutionOutbox(tx *gorm.DB, task *model.Task) error {
	for _, kind := range model.ExecutionOutboxEvents(task) {
		outbox, err := model.NewExecutionOutbox(task, kind)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(outbox).Error; err != nil {
			return err
		}
	}
	return nil
}
