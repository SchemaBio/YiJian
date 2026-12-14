package model

import (
	"time"

	"github.com/SchemaBio/Octopus/pkg/coremodel"
)

type (
	UploadFileType  = coremodel.UploadFileType
	UploadProvider  = coremodel.UploadProvider
	UploadJobStatus = coremodel.UploadJobStatus
	ReadType        = coremodel.ReadType
	FileStatus      = coremodel.FileStatus
)

const (
	UploadFileTypeVCF         = coremodel.UploadFileTypeVCF
	UploadFileTypeFastqPaired = coremodel.UploadFileTypeFastqPaired
	UploadFileTypeFastqSingle = coremodel.UploadFileTypeFastqSingle
	UploadFileTypeBed         = coremodel.UploadFileTypeBed
	UploadFileTypeOther       = coremodel.UploadFileTypeOther
)

const (
	UploadProviderLocal = coremodel.UploadProviderLocal
	UploadProviderS3    = coremodel.UploadProviderS3
)

const (
	UploadJobStatusPending   = coremodel.UploadJobStatusPending
	UploadJobStatusUploading = coremodel.UploadJobStatusUploading
	UploadJobStatusCompleted = coremodel.UploadJobStatusCompleted
	UploadJobStatusFailed    = coremodel.UploadJobStatusFailed
	UploadJobStatusDeleting  = coremodel.UploadJobStatusDeleting
	UploadJobStatusDeleted   = coremodel.UploadJobStatusDeleted
)

const (
	DataUploadPolicyVersion = coremodel.DataUploadPolicyVersion
	BEDUploadPolicyVersion  = coremodel.BEDUploadPolicyVersion
	SaaSMaxUploadFileBytes  = coremodel.SaaSMaxUploadFileBytes
)

const (
	ReadTypeVCF    = coremodel.ReadTypeVCF
	ReadTypeRead1  = coremodel.ReadTypeRead1
	ReadTypeRead2  = coremodel.ReadTypeRead2
	ReadTypeSingle = coremodel.ReadTypeSingle
	ReadTypeBed    = coremodel.ReadTypeBed
)

const (
	FileStatusPending   = coremodel.FileStatusPending
	FileStatusUploading = coremodel.FileStatusUploading
	FileStatusCompleted = coremodel.FileStatusCompleted
	FileStatusFailed    = coremodel.FileStatusFailed
	FileStatusMissing   = coremodel.FileStatusMissing
	FileStatusDeleting  = coremodel.FileStatusDeleting
	FileStatusDeleted   = coremodel.FileStatusDeleted
)

// UploadJob and UploadFile are aliased directly to Octopus pkg/coremodel.
type (
	UploadJob  = coremodel.UploadJob
	UploadFile = coremodel.UploadFile
)

type UploadJobCreateRequest struct {
	SampleID                 string                 `json:"sample_id"`
	InternalID               string                 `json:"internal_id" binding:"omitempty,max=100"`
	Name                     string                 `json:"name" binding:"required"`
	FileType                 UploadFileType         `json:"file_type" binding:"required"`
	ReferenceGenome          string                 `json:"reference_genome"`
	Provider                 UploadProvider         `json:"provider"`
	UploadPolicyAcknowledged bool                   `json:"upload_policy_acknowledged"`
	Files                    []UploadFileCreateItem `json:"files" binding:"required,min=1,dive"`
	StorageQuotaBytes        int64                  `json:"-"`
}

type UploadFileCreateItem struct {
	FileName string   `json:"file_name" binding:"required"`
	ReadType ReadType `json:"read_type" binding:"required"`
	FileSize int64    `json:"file_size"`
}

type UploadJobResponse struct {
	ID                         string               `json:"id"`
	UserID                     uint                 `json:"user_id"`
	SampleID                   string               `json:"sample_id,omitempty"`
	InternalID                 string               `json:"internal_id,omitempty"`
	Name                       string               `json:"name"`
	FileType                   UploadFileType       `json:"file_type"`
	ReferenceGenome            string               `json:"reference_genome,omitempty"`
	Provider                   UploadProvider       `json:"provider"`
	Status                     UploadJobStatus      `json:"status"`
	UploadPolicyVersion        string               `json:"upload_policy_version,omitempty"`
	UploadPolicyAcknowledgedAt *time.Time           `json:"upload_policy_acknowledged_at,omitempty"`
	Files                      []UploadFileResponse `json:"files,omitempty"`
	CreatedAt                  string               `json:"created_at"`
	UpdatedAt                  string               `json:"updated_at"`
}

type UploadFileResponse struct {
	ID           string     `json:"id"`
	JobID        string     `json:"job_id"`
	FileName     string     `json:"file_name"`
	StorageKey   string     `json:"-"` // server-local path/storage key must never be serialized to browsers
	FileSize     int64      `json:"file_size"`
	ReadType     ReadType   `json:"read_type"`
	Status       FileStatus `json:"status"`
	PresignedURL string     `json:"presigned_url,omitempty"`
	CreatedAt    string     `json:"created_at"`
}

type UploadJobListQuery struct {
	Page     int             `form:"page" binding:"omitempty,min=1"`
	PageSize int             `form:"page_size" binding:"omitempty,min=1,max=100"`
	Status   UploadJobStatus `form:"status"`
	FileType UploadFileType  `form:"file_type"`
}

