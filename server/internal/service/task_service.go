package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	octtask "github.com/SchemaBio/Octopus/pkg/taskengine"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/repository"
	"github.com/SchemaBio/YiJian/server/internal/sepiida"
	"github.com/SchemaBio/YiJian/server/internal/workflow"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TaskService struct {
	cfg             *config.Config
	db              *gorm.DB
	engine          *octtask.Engine
	sepiida         *sepiida.Client
	sepiidaLogs     *sepiida.LogClient
	overlay         *OverlayClient
	repo            *repository.TaskRepository
	importBatchRepo *repository.ResultImportBatchRepository
	uploadJobRepo   *repository.UploadJobRepository
	uploadFileRepo  *repository.UploadFileRepository
	assetRepo       *repository.DataAssetRepository
	sampleRepo      *repository.SampleRepository
	pipelineRepo    *repository.PipelineRepository
	baselineRepo    *repository.CNVBaselineRepository
	pedigreeRepo    *repository.PedigreeRepository
	mu              sync.RWMutex
}

const maxTaskLogBytes = octtask.MaxTaskLogBytes

// NewTaskService constructs a TaskService backed by a fresh Octopus taskengine.Engine.
func NewTaskService(cfg *config.Config) *TaskService {
	return NewTaskServiceWithDeps(cfg, nil, nil)
}

// NewTaskServiceWithDeps binds TaskService to an explicit *gorm.DB and shared
// Octopus pkg/taskengine.Engine (used by germline.Plugin for unified workers & routes).
func NewTaskServiceWithDeps(cfg *config.Config, db *gorm.DB, engine *octtask.Engine) *TaskService {
	var sepClient *sepiida.Client
	var ovClient *OverlayClient
	if engine != nil {
		sepClient = engine.Sepiida()
		ovClient = NewOverlayClientFromCore(engine.Overlay())
	}
	if sepClient == nil && cfg != nil && cfg.Sepiida.Enabled && cfg.Sepiida.QueryKey != "" {
		sepClient = sepiida.NewClient(cfg.Sepiida.ServerURL, cfg.Sepiida.QueryKey)
	}
	var sepLogClient *sepiida.LogClient
	if cfg != nil && cfg.Sepiida.Enabled && cfg.Sepiida.QueryKey != "" {
		sepLogClient = sepiida.NewLogClient(cfg.Sepiida.ServerURL, cfg.Sepiida.QueryKey)
	}
	if ovClient == nil && cfg != nil {
		ovClient = NewOverlayClient(cfg.Overlay)
	}
	if engine == nil {
		engine = octtask.NewEngine(db, cfg, ovClient.Core(), sepClient, octtask.BaseHooks{ProductName: model.GermlineProduct})
	}

	svc := &TaskService{
		cfg:             cfg,
		db:              db,
		engine:          engine,
		sepiida:         sepClient,
		sepiidaLogs:     sepLogClient,
		overlay:         ovClient,
		repo:            repository.NewTaskRepository(),
		importBatchRepo: repository.NewResultImportBatchRepository(),
		uploadJobRepo:   repository.NewUploadJobRepository(),
		uploadFileRepo:  repository.NewUploadFileRepository(),
		assetRepo:       repository.NewDataAssetRepository(),
		sampleRepo:      repository.NewSampleRepository(),
		pipelineRepo:    repository.NewPipelineRepository(),
		baselineRepo:    repository.NewCNVBaselineRepository(),
		pedigreeRepo:    repository.NewPedigreeRepository(),
	}

	if cfg != nil && cfg.Storage.BAMRetentionDays == 7 {
		svc.repo.EnableBAMRetention(cfg.Storage.S3Bucket)
	}
	return svc
}

func (s *TaskService) getDB() *gorm.DB {
	if s != nil && s.db != nil {
		return s.db
	}
	return resolveDB(nil)
}

func (s *TaskService) getEngine() *octtask.Engine {
	if s == nil {
		return nil
	}
	db := s.getDB()
	if s.engine != nil {
		if s.engine.DB() == db && s.engine.Overlay() == s.overlay.Core() && s.engine.Sepiida() == s.sepiida {
			return s.engine
		}
		if s.engine.Overlay() == s.overlay.Core() && s.engine.Sepiida() == s.sepiida {
			return s.engine.WithDB(db)
		}
	}
	eng := octtask.NewEngine(db, s.cfg, s.overlay.Core(), s.sepiida, octtask.BaseHooks{ProductName: model.GermlineProduct})
	s.engine = eng
	return eng
}

// Engine returns the underlying Octopus pkg/taskengine.Engine.
func (s *TaskService) Engine() *octtask.Engine { return s.getEngine() }

// KillLocalProcess terminates and unregisters an active local process via TaskEngine.
func (s *TaskService) KillLocalProcess(taskUUID string) bool {
	eng := s.getEngine()
	if eng == nil {
		return false
	}
	return eng.Processes().Kill(taskUUID)
}

