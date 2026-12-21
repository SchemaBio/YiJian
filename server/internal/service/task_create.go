package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/workflow"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (s *TaskService) estimateTaskMinutes(sampleID uint, uploadJob *model.UploadJob) int {
	if sampleID != 0 {
		var link model.SampleDataLink
		if err := s.getDB().Where("sample_id = ?", sampleID).First(&link).Error; err == nil {
			read1, read1Err := s.assetRepo.FindByID(link.Read1AssetID)
			read2, read2Err := s.assetRepo.FindByID(link.Read2AssetID)
			if read1Err == nil && read2Err == nil &&
				read1.Status == model.FileStatusCompleted && read2.Status == model.FileStatusCompleted &&
				read1.FileSize > 0 && read2.FileSize > 0 {
				return estimateTaskMinutesFromBytes(read1.FileSize + read2.FileSize)
			}
		}
	}

	if uploadJob != nil && uploadJob.Status == model.UploadJobStatusCompleted {
		files, err := s.uploadFileRepo.FindByJobID(uploadJob.ID)
		if err == nil {
			var read1Bytes, read2Bytes int64
			for i := range files {
				if files[i].Status != model.FileStatusCompleted || files[i].FileSize <= 0 {
					continue
				}
				switch files[i].ReadType {
				case model.ReadTypeRead1:
					read1Bytes = files[i].FileSize
				case model.ReadTypeRead2:
					read2Bytes = files[i].FileSize
				}
			}
			if read1Bytes > 0 && read2Bytes > 0 {
				return estimateTaskMinutesFromBytes(read1Bytes + read2Bytes)
			}
		}
	}

	return defaultTaskEstimatedMinutes
}

// EstimateTask returns the same authoritative runtime estimate that CreateTask
// persists and later sends to Squid for credit pre-deduction.
func (s *TaskService) EstimateTask(req *model.TaskEstimateRequest, actor model.OverlayActor) (*model.TaskEstimateResponse, error) {
	createReq := model.TaskCreateRequest{
		SampleID:   strings.TrimSpace(req.SampleID),
		PedigreeID: strings.TrimSpace(req.PedigreeID),
		PipelineID: strings.TrimSpace(req.PipelineID),
		VCFAssetID: req.VCFAssetID, VCFSampleName: req.VCFSampleName,
		Inputs: make(map[string]interface{}),
	}
	if _, err := s.resolveAnalysisPipeline(&createReq, actor); err != nil {
		return nil, err
	}

	var sample *model.Sample
	var err error
	if createReq.Template == "trio" {
		sample, _, err = s.prepareSampleTrio(createReq.SampleID, createReq.PedigreeID, "estimate", actor, createReq.Inputs)
	} else {
		if createReq.SampleID == "" {
			return nil, fmt.Errorf("sampleId is required for single-sample analysis")
		}
		sample, err = s.sampleRepo.FindScopedByUUID(createReq.SampleID, actor)
	}
	if err != nil || sample == nil {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("analysis input data is not available")
	}

	if createReq.Template == "vcf2anno" {
		if _, err := s.resolveVCFAsset(&createReq, actor); err != nil {
			return nil, err
		}
		return &model.TaskEstimateResponse{EstimatedMinutes: vcfAnnotationEstimatedMinutes}, nil
	}
	if createReq.Template == "trio" {
		return &model.TaskEstimateResponse{EstimatedMinutes: trioEstimatedMinutes(createReq.Inputs)}, nil
	}
	return &model.TaskEstimateResponse{EstimatedMinutes: s.estimateTaskMinutes(sample.ID, nil)}, nil
}

