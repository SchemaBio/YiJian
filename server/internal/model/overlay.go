package model

import (
	"time"

	octoverlay "github.com/SchemaBio/Octopus/pkg/overlay"
)

const GermlineProduct = "germline"

const (
	OverlayAdmissionActionCreate = octoverlay.AdmissionActionCreate
	OverlayAdmissionActionStart  = octoverlay.AdmissionActionStart
	OverlayAdmissionActionRetry  = octoverlay.AdmissionActionRetry
)

const (
	OverlayTaskEventCreated          = octoverlay.TaskEventCreated
	OverlayTaskEventRunning          = octoverlay.TaskEventRunning
	OverlayTaskEventQueued           = octoverlay.TaskEventQueued
	OverlayTaskEventCompleted        = octoverlay.TaskEventCompleted
	OverlayTaskEventArchiveCompleted = octoverlay.TaskEventArchiveCompleted
	OverlayTaskEventFailed           = octoverlay.TaskEventFailed
	OverlayTaskEventCancelled        = octoverlay.TaskEventCancelled
	OverlayTaskEventStartFailed      = octoverlay.TaskEventStartFailed
)

type (
	OverlayActor                 = octoverlay.Actor
	OverlayTaskAdmissionResponse = octoverlay.TaskAdmissionResponse
	CVMInputDownload             = octoverlay.CVMInputDownload
	CVMInlineFile                = octoverlay.CVMInlineFile
	CVMExecutionSpec             = octoverlay.CVMExecutionSpec
	CVMInputRefreshRequest       = octoverlay.CVMInputRefreshRequest
	CVMInputRefreshResponse      = octoverlay.CVMInputRefreshResponse
	CVMDispatchResponse          = octoverlay.CVMDispatchResponse
	CVMCancelRequest             = octoverlay.CVMCancelRequest
	OverlayCreditChargeRequest   = octoverlay.CreditChargeRequest
	OverlayCreditRefundRequest   = octoverlay.CreditRefundRequest
	OverlayCreditResponse        = octoverlay.CreditResponse
)

const (
	BillingCodeCNVBaselineInput = octoverlay.BillingCodeCNVBaselineInput
	BillingCodeResultZIP        = octoverlay.BillingCodeResultZIP
	BillingCodeResultBAM        = octoverlay.BillingCodeResultBAM
)