func (s *TaskService) admitTask(ctx context.Context, action string, actor model.OverlayActor, task *model.Task) error {
	if s.overlay == nil {
		return nil
	}
	return s.overlay.AdmitTask(ctx, model.OverlayTaskAdmissionRequest{
		Action:      action,
		Actor:       actor,
		Task:        model.NewOverlayTaskSnapshot(task),
		RequestedAt: time.Now(),
	})
}

func (s *TaskService) emitTaskEvent(event string, actor model.OverlayActor, task *model.Task, previousStatus model.TaskStatus, message string) {
	if err := s.emitTaskEventWithError(event, actor, task, previousStatus, message); err != nil {
		fmt.Printf("WARNING: overlay task event %s failed for %s: %v\n", event, task.UUID, err)
	}
}

func (s *TaskService) emitTaskEventWithError(event string, actor model.OverlayActor, task *model.Task, previousStatus model.TaskStatus, message string) error {
	if s.overlay == nil || task == nil {
		return nil
	}
	req := model.OverlayTaskEventRequest{
		Event:          event,
		Actor:          actor,
		Task:           model.NewOverlayTaskSnapshot(task),
		PreviousStatus: previousStatus,
		OccurredAt:     time.Now(),
		Message:        message,
	}
	if task.Executor == model.ExecutorCVM && task.ExecutionAttemptID != "" && task.Version > 0 {
		req.EventID = model.ExecutionEventID(task.ExecutionAttemptID, task.Version, event)
		req.Version = task.Version
	}
	return s.overlay.EmitTaskEvent(context.Background(), req)
}

func (s *TaskService) emitStatusEvent(task *model.Task, previousStatus model.TaskStatus) {
	if task == nil || previousStatus == task.Status {
		return
	}
	event := ""
	switch task.Status {
	case model.TaskStatusQueued, model.TaskStatusWaitingData:
		event = model.OverlayTaskEventQueued
	case model.TaskStatusRunning:
		event = model.OverlayTaskEventRunning
	case model.TaskStatusCompleted:
		event = model.OverlayTaskEventCompleted
	case model.TaskStatusFailed:
		event = model.OverlayTaskEventFailed
	case model.TaskStatusCancelled:
		event = model.OverlayTaskEventCancelled
	}
	if event != "" {
		s.emitTaskEvent(event, model.OverlayActor{}, task, previousStatus, task.Error)
	}
}

func (s *TaskService) getExecutorPath(executor model.ExecutorType) string {
	return octtask.LocalExecutorPath(s.cfg, executor)
}

func (s *TaskService) getConfigFile(executor model.ExecutorType, _ string) string {
	return octtask.LocalExecutorConfigFile(s.cfg, executor)
}

func validateTemplateName(name string) error {
	return octtask.ValidateTemplateName(name)
}

func ensurePathInsideBase(base, path string) error {
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return err
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(baseAbs, pathAbs)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("path escapes base directory")
	}
	return nil
}

func resolveRegularFileInsideBase(base, path string) (string, error) {
	return octtask.ResolveRegularFileInsideBase(base, path)
}

func readTaskLogFile(base, path string) (string, error) {
	return octtask.ReadTaskLogFile(base, path)
}

func actorCanUseOwnedResource(actor model.OverlayActor, ownerID uint) bool {
	if actor.Role == string(model.SystemRoleSuperAdmin) {
		return true
	}
	return actor.SharedInstance || (ownerID != 0 && ownerID == actor.UserID)
}