func (s *TaskService) resolveAnalysisPipeline(req *model.TaskCreateRequest, actor model.OverlayActor) (*model.Pipeline, error) {
	req.PipelineID = model.CanonicalBuiltinPipelineID(req.PipelineID)
	setGenome := func(genome string) {
		if req.Inputs == nil {
			req.Inputs = make(map[string]interface{})
		}
		req.Inputs["reference_genome"] = genome
	}
	switch req.PipelineID {
	case model.BuiltinPipelineVCFHG19ID, model.BuiltinPipelineVCFHG38ID:
		genome := "hg19"
		if req.PipelineID == model.BuiltinPipelineVCFHG38ID {
			genome = "hg38"
		}
		req.PipelineName, req.PipelineVersion, req.Template = "VCF SNP/InDel 注释_"+genome, "builtin-v1", "vcf2anno"
		setGenome(genome)
		return nil, nil
	case model.BuiltinPipelineWESSingleID:
		req.PipelineName, req.PipelineVersion, req.Template = "WES单样本分析_hg19", "builtin-v1", "single"
		setGenome("hg19")
		return nil, nil
	case model.BuiltinPipelineWESFamilyID:
		req.PipelineName, req.PipelineVersion, req.Template = "WES家系分析_hg19", "builtin-v1", "trio"
		setGenome("hg19")
		return nil, nil
	case model.BuiltinPipelineWESSingleHG38ID:
		req.PipelineName, req.PipelineVersion, req.Template = "WES单样本分析_hg38", "builtin-v1", "single"
		setGenome("hg38")
		return nil, nil
	case model.BuiltinPipelineWESFamilyHG38ID:
		req.PipelineName, req.PipelineVersion, req.Template = "WES家系分析_hg38", "builtin-v1", "trio"
		setGenome("hg38")
		return nil, nil
	case "":
		return nil, fmt.Errorf("pipelineId is required")
	}

	pipeline, err := s.pipelineRepo.FindScopedByUUID(req.PipelineID, actor)
	if err != nil || pipeline.Status != model.PipelineStatusActive || !isAllowedPipelineBase(pipeline.BaseType) {
		return nil, fmt.Errorf("pipeline not found: %s", req.PipelineID)
	}
	if err := requireAnalysisAvailable(model.PipelineTemplate(pipeline.BaseType)); err != nil {
		return nil, err
	}
	req.PipelineName = pipeline.Name
	req.PipelineVersion = pipeline.Version
	req.Template = model.PipelineTemplate(pipeline.BaseType)
	return pipeline, nil
}