type UploadJobListResponse struct {
	Total int64               `json:"total"`
	Items []UploadJobResponse `json:"items"`
}

type UploadFileCompleteRequest struct {
	FileSize int64 `json:"file_size"`
}

const (
	MultipartThresholdBytes = coremodel.MultipartThresholdBytes
	MultipartPartSizeBytes  = coremodel.MultipartPartSizeBytes
)

// UploadMultipartSession and UploadMultipartPart are aliased to Octopus pkg/coremodel.
type (
	UploadMultipartSession = coremodel.UploadMultipartSession
	UploadMultipartPart    = coremodel.UploadMultipartPart
)

type MultipartInitResponse struct {
	SessionID      string `json:"session_id"`
	FileID         string `json:"file_id"`
	PartSize       int64  `json:"part_size"`
	TotalParts     int    `json:"total_parts"`
	CompletedParts []int  `json:"completed_parts"`
}

type MultipartPresignRequest struct {
	PartNumbers []int `json:"part_numbers" binding:"required,min=1,max=100"`
}

type MultipartPresignItem struct {
	PartNumber int    `json:"part_number"`
	URL        string `json:"url"`
}

type MultipartPresignResponse struct {
	SessionID string                 `json:"session_id"`
	Parts     []MultipartPresignItem `json:"parts"`
}

type MultipartPartRequest struct {
	PartNumber int    `json:"part_number" binding:"required,min=1"`
	ETag       string `json:"etag" binding:"required"`
	Size       int64  `json:"size" binding:"required,min=1"`
}

func UploadJobToResponse(job *UploadJob, files []UploadFileResponse) UploadJobResponse {
	return UploadJobResponse{
		ID:                         job.UUID,
		UserID:                     job.UserID,
		SampleID:                   job.SampleID,
		InternalID:                 job.InternalID,
		Name:                       job.Name,
		FileType:                   job.FileType,
		ReferenceGenome:            job.ReferenceGenome,
		Provider:                   job.Provider,
		Status:                     job.Status,
		UploadPolicyVersion:        job.UploadPolicyVersion,
		UploadPolicyAcknowledgedAt: job.UploadPolicyAcknowledgedAt,
		Files:                      files,
		CreatedAt:                  job.CreatedAt.Format(time.RFC3339),
		UpdatedAt:                  job.UpdatedAt.Format(time.RFC3339),
	}
}

func UploadFileToResponse(file *UploadFile) UploadFileResponse {
	return UploadFileResponse{
		ID:        file.UUID,
		JobID:     file.JobUUID,
		FileName:  file.FileName,
		FileSize:  file.FileSize,
		ReadType:  file.ReadType,
		Status:    file.Status,
		CreatedAt: file.CreatedAt.Format(time.RFC3339),
	}
}

// UploadFileListQuery is the query parameters for the file-level audit list
// endpoint (GET /upload/files). OrgID is an explicit admin cross-org filter;
// the internal scope fields (UserID/ExternalOrgID/IncludeAll) are set by the
// handler from the caller identity, mirroring TaskListQuery scoping.
type UploadFileListQuery struct {
	Page     int        `form:"page" binding:"omitempty,min=1"`
	PageSize int        `form:"page_size" binding:"omitempty,min=1,max=100"`
	Status   FileStatus `form:"status"`
	Search   string     `form:"search"` // matches file_name ILIKE
	OrgID    string     `form:"org_id"` // admin cross-org filter
	// internal scope (set by handler, not bound from query):
	UserID         uint   `json:"-" form:"-"`
	ExternalOrgID  string `json:"-" form:"-"`
	IncludeAll     bool   `json:"-" form:"-"`
	SharedInstance bool   `json:"-" form:"-"`
}

// UploadFileAuditResponse mirrors UploadFileResponse but exposes audit fields
// Cuttlefish needs (storage_path, org_id, updated_at). It is for admin/audit
// consumers only and never reaches browsers via UploadFileResponse.
type UploadFileAuditResponse struct {
	ID                         string     `json:"id"`
	DataAssetID                string     `json:"data_asset_id,omitempty"`
	JobID                      string     `json:"job_id"`
	FileName                   string     `json:"file_name"`
	StoragePath                string     `json:"storage_path"`
	FileSize                   int64      `json:"file_size"`
	ReadType                   ReadType   `json:"read_type"`
	Status                     FileStatus `json:"status"`
	OrgID                      string     `json:"org_id,omitempty"`
	UploadPolicyVersion        string     `json:"upload_policy_version,omitempty"`
	UploadPolicyAcknowledgedAt *time.Time `json:"upload_policy_acknowledged_at,omitempty"`
	CreatedAt                  string     `json:"created_at"`
	UpdatedAt                  string     `json:"updated_at"`
}

// UploadFileListResponse is the list envelope for the file-level audit endpoint.
type UploadFileListResponse struct {
	Total int64                     `json:"total"`
	Items []UploadFileAuditResponse `json:"items"`
}

type UploadCapacityStats struct {
	Total         int64 `json:"total"`
	TotalBytes    int64 `json:"total_bytes"`
	ReservedBytes int64 `json:"reserved_bytes"`
	StalePending  int64 `json:"stale_pending"`
}