// StartTask starts a queued, waiting_for_data, or failed task.
// Before launching, it verifies that all input data files are accessible.
func (s *TaskService) StartTask(ctx context.Context, id string, actor model.OverlayActor) (*model.Task, error) {
	peek, err := s.repo.FindByUUID(id)
	if err != nil {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	if err := requireAnalysisAvailable(peek.Template); err != nil {
		return nil, err
	}

	if peek.Executor == model.ExecutorCVM {
		return s.enqueueCVM(ctx, id, actor)
	}
	if peek.Executor == model.ExecutorExample {
		return nil, fmt.Errorf("create a new analysis to use example FASTQs")
	}

	task, previousStatus, err := s.claimLocalStart(ctx, id)
	if err != nil {
		return nil, err
	}

	if err := s.getDB().Transaction(func(tx *gorm.DB) error { return validateSavedTaskResources(tx, task) }); err != nil {
		s.releaseLocalStart(task)
		return nil, err
	}
	if err := s.stageDataFiles(task); err != nil {
		s.releaseLocalStart(task)
		return nil, fmt.Errorf("failed to stage data files: %w", err)
	}
	var dispatch *model.CVMDispatchResponse
	var cvmRequest model.CVMDispatchRequest
	if task.Executor == model.ExecutorCVM {
		cvmRequest, err = s.buildCVMDispatchRequest(ctx, actor, task)
		if err != nil {
			s.markCVMStartFailedWithError(task, err.Error())
			s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, task, previousStatus, err.Error())
			return nil, err
		}
	}
	if err := s.admitTask(ctx, model.OverlayAdmissionActionStart, actor, task); err != nil {
		if task.Executor == model.ExecutorCVM {
			s.markCVMStartFailedWithError(task, err.Error())
			s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, task, previousStatus, err.Error())
		} else {
			s.releaseLocalStart(task)
		}
		return nil, err
	}

	if task.Executor == model.ExecutorCVM {
		var err error
		dispatch, err = s.overlay.DispatchCVMTask(ctx, cvmRequest)
		if err != nil {
			if serviceOverlayDispatchOutcomeKnown(err) {
				s.markCVMStartFailedWithError(task, err.Error())
				s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, task, previousStatus, err.Error())
				return nil, err
			}
			// A transport error has an unknown outcome. Preserve DISPATCHING
			// and this attempt so the asynchronous CVM callback can reconcile it.
			// Treat the accepted control-plane state as a successful start request;
			// returning an error here invites a user retry while Tencent may already
			// be creating the instance.
			s.markCVMDispatchUnknown(task, err.Error())
			return task, nil
		}
	}
	if dispatch != nil && dispatch.InstanceID == "" {
		// Squid accepted the attempt but is waiting for spot capacity (or is
		// reconciling an uncertain cloud response). Keep the task queued and let
		// the asynchronous state event transition it to running.
		task.Status = model.TaskStatusQueued
		task.Progress = 0
		task.VMStatus = strings.ToUpper(strings.TrimSpace(dispatch.InstanceState))
		if task.VMStatus == "" {
			task.VMStatus = "DISPATCHING"
		}
		task.CVMDispatchNextRetryAt = dispatch.RetryAt
		task.CVMDispatchRetryDeadlineAt = dispatch.RetryDeadlineAt
		task.CVMDispatchRetryCount = dispatch.RetryCount
		task.Error = "CVM dispatch is awaiting confirmation"
		task.UpdatedAt = time.Now()
		if err := s.repo.Update(task); err != nil {
			return nil, err
		}
		s.emitTaskEvent(model.OverlayTaskEventQueued, actor, task, previousStatus, task.Error)
		return task, nil
	}

	task.Progress = 0
	task.Error = ""
	now := time.Now()
	if previousStatus == model.TaskStatusFailed || previousStatus == model.TaskStatusCancelled {
		task.RecordRetry(now)
	}
	if task.Executor == model.ExecutorCVM {
		// A cloud instance being provisioned is not the same as a workflow
		// running. Sepiida/Squid will confirm the business-running phase after
		// node initialization and MiniWDL startup. Squid separately bills node
		// occupancy from cloud provisioning, including initialization.
		task.Status = model.TaskStatusQueued
		task.ExecutionPhase = "bootstrapping"
		task.PhaseUpdatedAt = &now
		task.StartedAt = nil
	} else {
		task.Status = model.TaskStatusRunning
		task.ExecutionPhase = "running"
		task.PhaseUpdatedAt = &now
		task.StartedAt = &now
	}
	task.UpdatedAt = now
	if dispatch != nil {
		task.CVMInstanceID = dispatch.InstanceID
		task.VMStatus = dispatch.InstanceState
		task.CVMDispatchNextRetryAt = dispatch.RetryAt
		task.CVMDispatchRetryDeadlineAt = dispatch.RetryDeadlineAt
		task.CVMDispatchRetryCount = dispatch.RetryCount
	}

	if err := s.repo.Update(task); err != nil {
		if dispatch != nil {
			_ = s.overlay.CancelCVMTask(context.Background(), model.CVMCancelRequest{Actor: actor, TaskUUID: task.UUID, AttemptID: task.ExecutionAttemptID, Reason: "Octopus task update failed"})
			s.markCVMStartFailed(task)
		} else {
			s.releaseLocalStart(task)
		}
		s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, task, previousStatus, err.Error())
		return nil, err
	}

	if task.Executor == model.ExecutorCVM {
		s.emitTaskEvent(model.OverlayTaskEventQueued, actor, task, previousStatus, "CVM node is initializing")
	} else {
		s.emitTaskEvent(model.OverlayTaskEventRunning, actor, task, previousStatus, "")
	}
	if task.Executor != model.ExecutorCVM {
		go s.launchTask(task)
	}

	return task, nil
}

// StopTask stops a running task
func (s *TaskService) StopTask(ctx context.Context, id string, actor model.OverlayActor) (*model.Task, error) {
	task, err := s.repo.FindByUUID(id)
	if err != nil {
		return nil, fmt.Errorf("task not found: %s", id)
	}

	if task.Executor == model.ExecutorCVM {
		request := model.CVMCancelRequest{Actor: actor, TaskUUID: task.UUID, AttemptID: task.ExecutionAttemptID, Reason: cvmTerminationReason(task, model.OverlayTaskEventCancelled)}
		cancelled, cancelErr := s.cancelCVM(ctx, id, request)
		if cancelErr != nil {
			return nil, cancelErr
		}
		return cancelled, nil
	}

	if task.Status != model.TaskStatusRunning {
		return nil, fmt.Errorf("task is not running")
	}
	s.KillLocalProcess(id)

	task.Status = model.TaskStatusQueued
	task.Progress = 0
	if task.Executor == model.ExecutorCVM {
		task.VMStatus = "TERMINATED"
	}
	now := time.Now()
	task.UpdatedAt = now

	if err := s.repo.Update(task); err != nil {
		return nil, err
	}

	s.emitTaskEvent(model.OverlayTaskEventQueued, actor, task, model.TaskStatusRunning, "")
	return task, nil
}

