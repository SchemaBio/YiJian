package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/retention"
	"github.com/google/uuid"
)

func (s *TaskService) importTaskArchive(task *model.Task) {
	if task == nil || task.Status != model.TaskStatusCompleted {
		return
	}
	if task.ResultImportStatus == model.ResultImportStatusRunning {
		return
	}

	if s.cfg.Task.ArchiveDir == "" {
		return
	}
	archiveDir, err := taskArchiveDir(s.cfg.Task.ArchiveDir, task)
	if err != nil {
		return
	}
	if _, err := os.Stat(archiveDir); err != nil {
		return
	}
	if !s.localArchiveReady(task, archiveDir) {
		return
	}
	fingerprint := archiveImportFingerprint(task, archiveDir)
	if task.ResultImportStatus == model.ResultImportStatusSuccess && task.ResultImportFingerprint == fingerprint {
		return
	}

	if err := s.runTaskArchiveImport(task, archiveDir); err != nil {
		fmt.Printf("WARNING: result import for task %s: %v\n", task.UUID, err)
	}
}

func (s *TaskService) runTaskArchiveImport(task *model.Task, archiveDir string) error {
	if task == nil {
		return fmt.Errorf("task is required")
	}
	return s.runTaskArchiveImportForAttempt(task, archiveDir, task.ExecutionAttemptID, "local")
}