// CreateTask creates a new task. It resolves data file paths from the linked Sample,
// UploadJob, and Pipeline configuration, injecting them into WDL inputs.
// If the upload job is not yet completed, the task enters waiting_for_data status.
func (s *TaskService) CreateTask(ctx context.Context, req *model.TaskCreateRequest, actor model.OverlayActor) (*model.Task, error) {
	executor := model.ExecutorType(s.cfg.Task.DefaultExecutor)
	switch executor {
	case model.ExecutorLocal, model.ExecutorSlurm, model.ExecutorLSF, model.ExecutorCVM:
	default:
		executor = model.ExecutorLocal
	}
	var selectedPipeline *model.Pipeline
	var err error
	// InputAssets is server-only and is used by the CNV baseline workflow. All
	// browser-created analysis tasks must resolve one allowed pipeline ID here.
	if len(req.InputAssets) == 0 {
		selectedPipeline, err = s.resolveAnalysisPipeline(req, actor)
		if err != nil {
			return nil, err
		}
	}
	if err := validateTemplateName(req.Template); err != nil {
		return nil, err
	}
	if err := requireAnalysisAvailable(req.Template); err != nil {
		return nil, err
	}
	// CVM tasks execute the WDL bundle baked into the selected image. The
	// Octopus container only needs the embedded catalog to build inputs, so it
	// must not require a local TEMPLATE_DIR mount in SaaS mode. Local
	// executors still validate their filesystem-backed workflow bundle here.
	if executor != model.ExecutorCVM {
		templatePath := filepath.Join(s.cfg.Task.TemplateDir, req.Template+".wdl")
		if err := ensurePathInsideBase(s.cfg.Task.TemplateDir, templatePath); err != nil {
			return nil, err
		}
		if _, err := os.Stat(templatePath); err != nil {
			return nil, fmt.Errorf("template not found: %s", req.Template)
		}
	}

	workflowUUID := uuid.New().String()
	taskID := workflowUUID[:8]

	inputs := req.Inputs
	if inputs == nil {
		inputs = make(map[string]interface{})
	}
	if req.Template == "baseline_fix" {
		inputs["CNVBaselineFix.prefix"] = taskOutputPrefix(workflowUUID)
	}
	if err := validateActorTaskFileInputs(s.cfg, actor, inputs); err != nil {
		return nil, err
	}

	directAssets := make([]model.TaskDataAsset, 0, len(req.InputAssets))
	if req.Template == "vcf2anno" {
		if selectedPipeline != nil {
			inputs["reference_genome"] = selectedPipeline.ReferenceGenome
		}
		asset, err := s.resolveVCFAsset(req, actor)
		if err != nil {
			return nil, err
		}
		inputs = map[string]interface{}{"reference_genome": inputs["reference_genome"], "VCF2Anno.vcf": asset.StorageKey}
		if req.VCFSampleName != "" {
			inputs["VCF2Anno.sample_name"] = req.VCFSampleName
		}
		directAssets = append(directAssets, model.TaskDataAsset{AssetID: asset.ID, InputRole: model.TaskAssetRoleVCF})
	}
	read1Inputs := make([]string, 0)
	read2Inputs := make([]string, 0)
	for _, inputAsset := range req.InputAssets {
		asset, err := s.assetRepo.FindByID(inputAsset.AssetID)
		if err != nil || asset.Status != model.FileStatusCompleted || !taskDataAssetUseAllowed(asset, actor) {
			return nil, fmt.Errorf("data asset not found")
		}
		directAssets = append(directAssets, model.TaskDataAsset{AssetID: asset.ID, InputRole: inputAsset.InputRole, InputIndex: inputAsset.Index})
		switch inputAsset.InputRole {
		case model.TaskAssetRoleCNVRead1:
			read1Inputs = setIndexedInput(read1Inputs, inputAsset.Index, asset.StorageKey)
		case model.TaskAssetRoleCNVRead2:
			read2Inputs = setIndexedInput(read2Inputs, inputAsset.Index, asset.StorageKey)
		case model.TaskAssetRoleCNVBED:
			inputs["CNVBaselineFix.bed"] = asset.StorageKey
		default:
			return nil, fmt.Errorf("unsupported task data asset role: %s", inputAsset.InputRole)
		}
	}
	if len(read1Inputs) > 0 {
		inputs["CNVBaselineFix.read_1"] = read1Inputs
	}
	if len(read2Inputs) > 0 {
		inputs["CNVBaselineFix.read_2"] = read2Inputs
	}

	var sampleIDRef uint
	sampleDataReady := false
	var uploadJob *model.UploadJob
	needsStaging := false

	if req.Template == "trio" {
		proband, trioAssets, err := s.prepareSampleTrio(req.SampleID, req.PedigreeID, workflowUUID, actor, inputs)
		if err != nil {
			return nil, err
		}
		req.SampleID, req.InternalID = proband.UUID, proband.InternalID
		sampleIDRef, sampleDataReady = proband.ID, len(trioAssets) == 6
		directAssets = append(directAssets, trioAssets...)
	} else if req.SampleID != "" {
		sample, err := s.sampleRepo.FindScopedByUUID(req.SampleID, actor)
		if err != nil {
			return nil, fmt.Errorf("sample not found: %s", req.SampleID)
		}
		sampleIDRef = sample.ID

		if req.Template == "vcf2anno" {
			sampleDataReady = true
			req.InternalID = sample.InternalID
		}
		if matchedPair := sample.GetMatchedPair(); req.Template != "vcf2anno" && matchedPairComplete(matchedPair) {
			sampleDataReady = true
			if _, exists := inputs["fastq_r1"]; !exists && matchedPair.R1Path != "" {
				if filepath.IsAbs(matchedPair.R1Path) {
					if err := validateActorFileReference(s.cfg, actor, "sample r1_path", matchedPair.R1Path); err != nil {
						return nil, err
					}
				} else if executor != model.ExecutorCVM {
					needsStaging = true
				}
				inputs["fastq_r1"] = matchedPair.R1Path
			}
			if _, exists := inputs["fastq_r2"]; !exists && matchedPair.R2Path != "" {
				if filepath.IsAbs(matchedPair.R2Path) {
					if err := validateActorFileReference(s.cfg, actor, "sample r2_path", matchedPair.R2Path); err != nil {
						return nil, err
					}
				} else if executor != model.ExecutorCVM {
					needsStaging = true
				}
				inputs["fastq_r2"] = matchedPair.R2Path
			}
		}
	}
	if req.Template != "trio" && req.SampleID == "" && len(req.InputAssets) == 0 {
		return nil, fmt.Errorf("sampleId is required for single-sample analysis")
	}

	if selectedPipeline != nil {
		if selectedPipeline.BEDAssetID != nil {
			bed, err := s.assetRepo.FindByID(*selectedPipeline.BEDAssetID)
			if err != nil || !bedUsable(bed) || !taskDataAssetUseAllowed(bed, actor) {
				return nil, fmt.Errorf("pipeline BED data asset is not available")
			}
			if _, exists := inputs["bed_file"]; !exists {
				inputs["bed_file"] = bed.StorageKey
			}
			directAssets = append(directAssets, model.TaskDataAsset{AssetID: bed.ID, InputRole: model.TaskAssetRoleAnalysisBED, InputIndex: 0})
		}
		if selectedPipeline.ReferenceGenome != "" {
			if _, exists := inputs["reference_genome"]; !exists {
				inputs["reference_genome"] = selectedPipeline.ReferenceGenome
			}
		}
		if selectedPipeline.CNVBaselineID != nil {
			baseline, err := s.baselineRepo.FindByID(*selectedPipeline.CNVBaselineID)
			if err != nil || strings.TrimSpace(baseline.OutputPath) == "" {
				return nil, fmt.Errorf("pipeline CNV baseline is not available")
			}
			if _, exists := inputs["cnv_baseline"]; !exists {
				inputs["cnv_baseline"] = baseline.OutputPath
			}
		}
	}

	if req.Template == "vcf2anno" && req.UploadJobID != "" {
		return nil, fmt.Errorf("VCF tasks must select a VCF data asset")
	}
	if req.UploadJobID != "" {
		var err error
		uploadJob, err = s.uploadJobRepo.FindByUUID(req.UploadJobID)
		if err != nil {
			return nil, fmt.Errorf("upload job not found: %s", req.UploadJobID)
		}
		if !uploadJobUseAllowed(uploadJob, actor) {
			return nil, fmt.Errorf("upload job not found: %s", req.UploadJobID)
		}
		files, _ := s.uploadFileRepo.FindByJobID(uploadJob.ID)
		if uploadJob.Provider == model.UploadProviderS3 && executor != model.ExecutorCVM {
			needsStaging = true
		}
		for _, f := range files {
			switch f.ReadType {
			case model.ReadTypeRead1:
				if _, exists := inputs["fastq_r1"]; !exists {
					inputs["fastq_r1"] = f.StorageKey
				}
			case model.ReadTypeRead2:
				if _, exists := inputs["fastq_r2"]; !exists {
					inputs["fastq_r2"] = f.StorageKey
				}
			case model.ReadTypeSingle:
				if _, exists := inputs["fastq_r1"]; !exists {
					inputs["fastq_r1"] = f.StorageKey
				}
			case model.ReadTypeBed:
				if _, exists := inputs["bed_file"]; !exists {
					inputs["bed_file"] = f.StorageKey
				}
			}
		}
	}

	if req.Template == "single" || req.Template == "trio" || req.Template == "vcf2anno" {
		inputs, err = buildCVMWDLInputs(req.Template, fmt.Sprint(inputs["reference_genome"]), inputs)
		if err != nil {
			return nil, err
		}
		prefix := "SingleWES"
		if req.Template == "vcf2anno" {
			prefix = "VCF2Anno"
		}
		if req.Template == "trio" {
			prefix = "TrioWES"
		}
		inputs[prefix+".prefix"] = taskOutputPrefix(workflowUUID)
		thresholds, configErr := NewWorkflowConfigService().Get(req.Template, fmt.Sprint(inputs["reference_genome"]))
		if configErr != nil {
			return nil, configErr
		}
		applyWorkflowThresholds(inputs, thresholds)
		if req.Template == "trio" {
			inputs["TrioWES.ped"] = filepath.Join(s.cfg.Task.OutputDir, workflowUUID, taskOutputPrefix(workflowUUID)+".ped")
		}
	} else if req.Template == "baseline_fix" {
		inputs, err = buildCVMWDLInputs(req.Template, fmt.Sprint(inputs["reference_genome"]), inputs)
		if err != nil {
			return nil, err
		}
		inputs["CNVBaselineFix.prefix"] = taskOutputPrefix(workflowUUID)
	}
	if executor == model.ExecutorCVM {
		if _, err := cvmAnalysisBEDInput(req.Template, inputs); err != nil {
			return nil, err
		}
	} else {
		genome, _ := inputs["reference_genome"].(string)
		workflow.UseLocalReferenceDir(inputs, req.Template, genome, s.cfg.Task.ReferenceDir)
		workflow.UseLocalRuntimeConfig(inputs, req.Template, s.cfg.Task.TemplateDir, string(executor), os.Getenv("WORKFLOW_RUNTIME_CONFIG"), runtime.NumCPU())
	}
	inputJSON, err := json.Marshal(inputs)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal inputs: %w", err)
	}
	inputJSONStr := string(inputJSON)

	outputDir := filepath.Join(s.cfg.Task.OutputDir, workflowUUID)
	if err := ensurePathInsideBase(s.cfg.Task.OutputDir, outputDir); err != nil {
		return nil, err
	}

	configFile := ""
	if executor != model.ExecutorCVM {
		configFile = s.getConfigFile(executor, "")
	}

	taskStatus := model.TaskStatusQueued
	if (req.SampleID != "" && !sampleDataReady) || needsStaging || (uploadJob != nil && uploadJob.Status != model.UploadJobStatusCompleted) {
		taskStatus = model.TaskStatusWaitingData
	}

	now := time.Now()
	task := &model.Task{
		ID:                 taskID,
		UUID:               workflowUUID,
		Name:               req.PipelineName,
		SampleID:           req.SampleID,
		PedigreeID:         req.PedigreeID,
		InternalID:         req.InternalID,
		UploadJobID:        req.UploadJobID,
		Pipeline:           req.PipelineName,
		PipelineVersion:    req.PipelineVersion,
		Template:           req.Template,
		Executor:           executor,
		InputJSON:          inputJSONStr,
		ConfigFile:         configFile,
		OutputDir:          outputDir,
		Status:             taskStatus,
		Progress:           0,
		SampleIDRef:        sampleIDRef,
		Remark:             req.Remark,
		CreatedBy:          actor.UserID,
		ResultImportStatus: model.ResultImportStatusPending,
		ExternalOrgID:      actor.OrgID,
		TenantID:           model.TenantIDForIdentity(actor.OrgID, actor.UserID),
		EstimatedMinutes:   s.estimateTaskMinutes(sampleIDRef, uploadJob),
		CreatedAt:          now,
		ExpiresAt:          researchDeadline(s.cfg, now),
		UpdatedAt:          now,
	}

	if req.Template == "trio" {
		task.EstimatedMinutes = trioEstimatedMinutes(inputs)
	}
	if req.Template == "vcf2anno" {
		task.EstimatedMinutes = vcfAnnotationEstimatedMinutes
	}
	if err := s.admitTask(ctx, model.OverlayAdmissionActionCreate, actor, task); err != nil {
		return nil, err
	}

	task.PipelineSnapshotJSON = makePipelineSnapshot(selectedPipeline, req)
	for i := range directAssets {
		directAssets[i].TaskUUID = task.UUID
	}
	if err := s.getDB().Transaction(func(tx *gorm.DB) error {
		if e := lockTaskAssets(tx, directAssets); e != nil {
			return e
		}
		if e := freezeTaskResourceIdentities(tx, task, directAssets); e != nil {
			return e
		}
		if e := tx.Create(task).Error; e != nil {
			return e
		}
		if len(directAssets) > 0 {
			return tx.Create(&directAssets).Error
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("failed to save task resources: %w", err)
	}

	s.emitTaskEvent(model.OverlayTaskEventCreated, actor, task, "", "")
	if task.Status == model.TaskStatusQueued && !req.DeferStart {
		if started, startErr := s.StartTask(ctx, task.UUID, actor); startErr == nil {
			return started, nil
		} else if refreshed, findErr := s.repo.FindByUUID(task.UUID); findErr == nil && refreshed != nil {
			// The task is already persisted. Return its latest state (failed for
			// deterministic launch errors, or DISPATCHING when the cloud outcome
			// is unknown) instead of leaving the caller with a misleading queued
			// task and a generic 500 response.
			if refreshed.Status == model.TaskStatusQueued {
				refreshed.Status = model.TaskStatusFailed
				refreshed.Error = strings.TrimSpace(startErr.Error())
				now := time.Now()
				refreshed.FinishedAt = &now
				refreshed.UpdatedAt = now
				_ = s.repo.Update(refreshed)
				s.emitTaskEvent(model.OverlayTaskEventStartFailed, actor, refreshed, model.TaskStatusQueued, startErr.Error())
			}
			return refreshed, nil
		}
	}

	return task, nil
}

func (s *TaskService) DiscardDraftTask(task *model.Task) {
	if task == nil {
		return
	}
	_ = s.getDB().Where("task_uuid = ?", task.UUID).Delete(&model.TaskDataAsset{}).Error
	_ = s.repo.DeleteByID(task.ID)
}