// RetryTask retries a failed, cancelled, or waiting_for_data task
func (s *TaskService) RetryTask(ctx context.Context, id string, actor model.OverlayActor) (*model.Task, error) {
	task, err := s.repo.FindByUUID(id)
	if err != nil {
		return nil, fmt.Errorf("task not found: %s", id)
	}
	if task.Executor == model.ExecutorExample {
		return nil, fmt.Errorf("create a new analysis to use example FASTQs")
	}
	if err := requireAnalysisAvailable(task.Template); err != nil {
		return nil, err
	}

	if task.Executor == model.ExecutorCVM {
		return s.enqueueCVM(ctx, id, actor)
	}
	if task.Template == "trio" && task.Status == model.TaskStatusWaitingData && s.supportsWaitingTrio() {
		return s.StartTask(ctx, id, actor)
	}

	if task.Status != model.TaskStatusFailed &&
		task.Status != model.TaskStatusCancelled &&
		task.Status != model.TaskStatusWaitingData {
		return nil, fmt.Errorf("task cannot be retried from status: %s", task.Status)
	}

	if task.Status == model.TaskStatusWaitingData {
		ready, reason := s.checkDataReady(task)
		if !ready {
			return nil, fmt.Errorf("data still not ready: %s", reason)
		}
	}

	if task.Executor != model.ExecutorCVM {
		if err := s.stageDataFiles(task); err != nil {
			return nil, fmt.Errorf("failed to stage data files: %w", err)
		}
	}

	previousStatus := task.Status
	if task.Executor == model.ExecutorCVM {
		forceNew := !strings.EqualFold(strings.TrimSpace(task.VMStatus), "DISPATCHING")
		if err := s.prepareCVMExecutionAttempt(task, forceNew); err != nil {
			return nil, err
		}
	} else {
		task.ExecutionAttemptID = uuid.New().String()
		task.UpdatedAt = time.Now()
		if err := s.repo.Update(task); err != nil {
			return nil, fmt.Errorf("persist execution attempt: %w", err)
		}
	}
	var dispatch *model.CVMDispatchResponse
	var cvmRequest model.CVMDispatchRequest
	if task.Executor == model.ExecutorCVM {
		cvmRequest, err = s.buildCVMDispatchRequest(ctx, actor, task)
		if err != nil {
			s.markCVMStartFailedWithError(task, err.Error())
			s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, task, previousStatus, err.Error())
			return nil, err
		}
	}
	if err := s.admitTask(ctx, model.OverlayAdmissionActionRetry, actor, task); err != nil {
		if task.Executor == model.ExecutorCVM {
			s.markCVMStartFailedWithError(task, err.Error())
			s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, task, previousStatus, err.Error())
		}
		return nil, err
	}

	if task.Executor == model.ExecutorCVM {
		var err error
		dispatch, err = s.overlay.DispatchCVMTask(ctx, cvmRequest)
		if err != nil {
			if serviceOverlayDispatchOutcomeKnown(err) {
				s.markCVMStartFailedWithError(task, err.Error())
				s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, task, previousStatus, err.Error())
				return nil, err
			}
			s.markCVMDispatchUnknown(task, err.Error())
			return task, nil
		}
	}
	if dispatch != nil && dispatch.InstanceID == "" {
		task.Status = model.TaskStatusQueued
		task.Progress = 0
		task.VMStatus = strings.ToUpper(strings.TrimSpace(dispatch.InstanceState))
		if task.VMStatus == "" {
			task.VMStatus = "DISPATCHING"
		}
		task.CVMDispatchNextRetryAt = dispatch.RetryAt
		task.CVMDispatchRetryDeadlineAt = dispatch.RetryDeadlineAt
		task.CVMDispatchRetryCount = dispatch.RetryCount
		task.Error = "CVM dispatch is awaiting confirmation"
		task.UpdatedAt = time.Now()
		if err := s.repo.Update(task); err != nil {
			return nil, err
		}
		s.emitTaskEvent(model.OverlayTaskEventQueued, actor, task, previousStatus, task.Error)
		return task, nil
	}

	task.Progress = 0
	task.Error = ""
	now := time.Now()
	task.RecordRetry(now)
	if task.Executor == model.ExecutorCVM {
		task.Status = model.TaskStatusQueued
		task.ExecutionPhase = "bootstrapping"
		task.PhaseUpdatedAt = &now
		task.StartedAt = nil
	} else {
		task.Status = model.TaskStatusRunning
		task.StartedAt = &now
	}
	task.UpdatedAt = now
	if dispatch != nil {
		task.CVMInstanceID = dispatch.InstanceID
		task.VMStatus = dispatch.InstanceState
		task.CVMDispatchNextRetryAt = dispatch.RetryAt
		task.CVMDispatchRetryDeadlineAt = dispatch.RetryDeadlineAt
		task.CVMDispatchRetryCount = dispatch.RetryCount
	}

	if err := s.repo.Update(task); err != nil {
		if dispatch != nil {
			_ = s.overlay.CancelCVMTask(context.Background(), model.CVMCancelRequest{Actor: actor, TaskUUID: task.UUID, AttemptID: task.ExecutionAttemptID, Reason: "Octopus task retry update failed"})
			s.markCVMStartFailed(task)
		}
		s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, task, previousStatus, err.Error())
		return nil, err
	}

	if task.Executor == model.ExecutorCVM {
		s.emitTaskEvent(model.OverlayTaskEventQueued, actor, task, previousStatus, "CVM node is initializing")
	} else {
		s.emitTaskEvent(model.OverlayTaskEventRunning, actor, task, previousStatus, "")
	}
	if task.Executor != model.ExecutorCVM {
		go s.launchTask(task)
	}

	return task, nil
}