func (s *TaskService) runTaskArchiveImportForAttempt(task *model.Task, archiveDir, expectedAttemptID, source string) error {
	if s.cfg.IsSaaS() {
		ctx, done := retention.Track(context.Background(), task.UUID)
		defer done()
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	fingerprint := archiveImportFingerprint(task, archiveDir)
	now := time.Now()
	attemptNumber, err := s.repo.BeginResultImportForAttempt(task, expectedAttemptID, s.cfg.Task.ArchiveDir, fingerprint, now, 15*time.Minute)
	if err != nil {
		return err
	}
	batch, err := s.startResultImportBatch(task, archiveDir, fingerprint, source, now)
	if err != nil {
		finishedAt := time.Now()
		if finishErr := s.repo.FinishResultImport(task, attemptNumber, model.ResultImportStatusFailed, err.Error(), "", finishedAt); finishErr != nil {
			fmt.Printf("WARNING: persist failed result import start for task %s: %v\n", task.UUID, finishErr)
		}
		return err
	}
	result, err := NewImporter(s.cfg).ImportFromTaskArchive(task, archiveDir, batch.ID)
	finishedAt := time.Now()
	var importErr error
	if err != nil {
		importErr = err
		task.ResultImportStatus = model.ResultImportStatusFailed
		task.ResultImportError = err.Error()
	} else if result == nil || !result.Success {
		task.ResultImportStatus = model.ResultImportStatusFailed
		if result == nil {
			task.ResultImportError = "result importer returned no result"
		} else {
			task.ResultImportError = result.Error
		}
		importErr = fmt.Errorf("%s", task.ResultImportError)
	} else {
		task.ResultImportStatus = model.ResultImportStatusSuccess
		task.ResultImportError = ""
		task.ResultImportFingerprint = fingerprint
		if task.Executor == model.ExecutorCVM {
			if publishErr := s.publishCVMFinalManifest(task, finishedAt); publishErr != nil {
				task.ResultImportStatus = model.ResultImportStatusFailed
				task.ResultImportError = publishErr.Error()
				task.ResultImportFingerprint = ""
				importErr = publishErr
			}
		}
	}
	if finishErr := s.repo.FinishResultImport(task, attemptNumber, task.ResultImportStatus, task.ResultImportError, task.ResultImportFingerprint, finishedAt); finishErr != nil {
		fmt.Printf("WARNING: persist result import state for task %s: %v\n", task.UUID, finishErr)
		batch.Error = finishErr.Error()
		batch.Status = model.ResultImportBatchStatusFailed
		s.finishResultImportBatch(batch, result, model.ResultImportStatusFailed, finishErr.Error(), finishedAt)
		return finishErr
	}
	if batchErr := s.finishResultImportBatch(batch, result, task.ResultImportStatus, task.ResultImportError, finishedAt); batchErr != nil {
		if importErr != nil {
			return errors.Join(importErr, batchErr)
		}
		return batchErr
	}
	return importErr
}

func (s *TaskService) startResultImportBatch(task *model.Task, archiveDir, fingerprint, source string, startedAt time.Time) (*model.ResultImportBatch, error) {
	if task == nil || s.importBatchRepo == nil {
		return nil, fmt.Errorf("result import audit repository is unavailable")
	}
	archivePrefix, err := filepath.Rel(s.cfg.Task.ArchiveDir, archiveDir)
	if err != nil {
		return nil, fmt.Errorf("resolve result import archive prefix: %w", err)
	}
	attemptID := task.ExecutionAttemptID
	if attemptID == "" {
		attemptID = task.UUID
	}

	batch := &model.ResultImportBatch{
		TaskUUID:           task.UUID,
		TenantID:           model.TenantIDForTask(task),
		ExecutionAttemptID: attemptID,
		Source:             source,
		Status:             model.ResultImportBatchStatusRunning,
		Fingerprint:        fingerprint,
		ArchiveBase:        s.cfg.Task.ArchiveDir,
		ArchivePrefix:      filepath.ToSlash(archivePrefix),
		OutputsKey:         "outputs.resolved.json",
		ObjectKeysJSON:     "[]",
		CountsJSON:         "{}",
		StartedAt:          startedAt,
	}
	if err := s.importBatchRepo.Create(batch); err != nil {
		fmt.Printf("WARNING: failed to create result import batch for task %s: %v\n", task.UUID, err)
		return nil, err
	}
	return batch, nil
}

func (s *TaskService) finishResultImportBatch(batch *model.ResultImportBatch, result *ImportResult, status model.ResultImportStatus, importErr string, finishedAt time.Time) error {
	if batch == nil || s.importBatchRepo == nil {
		return fmt.Errorf("result import audit repository is unavailable")
	}

	batch.FinishedAt = &finishedAt
	batch.Error = importErr
	switch status {
	case model.ResultImportStatusSuccess:
		batch.Status = model.ResultImportBatchStatusSuccess
	default:
		batch.Status = model.ResultImportBatchStatusFailed
	}
	if result != nil {
		batch.ObjectKeysJSON = marshalImportAuditJSON(result.SourceFiles)
		batch.CountsJSON = marshalImportAuditJSON(result.Counts)
		if batch.Error == "" {
			batch.Error = result.Error
		}
	}
	if err := s.importBatchRepo.Update(batch); err != nil {
		return fmt.Errorf("update result import audit batch for task %s: %w", batch.TaskUUID, err)
	}
	return nil
}

func marshalImportAuditJSON(value interface{}) string {
	if value == nil {
		return "null"
	}
	switch typed := value.(type) {
	case []string:
		if typed == nil {
			return "[]"
		}
	case map[string]int:
		if typed == nil {
			return "{}"
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "null"
	}
	return string(data)
}

func archiveImportFingerprint(task *model.Task, archiveDir string) string {
	if task == nil {
		return ""
	}
	outputsPath := filepath.Join(archiveDir, "outputs.resolved.json")
	var outputsMod int64
	if info, err := os.Stat(outputsPath); err == nil {
		outputsMod = info.ModTime().UnixNano()
	}
	payload := fmt.Sprintf("%s|%s|%d", task.UUID, archiveDir, outputsMod)
	sum := sha256.Sum256([]byte(payload))
	return fmt.Sprintf("%x", sum[:])
}

func cvmFinalManifestKey(task *model.Task) (string, error) {
	if task == nil {
		return "", fmt.Errorf("task is required")
	}
	if _, err := uuid.Parse(task.ExternalOrgID); err != nil {
		return "", fmt.Errorf("valid organization ID is required for CVM final manifest")
	}
	if _, err := uuid.Parse(task.UUID); err != nil {
		return "", fmt.Errorf("valid task UUID is required for CVM final manifest")
	}
	if _, err := uuid.Parse(task.ExecutionAttemptID); err != nil {
		return "", fmt.Errorf("valid execution attempt ID is required for CVM final manifest")
	}
	return path.Join("organizations", task.ExternalOrgID, "workflows", task.UUID, "final.json"), nil
}

func (s *TaskService) publishCVMFinalManifest(task *model.Task, finalizedAt time.Time) error {
	key, err := cvmFinalManifestKey(task)
	if err != nil {
		return err
	}
	manifest, err := json.Marshal(map[string]interface{}{
		"layout_version": 1,
		"task_uuid":      task.UUID,
		"attempt_id":     task.ExecutionAttemptID,
		"archive_prefix": path.Join("organizations", task.ExternalOrgID, "workflows", task.UUID, "attempts", task.ExecutionAttemptID),
		"finalized_at":   finalizedAt.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return fmt.Errorf("encode CVM final manifest: %w", err)
	}
	storage, err := newS3Storage(context.Background(), s.cfg.Storage)
	if err != nil {
		return err
	}
	if err := storage.put(context.Background(), key, "application/json", append(manifest, '\n')); err != nil {
		return fmt.Errorf("publish CVM final manifest: %w", err)
	}
	return nil
}

// RetryResultImport resets structured result import state and runs the archive import again.
func (s *TaskService) RetryResultImport(ctx context.Context, id string) (*model.TaskProgressResponse, error) {
	task, err := s.repo.FindByUUID(id)
	if err != nil {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	if task.Status != model.TaskStatusCompleted {
		return nil, fmt.Errorf("task is not completed")
	}
	if s.cfg.Task.ArchiveDir == "" {
		return nil, fmt.Errorf("archive directory is not configured")
	}
	archiveDir, err := taskArchiveDir(s.cfg.Task.ArchiveDir, task)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(archiveDir); err != nil {
		return nil, fmt.Errorf("archive not found for task: %s", id)
	}
	if !s.localArchiveReady(task, archiveDir) {
		return nil, fmt.Errorf("result archive is not ready; wait for archiving to complete")
	}

	if err := s.runTaskArchiveImport(task, archiveDir); err != nil {
		return nil, err
	}
	return s.GetTaskProgress(ctx, id)
}

