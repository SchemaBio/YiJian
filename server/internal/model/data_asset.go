package model

import (
	"time"

	"github.com/SchemaBio/Octopus/pkg/coremodel"
)

type DataAssetSource = coremodel.DataAssetSource

const (
	DataAssetSourceUpload      = coremodel.DataAssetSourceUpload
	DataAssetSourceScanner     = coremodel.DataAssetSourceScanner
	DataAssetSourceLocalImport = coremodel.DataAssetSourceLocalImport
)

// DataAsset is aliased to Octopus pkg/coremodel (single authoritative schema).
type DataAsset = coremodel.DataAsset

type DataAssetResponse struct {
	ValidationStatus string          `json:"validation_status,omitempty"`
	ValidationCode   string          `json:"validation_code,omitempty"`
	ValidatedAt      *time.Time      `json:"validated_at,omitempty"`
	ID               string          `json:"id"`
	FileName         string          `json:"file_name"`
	InternalID       string          `json:"internal_id,omitempty"`
	FileSize         int64           `json:"file_size"`
	ReadType         ReadType        `json:"read_type"`
	ReferenceGenome  string          `json:"reference_genome,omitempty"`
	Provider         UploadProvider  `json:"provider"`
	Status           FileStatus      `json:"status"`
	Source           DataAssetSource `json:"source"`
	ExpiresAt        *string         `json:"expires_at,omitempty"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
}

type DataAssetUpdateRequest struct {
	InternalID string `json:"internal_id" binding:"omitempty,max=100"`
}

type DataAssetListQuery struct {
	AvailableOnly   bool       `form:"available_only"`
	Page            int        `form:"page" binding:"omitempty,min=1"`
	PageSize        int        `form:"page_size" binding:"omitempty,min=1,max=100"`
	Search          string     `form:"search"`
	Status          FileStatus `form:"status"`
	ReadType        ReadType   `form:"read_type"`
	ReferenceGenome string     `form:"reference_genome"`
	CreatedBy       uint       `json:"-" form:"-"`
	OrgID           string     `json:"-" form:"-"`
	IncludeAll      bool       `json:"-" form:"-"`
	SharedInstance  bool       `json:"-" form:"-"`
}

type DataCenterConfigResponse struct {
	LocalImportDirectory string         `json:"local_import_directory,omitempty"`
	Provider             UploadProvider `json:"provider"`
	RetentionDays        int            `json:"retention_days"`
	Temporary            bool           `json:"temporary"`
	DownloadAllowed      bool           `json:"download_allowed"`
	MaxFileSizeBytes     int64          `json:"max_file_size_bytes"`
}

func DataAssetToResponse(asset *DataAsset) DataAssetResponse {
	response := DataAssetResponse{
		ValidationStatus: asset.ValidationStatus, ValidationCode: asset.ValidationCode, ValidatedAt: asset.ValidatedAt,
		ID: asset.UUID, FileName: asset.FileName, InternalID: asset.InternalID, FileSize: asset.FileSize,
		ReadType: asset.ReadType, Provider: asset.Provider, Status: asset.Status,
		ReferenceGenome: asset.ReferenceGenome,
		Source:          asset.Source, CreatedAt: asset.CreatedAt.Format(time.RFC3339),
		UpdatedAt: asset.UpdatedAt.Format(time.RFC3339),
	}
	if asset.ExpiresAt != nil {
		value := asset.ExpiresAt.Format(time.RFC3339)
		response.ExpiresAt = &value
	}
	return response
}



// Each request registers one FASTQ pair for background validation, or a VCF.
type LocalDataImportRequest struct {
	InternalID string `json:"internal_id" binding:"required,max=100"`
	VCFPath    string `json:"vcf_path" binding:"omitempty,max=1000"`
	Read1Path  string `json:"read1_path" binding:"omitempty,max=1000"`
	Read2Path  string `json:"read2_path" binding:"omitempty,max=1000"`
}