// launchTask starts miniwdl as a detached process and returns immediately.
// Sepiida Agent monitors the filesystem and reports progress to Sepiida Server.
// The syncLoop periodically updates Octopus DB from Sepiida Server.
func (s *TaskService) launchTask(task *model.Task) {
	// Write input JSON
	inputFile := filepath.Join(s.cfg.Task.OutputDir, task.ID+"_inputs.json")
	inputJSON := []byte(task.InputJSON)
	var executionInputs map[string]interface{}
	if err := json.Unmarshal(inputJSON, &executionInputs); err != nil {
		s.updateTaskError(task, "Failed to parse workflow inputs")
		return
	}
	if task.Template == "trio" {
		content, _ := executionInputs["TrioWES.ped_content"].(string)
		pedPath, _ := executionInputs["TrioWES.ped"].(string)
		if content == "" || pedPath == "" {
			s.updateTaskError(task, "Trio PED input is missing")
			return
		}
		if err := os.MkdirAll(filepath.Dir(pedPath), 0750); err != nil {
			s.updateTaskError(task, err.Error())
			return
		}
		if err := os.WriteFile(pedPath, []byte(content), 0600); err != nil {
			s.updateTaskError(task, err.Error())
			return
		}
	}
	// Sample files are stored under fastq_r1/fastq_r2. miniwdl only accepts
	// the workflow's declared inputs, so project them before launch.
	wdlInputs, err := localMiniWDLInputs(task.Template, executionInputs)
	if err != nil {
		s.updateTaskError(task, fmt.Sprintf("Failed to prepare workflow inputs: %v", err))
		return
	}
	genome, _ := executionInputs["reference_genome"].(string)
	workflow.UseLocalReferenceDir(wdlInputs, task.Template, genome, s.cfg.Task.ReferenceDir)
	workflow.UseLocalRuntimeConfig(wdlInputs, task.Template, s.cfg.Task.TemplateDir, string(task.Executor), os.Getenv("WORKFLOW_RUNTIME_CONFIG"), runtime.NumCPU())
	encoded, err := json.Marshal(wdlInputs)
	if err != nil {
		s.updateTaskError(task, "Failed to encode workflow inputs")
		return
	}
	inputJSON = encoded
	if err := os.WriteFile(inputFile, inputJSON, 0600); err != nil {
		s.updateTaskError(task, fmt.Sprintf("Failed to write input file: %v", err))
		return
	}

	// Create log directory
	logPath := filepath.Join(s.cfg.Task.OutputDir, task.UUID, "octopus.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0750); err != nil {
		_ = os.Remove(inputFile)
		s.updateTaskError(task, fmt.Sprintf("Failed to create task log directory: %v", err))
		return
	}

	cmd := s.miniWDLCommand(task, inputFile)

	// Detach from parent process
	cmd.SysProcAttr = &syscall.SysProcAttr{}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err == nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}

	// Start (non-blocking) — returns immediately
	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		_ = os.Remove(inputFile)
		s.updateTaskError(task, fmt.Sprintf("Failed to start miniwdl: %v", err))
		return
	}

	task.LogPath = logPath
	s.repo.Update(task)

	s.getEngine().Processes().Register(task.ID, cmd)

	// Background wait: reap the process when it exits.
	// This is a fallback — Sepiida Agent is the authoritative status source.
	go func() {
		err := cmd.Wait()
		if logFile != nil {
			_ = logFile.Close()
		}

		_ = os.Remove(inputFile)

		s.getEngine().Processes().Unregister(task.ID)

		// Only update status if Sepiida hasn't already done so via sync loop.
		// Check current DB status first.
		current, dbErr := s.repo.FindByUUID(task.UUID)
		if dbErr == nil && (current.Status == model.TaskStatusCompleted ||
			current.Status == model.TaskStatusFailed ||
			current.Status == model.TaskStatusCancelled) {
			return // Sepiida already handled it
		}

		previousStatus := task.Status
		finishedAt := time.Now()
		task.ExecutionPhase = "terminal"
		task.PhaseUpdatedAt = &finishedAt
		if err != nil {
			task.Status = model.TaskStatusFailed
			task.Error = err.Error()
		} else {
			task.Status = model.TaskStatusCompleted
			task.Progress = 100
		}
		task.FinishedAt = &finishedAt
		task.UpdatedAt = finishedAt
		s.repo.Update(task)
		s.syncCNVBaselineOutput(task, "")
		s.emitStatusEvent(task, previousStatus)
		if task.Status == model.TaskStatusCompleted {
			s.importTaskArchive(task)
		}
	}()
}

