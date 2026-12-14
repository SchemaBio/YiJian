package model

import (
	"time"

	"github.com/SchemaBio/Octopus/pkg/coremodel"
)

// ProjectStatus and Project are aliased to Octopus pkg/coremodel.
type ProjectStatus = coremodel.ProjectStatus

const (
	ProjectStatusActive    = coremodel.ProjectStatusActive    // 进行中
	ProjectStatusCompleted = coremodel.ProjectStatusCompleted // 已完成
	ProjectStatusArchived  = coremodel.ProjectStatusArchived  // 已归档
	ProjectStatusCancelled = coremodel.ProjectStatusCancelled // 已取消
)

// Project represents a batch/project containing multiple samples
type Project = coremodel.Project

// ProjectCreateRequest is the request body for creating a project
type ProjectCreateRequest struct {
	ProjectCode string `json:"project_code" binding:"required"`
	ProjectName string `json:"project_name" binding:"required"`
	Description string `json:"description"`
	Panel       string `json:"panel"` // Analysis panel type
}

// ProjectUpdateRequest is the request body for updating a project
type ProjectUpdateRequest struct {
	ProjectName string        `json:"project_name"`
	Description string        `json:"description"`
	Panel       string        `json:"panel"`
	Status      ProjectStatus `json:"status"`
}

// ProjectListQuery is the query parameters for listing projects
type ProjectListQuery struct {
	Status         ProjectStatus `form:"status"`
	Panel          string        `form:"panel"`
	Page           int           `form:"page" binding:"omitempty,min=1"`
	PageSize       int           `form:"page_size" binding:"omitempty,min=1,max=100"`
	CreatedBy      uint          `json:"-" form:"-"`
	IncludeAll     bool          `json:"-" form:"-"`
	SharedInstance bool          `json:"-" form:"-"`
}

// ProjectResponse is the response for a single project
type ProjectResponse struct {
	ID          uint          `json:"id"`
	ProjectCode string        `json:"project_code"`
	ProjectName string        `json:"project_name"`
	Description string        `json:"description"`
	Panel       string        `json:"panel"`
	Status      ProjectStatus `json:"status"`
	CreatedBy   uint          `json:"created_by"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

// ProjectListResponse is the response for listing projects
type ProjectListResponse struct {
	Total int64             `json:"total"`
	Items []ProjectResponse `json:"items"`
}

// ProjectSummaryResponse is the response for project summary
type ProjectSummaryResponse struct {
	Project           ProjectResponse `json:"project"`
	TotalSamples      int             `json:"total_samples"`
	CompletedSamples  int             `json:"completed_samples"`
	ProcessingSamples int             `json:"processing_samples"`
	PendingSamples    int             `json:"pending_samples"`
	FailedSamples     int             `json:"failed_samples"`
	TotalTasks        int             `json:"total_tasks"`
	CompletedTasks    int             `json:"completed_tasks"`
	RunningTasks      int             `json:"running_tasks"`
	FailedTasks       int             `json:"failed_tasks"`
}