type OverlayTaskSnapshot struct {
	Product          string     `json:"product,omitempty"`
	ReasonCode       string     `json:"reason_code,omitempty"`
	Version          uint64     `json:"version,omitempty"`
	ID               string     `json:"id"`
	UUID             string     `json:"uuid"`
	Name             string     `json:"name"`
	SampleID         string     `json:"sample_id,omitempty"`
	InternalID       string     `json:"internal_id,omitempty"`
	Pipeline         string     `json:"pipeline,omitempty"`
	PipelineVersion  string     `json:"pipeline_version,omitempty"`
	Template         string     `json:"template,omitempty"`
	Executor         string     `json:"executor,omitempty"`
	Status           TaskStatus `json:"status"`
	Progress         int        `json:"progress"`
	EstimatedMinutes int        `json:"estimated_minutes,omitempty"`
	OrgID            string     `json:"org_id,omitempty"`
	CreatedBy        uint       `json:"created_by,omitempty"`
	Error            string     `json:"error,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
	AttemptID        string     `json:"attempt_id,omitempty"`
}

func NewOverlayTaskSnapshot(task *Task) OverlayTaskSnapshot {
	if task == nil {
		return OverlayTaskSnapshot{Product: GermlineProduct}
	}
	return OverlayTaskSnapshot{
		Product:          GermlineProduct,
		Version:          task.Version,
		ReasonCode:       task.ExecutionReasonCode,
		ID:               task.ID,
		UUID:             task.UUID,
		Name:             task.Name,
		SampleID:         task.SampleID,
		InternalID:       task.InternalID,
		Pipeline:         task.Pipeline,
		PipelineVersion:  task.PipelineVersion,
		Template:         task.Template,
		Executor:         string(task.Executor),
		Status:           task.Status,
		Progress:         task.Progress,
		EstimatedMinutes: task.EstimatedMinutes,
		OrgID:            task.ExternalOrgID,
		CreatedBy:        task.CreatedBy,
		Error:            task.Error,
		CreatedAt:        task.CreatedAt,
		StartedAt:        task.StartedAt,
		FinishedAt:       task.FinishedAt,
		AttemptID:        task.ExecutionAttemptID,
	}
}

func (s OverlayTaskSnapshot) ToOctopus() octoverlay.TaskSnapshot {
	prod := s.Product
	if prod == "" {
		prod = GermlineProduct
	}
	return octoverlay.TaskSnapshot{
		Product:          prod,
		ReasonCode:       s.ReasonCode,
		Version:          s.Version,
		ID:               s.ID,
		UUID:             s.UUID,
		Name:             s.Name,
		SampleID:         s.SampleID,
		InternalID:       s.InternalID,
		Pipeline:         s.Pipeline,
		PipelineVersion:  s.PipelineVersion,
		Template:         s.Template,
		Executor:         s.Executor,
		Status:           string(s.Status),
		Progress:         s.Progress,
		EstimatedMinutes: s.EstimatedMinutes,
		OrgID:            s.OrgID,
		CreatedBy:        s.CreatedBy,
		Error:            s.Error,
		CreatedAt:        s.CreatedAt,
		StartedAt:        s.StartedAt,
		FinishedAt:       s.FinishedAt,
		AttemptID:        s.AttemptID,
	}
}

type OverlayTaskAdmissionRequest struct {
	Product     string              `json:"product,omitempty"`
	Action      string              `json:"action"`
	Actor       OverlayActor        `json:"actor"`
	Task        OverlayTaskSnapshot `json:"task"`
	RequestedAt time.Time           `json:"requested_at"`
}

type OverlayTaskEventRequest struct {
	Product        string              `json:"product,omitempty"`
	EventID        string              `json:"event_id,omitempty"`
	Version        uint64              `json:"version,omitempty"`
	Event          string              `json:"event"`
	Actor          OverlayActor        `json:"actor"`
	Task           OverlayTaskSnapshot `json:"task"`
	PreviousStatus TaskStatus          `json:"previous_status,omitempty"`
	OccurredAt     time.Time           `json:"occurred_at"`
	Message        string              `json:"message,omitempty"`
}

type CVMDispatchRequest struct {
	Product     string              `json:"product,omitempty"`
	Actor       OverlayActor        `json:"actor"`
	Task        OverlayTaskSnapshot `json:"task"`
	AttemptID   string              `json:"attempt_id"`
	Execution   CVMExecutionSpec    `json:"execution"`
	RequestedAt time.Time           `json:"requested_at"`
}

func (r CVMDispatchRequest) ToOctopus() octoverlay.CVMDispatchRequest {
	prod := r.Product
	if prod == "" {
		prod = GermlineProduct
	}
	return octoverlay.CVMDispatchRequest{
		Product:     prod,
		Actor:       r.Actor,
		Task:        r.Task.ToOctopus(),
		AttemptID:   r.AttemptID,
		Execution:   r.Execution,
		RequestedAt: r.RequestedAt,
	}
}

type CVMStateEvent struct {
	Product             string     `json:"product,omitempty"`
	EventID             string     `json:"event_id,omitempty"`
	Version             uint64     `json:"version,omitempty"`
	ExecutionPhase      string     `json:"execution_phase,omitempty"`
	ReasonCode          string     `json:"reason_code,omitempty"`
	BootstrapPhase      string     `json:"bootstrap_phase,omitempty"`
	DiagnosticSummary   string     `json:"diagnostic_summary,omitempty"`
	TaskUUID            string     `json:"task_uuid"`
	AttemptID           string     `json:"attempt_id"`
	InstanceID          string     `json:"instance_id,omitempty"`
	InstanceState       string     `json:"instance_state"`
	TaskStatus          TaskStatus `json:"task_status,omitempty"`
	Message             string     `json:"message,omitempty"`
	StartedAt           *time.Time `json:"started_at,omitempty"`
	FinishedAt          *time.Time `json:"finished_at,omitempty"`
	LastHeartbeatAt     *time.Time `json:"last_heartbeat_at,omitempty"`
	DiagnosticFailureAt *time.Time `json:"diagnostic_failure_at,omitempty"`
	DiagnosticHoldUntil *time.Time `json:"diagnostic_hold_until,omitempty"`
	RetryAt             *time.Time `json:"retry_at,omitempty"`
	RetryDeadlineAt     *time.Time `json:"retry_deadline_at,omitempty"`
	RetryCount          int        `json:"retry_count,omitempty"`
	OccurredAt          time.Time  `json:"occurred_at"`
}