func (s *TaskService) miniWDLCommand(task *model.Task, inputFile string) *exec.Cmd {
	cmd := octtask.MiniWDLCommand(s.cfg, task.Executor, task.Template, task.ConfigFile, task.UUID, inputFile)
	if strings.TrimSpace(s.cfg.Task.TemplateDir) != "" {
		cmd.Dir = s.cfg.Task.TemplateDir
	}
	return cmd
}

func (s *TaskService) updateTaskError(task *model.Task, errMsg string) {
	s.mu.Lock()
	previousStatus := task.Status
	task.Status = model.TaskStatusFailed
	task.Error = errMsg
	now := time.Now()
	if task.Executor != model.ExecutorCVM {
		task.ExecutionPhase = "terminal"
		task.PhaseUpdatedAt = &now
	}
	task.FinishedAt = &now
	task.UpdatedAt = now
	s.repo.Update(task)
	s.mu.Unlock()
	s.emitTaskEvent(model.OverlayTaskEventFailed, model.OverlayActor{}, task, previousStatus, errMsg)
}

// GetTask retrieves a task by UUID
func (s *TaskService) GetTask(ctx context.Context, id string) (*model.Task, error) {
	return s.repo.FindByUUID(id)
}

// GetTaskProgress retrieves task with Sepiida progress
func (s *TaskService) GetTaskProgress(ctx context.Context, id string) (*model.TaskProgressResponse, error) {
	task, err := s.repo.FindByUUID(id)
	if err != nil {
		return nil, fmt.Errorf("task not found: %s", id)
	}

	resp := &model.TaskProgressResponse{
		ExecutionPhase: task.ExecutionPhase, ExecutionReasonCode: task.ExecutionReasonCode, AttemptID: task.ExecutionAttemptID, PhaseUpdatedAt: task.PhaseUpdatedAt,
		BootstrapPhase: task.BootstrapPhase, BootstrapLastHeartbeatAt: task.BootstrapLastHeartbeatAt,
		DiagnosticHoldUntil: task.DiagnosticHoldUntil, DiagnosticSummary: task.DiagnosticSummary,
		ID:                      task.UUID,
		UUID:                    task.UUID,
		Name:                    task.Name,
		Template:                task.Template,
		Status:                  task.Status,
		Progress:                task.Progress,
		ExecutionAttemptID:      task.ExecutionAttemptID,
		VMStatus:                task.VMStatus,
		DispatchNextRetryAt:     task.CVMDispatchNextRetryAt,
		DispatchRetryDeadlineAt: task.CVMDispatchRetryDeadlineAt,
		DispatchRetryCount:      task.CVMDispatchRetryCount,
		CreatedAt:               task.CreatedAt,
		ExpiresAt:               task.ExpiresAt,
		ResultImportStatus:      task.ResultImportStatus,
		ResultImportError:       task.ResultImportError,
		ResultImportedAt:        task.ResultImportedAt,
		ResultImportFingerprint: task.ResultImportFingerprint,
		ResultImportAttempts:    task.ResultImportAttempts,
	}
	if task.Executor == model.ExecutorCVM {
		resp.NodeLiveness = nodeLiveness(task.BootstrapLastHeartbeatAt, time.Now().UTC())
		if task.Status == model.TaskStatusRunning || task.Status == model.TaskStatusCompleted || task.Progress > 0 {
			analysis := workflow.CalculateAnalysisProgress(task.Template, nil, task.Status == model.TaskStatusCompleted)
			if analysis.Percent < task.Progress {
				analysis.Percent = task.Progress
			}
			resp.AnalysisProgress = analysis
		}
		if task.ExecutionAttemptID != "" {
			if s.sepiida == nil {
				resp.AgentLiveness = &model.AgentLiveness{State: "legacy/unknown"}
			} else if session, statusErr := s.sepiida.GetAgentStatus(task.UUID, task.ExecutionAttemptID); statusErr == nil && session != nil {
				resp.AgentLiveness = agentLiveness(session, time.Now().UTC())
			} else if errors.Is(statusErr, sepiida.ErrNotFound) {
				resp.AgentLiveness = &model.AgentLiveness{State: "legacy/unknown"}
			} else if statusErr == nil {
				resp.AgentLiveness = &model.AgentLiveness{State: "legacy/unknown"}
			} else {
				resp.AgentLiveness = &model.AgentLiveness{State: "unknown"}
			}
		}
	}

	// Query Sepiida for real-time progress
	if s.sepiida != nil && task.UUID != "" {
		sepiidaWorkflow, tasks, err := s.sepiida.GetWorkflowWithTasks(task.UUID, sepiidaWorkflowAgentID(task))
		if err == nil && sepiidaWorkflow != nil && s.currentWorkflowReport(task, sepiidaWorkflow) {
			s.reconcileLocalCachedCalls(task, sepiidaWorkflow, tasks)
			resp.Sepiida = sepiidaWorkflow
			resp.Tasks = tasks
			s.syncTaskFromSepiida(task)
			resp.Status = task.Status
			resp.Progress = task.Progress
			resp.ResultImportStatus = task.ResultImportStatus
			resp.ResultImportError = task.ResultImportError
			resp.ResultImportedAt = task.ResultImportedAt
			resp.ResultImportFingerprint = task.ResultImportFingerprint
			resp.ResultImportAttempts = task.ResultImportAttempts
			resp.ExecutionPhase = task.ExecutionPhase
			resp.ExecutionReasonCode = task.ExecutionReasonCode
			resp.AttemptID = task.ExecutionAttemptID
			resp.PhaseUpdatedAt = task.PhaseUpdatedAt
			resp.BootstrapPhase = task.BootstrapPhase
			resp.BootstrapLastHeartbeatAt = task.BootstrapLastHeartbeatAt
			resp.DiagnosticHoldUntil = task.DiagnosticHoldUntil
			resp.DiagnosticSummary = task.DiagnosticSummary
			resp.VMStatus = task.VMStatus
			resp.DispatchNextRetryAt = task.CVMDispatchNextRetryAt
			resp.DispatchRetryDeadlineAt = task.CVMDispatchRetryDeadlineAt
			resp.DispatchRetryCount = task.CVMDispatchRetryCount
			if task.Executor == model.ExecutorCVM {
				analysis := workflow.CalculateAnalysisProgress(task.Template, tasks, sepiidaWorkflow.Status == model.SepiidaStatusSuccess)
				if task.ExecutionPhase == "archiving" && analysis.Percent < 99 {
					analysis.Percent = 99
				}
				if task.Status == model.TaskStatusCompleted {
					analysis.Percent = 100
				}
				if analysis.Percent < task.Progress {
					analysis.Percent = task.Progress
				}
				resp.AnalysisProgress = analysis
				resp.NodeLiveness = nodeLiveness(task.BootstrapLastHeartbeatAt, time.Now().UTC())
			}
		}
	}

	return resp, nil
}

func nodeLiveness(lastSeen *time.Time, now time.Time) *model.Liveness {
	return octtask.NodeLiveness(lastSeen, now)
}

func agentLiveness(session *model.SepiidaAgentSession, now time.Time) *model.AgentLiveness {
	return octtask.AgentLiveness(session, now)
}

// ListTasks lists tasks with optional filtering
func (s *TaskService) ListTasks(ctx context.Context, query *model.TaskListQuery) (*model.TaskListResponse, error) {
	tasks, total, err := s.repo.PaginateByQuery(query)
	if err != nil {
		return nil, err
	}

	items := make([]model.TaskResponse, len(tasks))
	for i, task := range tasks {
		items[i] = task.ToResponse()
	}

	return &model.TaskListResponse{
		Total: total,
		Items: items,
	}, nil
}

// ListTasksAudit lists tasks with the enriched audit response shape (for
// cross-org monitoring consumers like Cuttlefish). Reuses PaginateByQuery,
// which now honors Search/CreatedSince/UpdatedSince filters.
func (s *TaskService) ListTasksAudit(ctx context.Context, query *model.TaskListQuery) (*model.TaskAuditListResponse, error) {
	tasks, total, err := s.repo.PaginateByQuery(query)
	if err != nil {
		return nil, err
	}

	items := make([]model.TaskAuditResponse, len(tasks))
	for i, task := range tasks {
		items[i] = task.ToAuditResponse()
	}

	return &model.TaskAuditListResponse{
		Total: total,
		Items: items,
	}, nil
}

// DeleteTask removes a task from normal queries. Active CVM tasks retain a
// durable delete intent and are hidden automatically after Squid confirms that
// their cloud resource has reached a terminal state.
func (s *TaskService) DeleteTask(ctx context.Context, id string, actor model.OverlayActor) error {
	task, err := s.repo.FindByUUID(id)
	if err != nil {
		return fmt.Errorf("task not found: %s", id)
	}

	if task.Executor == model.ExecutorCVM && task.ExecutionAttemptID != "" && task.ExecutionPhase != "terminal" {
		// Deleting an active CVM is asynchronous. Persist the user's intent so
		// the terminal Squid callback can hide the task automatically after the
		// cloud resource is confirmed gone.
		now := time.Now().UTC()
		if err := s.getDB().WithContext(ctx).Model(&model.Task{}).
			Where("id = ? AND delete_requested_at IS NULL", task.ID).
			Update("delete_requested_at", now).Error; err != nil {
			return err
		}
		task.DeleteRequestedAt = &now
		request := model.CVMCancelRequest{Actor: actor, TaskUUID: task.UUID, AttemptID: task.ExecutionAttemptID, Reason: cvmTerminationReason(task, model.OverlayTaskEventCancelled)}
		_, err := s.cancelCVM(ctx, id, request)
		if err != nil {
			return err
		}
		return nil
	}
	if task.Status == model.TaskStatusRunning || task.Status == model.TaskStatusQueued || task.Status == model.TaskStatusWaitingData || task.Status == model.TaskStatusCancelled {
		s.KillLocalProcess(id)

		previousStatus := task.Status
		task.Status = model.TaskStatusCancelled
		now := time.Now()
		if task.FinishedAt == nil {
			task.FinishedAt = &now
		}
		task.UpdatedAt = now

		if err := s.repo.Update(task); err != nil {
			return err
		}
		if taskCancellationNeedsOverlay(task) && strings.TrimSpace(task.ExecutionAttemptID) != "" {
			if err := s.emitTaskEventWithError(model.OverlayTaskEventCancelled, actor, task, previousStatus, "task deleted by user"); err != nil {
				return fmt.Errorf("task cancellation settlement failed: %w", err)
			}
		}
	}

	return s.repo.DeleteByID(task.ID)
}

func taskDataAssetUseAllowed(asset *model.DataAsset, actor model.OverlayActor) bool {
	if asset == nil {
		return false
	}
	if actor.OrgID != "" {
		return asset.ExternalOrgID == actor.OrgID
	}
	if actor.SharedInstance {
		return asset.ExternalOrgID == ""
	}
	if actor.Role == string(model.SystemRoleSuperAdmin) {
		return true
	}
	return asset.ExternalOrgID == "" && asset.CreatedBy == actor.UserID
}

func taskCancellationNeedsOverlay(task *model.Task) bool {
	return task != nil && task.Executor == model.ExecutorCVM
}

// UpdateTask updates task fields
var ErrTaskNotEditable = errors.New("仅失败或待启动的任务允许编辑")

func validateTaskEditState(task *model.Task) error {
	if task.InterpretationCompletedAt != nil {
		return ErrInterpretationCompleted
	}
	if task.Status != model.TaskStatusFailed && task.Status != model.TaskStatusQueued {
		return ErrTaskNotEditable
	}
	if task.Executor == model.ExecutorCVM && task.ExecutionPhase != "" && task.ExecutionPhase != "idle" && task.ExecutionPhase != "terminal" {
		return ErrTaskNotEditable
	}
	return nil
}

func (s *TaskService) UpdateTask(ctx context.Context, id string, req *model.TaskUpdateRequest) (*model.Task, error) {
	if req == nil {
		return nil, fmt.Errorf("task update is required")
	}
	var task model.Task
	err := s.getDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("uuid=?", id).First(&task).Error; err != nil {
			return fmt.Errorf("task not found: %s", id)
		}
		if err := validateTaskEditState(&task); err != nil {
			return err
		}
		changes := map[string]interface{}{"updated_at": time.Now(), "version": task.Version + 1}
		if req.InternalID != "" {
			task.InternalID = req.InternalID
			changes["internal_id"] = req.InternalID
		}
		if req.Pipeline != "" {
			task.Pipeline = req.Pipeline
			changes["pipeline"] = req.Pipeline
		}
		if req.Remark != "" {
			task.Remark = req.Remark
			changes["remark"] = req.Remark
		}
		task.UpdatedAt = changes["updated_at"].(time.Time)
		task.Version++
		// The locked current state and a field-only update prevent stale edit forms
		// from overwriting execution state when start/finish races with editing.
		return tx.Model(&task).Updates(changes).Error
	})
	if err != nil {
		return nil, err
	}
	return &task, nil
}

// GetTaskLogs retrieves task logs, preferring Sepiida Server when configured.
func (s *TaskService) GetTaskLogs(ctx context.Context, id string) (string, error) {
	task, err := s.repo.FindByUUID(id)
	if err != nil {
		return "", fmt.Errorf("task not found: %s", id)
	}

	if s.sepiidaLogs != nil && task.UUID != "" {
		entry, logErr := s.sepiidaLogs.GetWorkflowLog(ctx, task.UUID, sepiidaWorkflowAgentID(task))
		if logErr == nil && entry != nil {
			return entry.Content, nil
		}
		if logErr != nil && !errors.Is(logErr, sepiida.ErrNotFound) {
			return "", logErr
		}
	}
	if task.Executor == model.ExecutorCVM {
		return "", fmt.Errorf("no log file available")
	}

	taskOutputDir := filepath.Join(s.cfg.Task.OutputDir, task.UUID)
	if task.LogPath != "" {
		if logs, err := readTaskLogFile(taskOutputDir, task.LogPath); err == nil {
			return logs, nil
		}
	}

	if task.UUID != "" {
		lastLink := filepath.Join(s.cfg.Task.OutputDir, task.UUID, "_LAST")
		if target, err := os.Readlink(lastLink); err == nil {
			lastDir := filepath.Join(taskOutputDir, target)
			workflowLog := filepath.Join(lastDir, "workflow.log")
			if logs, err := readTaskLogFile(taskOutputDir, workflowLog); err == nil {
				return logs, nil
			} else if strings.Contains(err.Error(), "escapes base directory") || strings.Contains(err.Error(), "not regular") {
				return "", fmt.Errorf("invalid log symlink target")
			}
		}
	}

	return "", fmt.Errorf("no log file available")
}
