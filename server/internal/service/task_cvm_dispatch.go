package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	octtask "github.com/SchemaBio/Octopus/pkg/taskengine"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/workflow"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// localMiniWDLInputs returns the JSON miniwdl can accept. Uploaded reads,
// BED files, and CNV baselines stay on their storage keys in the task record
// and are copied onto the workflow inputs here.
func localMiniWDLInputs(template string, stored map[string]interface{}) (map[string]interface{}, error) {
	genome, err := cvmReferenceGenome(stored)
	if err != nil {
		return nil, err
	}
	inputs, err := buildCVMWDLInputs(template, genome, stored)
	if err != nil {
		return nil, err
	}
	stripWorkflowMetadata(inputs)
	return inputs, nil
}

func stripWorkflowMetadata(inputs map[string]interface{}) {
	for _, key := range []string{
		"reference_genome", "trio_members", "trio_input_bytes", "TrioWES.ped_content",
		trioWaitingForFASTQ, "fastq_r1", "fastq_r2", "bed_file", "cnv_baseline",
	} {
		delete(inputs, key)
	}
}


func (s *TaskService) buildCVMDispatchRequest(ctx context.Context, actor model.OverlayActor, task *model.Task) (model.CVMDispatchRequest, error) {
	return s.buildCVMDispatchRequestForContract(ctx, actor, task, workflow.ContractVersion)
}

func (s *TaskService) buildCVMDispatchRequestForContract(ctx context.Context, actor model.OverlayActor, task *model.Task, contractVersion string) (model.CVMDispatchRequest, error) {
	if err := requireAnalysisAvailable(task.Template); err != nil {
		return model.CVMDispatchRequest{}, err
	}
	contractVersion = strings.TrimSpace(contractVersion)
	if contractVersion == "" {
		contractVersion = workflow.ContractVersion
	}
	if contractVersion != "germline-v1" && contractVersion != "germline-v2" {
		return model.CVMDispatchRequest{}, fmt.Errorf("unsupported CVM workflow contract version")
	}
	if _, err := uuid.Parse(task.ExecutionAttemptID); err != nil {
		return model.CVMDispatchRequest{}, fmt.Errorf("valid execution attempt ID is required for CVM dispatch")
	}
	assets, directLinks, err := s.collectTaskAssets(task)
	if err != nil {
		return model.CVMDispatchRequest{}, err
	}
	remote := make([]*model.DataAsset, 0, len(assets))
	if strings.TrimSpace(task.ExternalOrgID) == "" {
		return model.CVMDispatchRequest{}, fmt.Errorf("CVM task organization is required")
	}
	objectPrefix := path.Join("organizations", task.ExternalOrgID) + "/"
	for _, asset := range assets {
		if asset.Provider != model.UploadProviderS3 {
			return model.CVMDispatchRequest{}, fmt.Errorf("CVM input asset %s is not stored in COS/S3", asset.UUID)
		}
		if strings.TrimSpace(asset.ExternalOrgID) != strings.TrimSpace(task.ExternalOrgID) {
			return model.CVMDispatchRequest{}, fmt.Errorf("CVM input asset %s belongs to another tenant", asset.UUID)
		}
		storageKey := strings.TrimSpace(asset.StorageKey)
		if storageKey == "" || strings.Contains(storageKey, "\\") || path.Clean(storageKey) != storageKey || !strings.HasPrefix(storageKey, objectPrefix) {
			return model.CVMDispatchRequest{}, fmt.Errorf("CVM input asset %s has an invalid tenant object key", asset.UUID)
		}
		remote = append(remote, asset)
	}
	sort.Slice(remote, func(i, j int) bool { return remote[i].UUID < remote[j].UUID })

	var inputs map[string]interface{}
	if err := json.Unmarshal([]byte(task.InputJSON), &inputs); err != nil {
		return model.CVMDispatchRequest{}, fmt.Errorf("parse CVM task inputs: %w", err)
	}
	referenceGenome, err := cvmReferenceGenome(inputs)
	if err != nil {
		return model.CVMDispatchRequest{}, err
	}
	referenceInputs, err := buildCVMWDLInputs(task.Template, referenceGenome, inputs)
	if err != nil {
		return model.CVMDispatchRequest{}, err
	}
	if err := s.preflightCVMReferences(ctx, referenceGenome, task.Template, referenceInputs); err != nil {
		return model.CVMDispatchRequest{}, err
	}
	storage, err := newS3Storage(ctx, s.cfg.Storage)
	if err != nil {
		return model.CVMDispatchRequest{}, &CVMInputObjectError{ReasonCode: cvmReasonInputObjectUnavailable,
			err: fmt.Errorf("CVM input object storage preflight is unavailable")}
	}
	cvmInputExpiry := s.cfg.Storage.CVMInputPresignExpiry
	if cvmInputExpiry <= 0 {
		// Keep the retry-window guarantee even for programmatically constructed
		// configs that bypass config.Load (tests and embedded deployments).
		cvmInputExpiry = time.Hour
	}
	downloads, err := prepareCVMInputDownloadsForContract(ctx, storage, remote, directLinks, cvmInputExpiry, contractVersion)
	if err != nil {
		return model.CVMDispatchRequest{}, err
	}
	for i, asset := range remote {
		target := downloads[i].Target
		inputs = replaceInputString(inputs, asset.StorageKey, target).(map[string]interface{})
		applyAssetInputPaths(inputs, asset, directLinks[asset.ID], target)
	}
	inputs, err = buildCVMWDLInputs(task.Template, referenceGenome, inputs)
	if err != nil {
		return model.CVMDispatchRequest{}, err
	}
	if err := validateCVMStagedBED(task.Template, inputs, downloads); err != nil {
		return model.CVMDispatchRequest{}, err
	}
	bucketHost := strings.TrimSpace(s.cfg.Storage.S3Bucket) + ".cos." + strings.TrimSpace(s.cfg.Storage.S3Region) + ".myqcloud.com"
	downloads, err = stageCustomCNVReferences(ctx, storage, task.ExternalOrgID, bucketHost, inputs, downloads, cvmInputExpiry)
	if err != nil {
		return model.CVMDispatchRequest{}, err
	}
	inlineFiles := make([]model.CVMInlineFile, 0, 1)
	if task.Template == "trio" {
		content, _ := inputs["TrioWES.ped_content"].(string)
		if content == "" {
			return model.CVMDispatchRequest{}, fmt.Errorf("Trio PED content is missing")
		}
		target := path.Join("/mnt/data/inputs", taskOutputPrefix(task.UUID)+".ped")
		inputs["TrioWES.ped"] = target
		delete(inputs, "TrioWES.ped_content")
		inlineFiles = append(inlineFiles, model.CVMInlineFile{Target: target, Content: content})
	}
	if task.Template == "single" || task.Template == "trio" || task.Template == "vcf2anno" {
		thresholds, configErr := NewWorkflowConfigService().Get(task.Template, referenceGenome)
		if configErr != nil {
			return model.CVMDispatchRequest{}, configErr
		}
		applyWorkflowThresholds(inputs, thresholds)
	}
	stripWorkflowMetadata(inputs)
	encoded, err := json.Marshal(inputs)
	if err != nil {
		return model.CVMDispatchRequest{}, err
	}
	return model.CVMDispatchRequest{
		Actor:     actor,
		Task:      model.NewOverlayTaskSnapshot(task),
		AttemptID: task.ExecutionAttemptID,
		Execution: model.CVMExecutionSpec{
			Template: task.Template, ReferenceGenome: referenceGenome,
			WorkflowContractVersion: contractVersion,
			Inputs:                  encoded, Downloads: downloads, InlineFiles: inlineFiles,
		},
		RequestedAt: time.Now(),
	}, nil
}

func buildCVMWDLInputs(template, genome string, taskInputs map[string]interface{}) (map[string]interface{}, error) {
	inputs, err := workflow.InputsForGenome(template, genome)
	if err != nil {
		return nil, err
	}
	// Preserve the selected genome's defaults before overlaying persisted inputs.
	defaultBEDs := make(map[string]interface{})
	for _, key := range []string{"SingleWES.bed", "TrioWES.bed", "CNVBaselineFix.bed"} {
		if value, ok := inputs[key]; ok {
			defaultBEDs[key] = value
		}
	}
	for key, value := range taskInputs {
		if _, known := inputs[key]; known {
			inputs[key] = value
		}
	}
	if template == "vcf2anno" {
		if name, ok := taskInputs["VCF2Anno.sample_name"]; ok {
			inputs["VCF2Anno.sample_name"] = name
		}
	}
	inputs["reference_genome"] = genome
	if content, ok := taskInputs["TrioWES.ped_content"]; ok {
		inputs["TrioWES.ped_content"] = content
	}
	if template == "trio" {
		// These are task metadata, not WDL inputs, but must survive conversion
		// until the immutable task snapshot and admission estimate are saved.
		for _, key := range []string{"trio_members", "trio_input_bytes"} {
			if value, ok := taskInputs[key]; ok {
				inputs[key] = value
			}
		}
		if taskInputs[trioWaitingForFASTQ] == true {
			inputs[trioWaitingForFASTQ] = true
			delete(inputs, "TrioWES.meta_info")
		}
	}

	switch template {
	case "vcf2anno":
		copyCVMInput(inputs, "VCF2Anno.vcf", taskInputs, "VCF2Anno.vcf")
	case "single":
		copyCVMInput(inputs, "SingleWES.read_1", taskInputs, "fastq_r1")
		copyCVMInput(inputs, "SingleWES.read_2", taskInputs, "fastq_r2")
		copyCVMInput(inputs, "SingleWES.bed", taskInputs, "bed_file")
		copyCVMInput(inputs, "SingleWES.cnvkit_reference", taskInputs, "cnv_baseline")
	case "trio":
		copyCVMInput(inputs, "TrioWES.bed", taskInputs, "bed_file")
		copyCVMInput(inputs, "TrioWES.cnvkit_reference", taskInputs, "cnv_baseline")
	case "baseline_fix":
		copyCVMInput(inputs, "CNVBaselineFix.bed", taskInputs, "bed_file")
	}
	// Older tasks persisted catalog example paths. Resolve those on retry too,
	// while retaining explicitly selected custom BED assets.
	for key, defaultBED := range defaultBEDs {
		if bed, ok := inputs[key].(string); ok {
			switch strings.TrimSpace(bed) {
			case "/mnt/data/test/hg19_IDTv1.bed", "/mnt/data/test/hg38_IDTv1.bed":
				inputs[key] = defaultBED
			}
		}
	}
	return inputs, nil
}

func (s *TaskService) prepareTrioInputs(pedigreeID, workflowUUID string, actor model.OverlayActor, inputs map[string]interface{}) (*model.Sample, []model.TaskDataAsset, error) {
	pedigree, members, err := s.pedigreeRepo.FindByIDWithMembers(pedigreeID)
	if err != nil || (actor.SharedInstance && pedigree.ExternalOrgID != "") || (!actor.SharedInstance && actor.Role != string(model.SystemRoleSuperAdmin) && pedigree.CreatedBy != actor.UserID) {
		return nil, nil, fmt.Errorf("pedigree not found: %s", pedigreeID)
	}
	byID := make(map[string]model.PedigreeMember, len(members))
	var proband *model.PedigreeMember
	for i := range members {
		member := members[i]
		byID[member.ID] = member
		if member.ID == pedigree.ProbandMemberID || member.Relation == model.RelationProband {
			if proband != nil && proband.ID != member.ID {
				return nil, nil, fmt.Errorf("trio pedigree must contain exactly one proband")
			}
			copy := member
			proband = &copy
		}
	}
	if proband == nil {
		return nil, nil, fmt.Errorf("trio pedigree has no proband")
	}
	father, fatherOK := byID[proband.FatherID]
	mother, motherOK := byID[proband.MotherID]
	if !fatherOK || !motherOK || father.Relation != model.RelationFather || mother.Relation != model.RelationMother {
		return nil, nil, fmt.Errorf("trio proband must reference one father and one mother")
	}
	ordered := []model.PedigreeMember{*proband, father, mother}
	var samples []model.Sample
	var statuses []string
	for _, m := range ordered {
		sample, err := s.sampleRepo.FindScopedByUUID(m.SampleID, actor)
		if err != nil {
			return nil, nil, fmt.Errorf("linked trio sample is unavailable")
		}
		samples = append(samples, *sample)
		statuses = append(statuses, string(m.AffectedStatus))
	}
	return s.prepareTrioMembers(samples, statuses, workflowUUID, actor, inputs)
}

func taskOutputPrefix(workflowUUID string) string {
	return workflowUUID
}

func trioPED(familyID string, members []model.PedigreeMember) string {
	sex := func(g model.Gender) int {
		if g == model.GenderMale {
			return 1
		}
		if g == model.GenderFemale {
			return 2
		}
		return 0
	}
	phenotype := func(a model.AffectedStatus) int {
		if a == model.AffectedStatusAffected {
			return 2
		}
		if a == model.AffectedStatusUnaffected {
			return 1
		}
		return 0
	}
	return fmt.Sprintf("%s\tproband\tfather\tmother\t%d\t%d\n%s\tfather\t0\t0\t%d\t%d\n%s\tmother\t0\t0\t%d\t%d\n", familyID, sex(members[0].Gender), phenotype(members[0].AffectedStatus), familyID, sex(members[1].Gender), phenotype(members[1].AffectedStatus), familyID, sex(members[2].Gender), phenotype(members[2].AffectedStatus))
}

func copyCVMInput(target map[string]interface{}, targetKey string, source map[string]interface{}, sourceKey string) {
	if value, ok := source[sourceKey]; ok {
		target[targetKey] = value
	}
}

func cvmReferenceGenome(inputs map[string]interface{}) (string, error) {
	value, _ := inputs["reference_genome"].(string)
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "hg19", "grch37":
		return "hg19", nil
	case "hg38", "grch38":
		return "hg38", nil
	default:
		return "", fmt.Errorf("CVM reference_genome must be hg19/GRCh37 or hg38/GRCh38")
	}
}

func (s *TaskService) prepareCVMExecutionAttempt(task *model.Task, forceNew bool) error {
	if task == nil || task.Executor != model.ExecutorCVM {
		return fmt.Errorf("CVM task is required")
	}
	previousAttemptID := task.ExecutionAttemptID
	_, invalidAttempt := uuid.Parse(task.ExecutionAttemptID)
	if forceNew || invalidAttempt != nil || cvmAttemptStateTerminal(task.VMStatus) {
		task.ExecutionAttemptID = uuid.New().String()
		task.CVMInstanceID = ""
	}
	if task.ExecutionAttemptID != previousAttemptID {
		task.SepiidaFirstReportedAt = nil
		task.SepiidaFirstReportExpectedAt = nil
		task.BootstrapPhase = ""
		task.BootstrapLastHeartbeatAt = nil
		task.DiagnosticHoldUntil = nil
		task.DiagnosticSummary = ""
		task.ExecutionReasonCode = ""
		task.ExecutionPhase = "dispatching"
		now := time.Now().UTC()
		task.PhaseUpdatedAt = &now
	}
	task.CVMArchiveStagedAt = nil
	task.CVMArchiveTerminationNotifiedAt = nil
	task.CVMDispatchNextRetryAt = nil
	task.CVMDispatchRetryDeadlineAt = nil
	task.CVMDispatchRetryCount = 0
	// A retry starts a fresh lifecycle even when it reuses an in-flight
	// DISPATCHING attempt after an uncertain transport result.
	task.StartedAt = nil
	task.FinishedAt = nil
	task.VMStatus = "DISPATCHING"
	task.UpdatedAt = time.Now()
	if err := s.repo.Update(task); err != nil {
		return fmt.Errorf("persist CVM execution attempt: %w", err)
	}
	return nil
}

func (s *TaskService) markCVMStartFailed(task *model.Task) {
	if task == nil || task.Executor != model.ExecutorCVM {
		return
	}
	task.VMStatus = "LAUNCH_FAILED"
	task.UpdatedAt = time.Now()
	_ = s.repo.Update(task)
}

func (s *TaskService) markCVMStartFailedWithError(task *model.Task, message string) {
	if task == nil || task.Executor != model.ExecutorCVM {
		return
	}
	task.Status = model.TaskStatusFailed
	task.Error = strings.TrimSpace(message)
	task.VMStatus = "LAUNCH_FAILED"
	now := time.Now()
	task.FinishedAt = &now
	task.UpdatedAt = now
	_ = s.repo.Update(task)
}

func (s *TaskService) markCVMDispatchUnknown(task *model.Task, message string) {
	if task == nil || task.Executor != model.ExecutorCVM {
		return
	}
	// Keep VMStatus=DISPATCHING and the attempt UUID intact. The request may
	// have reached Squid/Tencent even though Octopus did not receive a response;
	// retrying must therefore reuse this attempt and ClientToken.
	setCVMDispatchUnknownState(task, message, time.Now())
	_ = s.repo.Update(task)
}

func setCVMDispatchUnknownState(task *model.Task, message string, now time.Time) {
	task.Status = model.TaskStatusQueued
	task.VMStatus = "DISPATCHING"
	task.Error = "CVM dispatch is awaiting confirmation"
	if detail := strings.TrimSpace(message); detail != "" {
		task.Error += ": " + detail
	}
	task.UpdatedAt = now
}

func serviceOverlayDispatchOutcomeKnown(err error) bool {
	return !OverlayDispatchOutcomeUnknown(err)
}

func cvmAttemptStateTerminal(state string) bool {
	return octtask.CVMAttemptStateTerminal(state)
}

func replaceInputString(value interface{}, oldValue, newValue string) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		for key, item := range typed {
			typed[key] = replaceInputString(item, oldValue, newValue)
		}
	case []interface{}:
		for i, item := range typed {
			typed[i] = replaceInputString(item, oldValue, newValue)
		}
	case string:
		if typed == oldValue {
			return newValue
		}
	}
	return value
}

func safeCVMInputName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	var clean strings.Builder
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			clean.WriteRune(r)
		} else {
			clean.WriteByte('_')
		}
	}
	if clean.Len() == 0 || clean.String() == "." || clean.String() == ".." {
		return "input.dat"
	}
	return clean.String()
}

// RefreshCVMExecution rebuilds the server-controlled CVM execution
// specification for an existing attempt. It is called by Squid immediately
// before a capacity retry so every COS/S3 download URL has a fresh expiry.
// The attempt UUID is checked against the current task to prevent a stale or
// cross-task callback from receiving another task's inputs.
func (s *TaskService) RefreshCVMExecution(ctx context.Context, taskUUID, attemptID, contractVersion string) (model.CVMExecutionSpec, error) {
	if strings.TrimSpace(taskUUID) == "" || strings.TrimSpace(attemptID) == "" {
		return model.CVMExecutionSpec{}, fmt.Errorf("task_uuid and attempt_id are required")
	}
	if _, err := uuid.Parse(taskUUID); err != nil {
		return model.CVMExecutionSpec{}, fmt.Errorf("task_uuid must be a valid UUID")
	}
	if _, err := uuid.Parse(attemptID); err != nil {
		return model.CVMExecutionSpec{}, fmt.Errorf("attempt_id must be a valid UUID")
	}
	task, err := s.repo.FindByUUID(taskUUID)
	if err != nil || task == nil {
		return model.CVMExecutionSpec{}, fmt.Errorf("task not found: %s", taskUUID)
	}
	if task.Executor != model.ExecutorCVM {
		return model.CVMExecutionSpec{}, fmt.Errorf("task is not a CVM task")
	}
	if task.ExecutionAttemptID != attemptID {
		return model.CVMExecutionSpec{}, fmt.Errorf("attempt_id does not match the current task execution attempt")
	}
	// A terminal task no longer has a valid reason to download inputs. Refusing
	// refresh also lets Squid finish cancellation/refund for an in-flight
	// uncertain request without issuing a new cloud request.
	switch task.Status {
	case model.TaskStatusCompleted, model.TaskStatusCancelled, model.TaskStatusFailed:
		return model.CVMExecutionSpec{}, fmt.Errorf("task is already terminal")
	}
	if task.ExecutionPhase == "terminating" || task.ExecutionPhase == "terminal" {
		return model.CVMExecutionSpec{}, fmt.Errorf("task execution is already terminal")
	}
	request, err := s.buildCVMDispatchRequestForContract(ctx, model.OverlayActor{UserID: task.CreatedBy, OrgID: task.ExternalOrgID}, task, contractVersion)
	if err != nil {
		return model.CVMExecutionSpec{}, err
	}
	return request.Execution, nil
}

func (s *TaskService) HandleCVMStateEvent(event model.CVMStateEvent) error {
	if strings.TrimSpace(event.TaskUUID) == "" || strings.TrimSpace(event.AttemptID) == "" || strings.TrimSpace(event.InstanceState) == "" {
		return fmt.Errorf("task_uuid, attempt_id and instance_state are required")
	}
	if event.Version < 1 {
		return fmt.Errorf("CVM event version is required")
	}
	if s.cfg.IsSaaS() {
		var expired model.Task
		if err := s.getDB().Unscoped().Where("uuid=? AND expires_at<=?", event.TaskUUID, time.Now()).First(&expired).Error; err == nil {
			if event.ExecutionPhase != "terminal" || !cvmAttemptStateTerminal(event.InstanceState) {
				return fmt.Errorf("task expired")
			}
			if expired.Executor != model.ExecutorCVM {
				return fmt.Errorf("task is not a CVM task")
			}
			if expired.CVMInstanceID != "" && event.InstanceID != "" && expired.CVMInstanceID != event.InstanceID {
				return fmt.Errorf("CVM instance does not match task")
			}
			if expired.ExecutionAttemptID != event.AttemptID {
				return nil
			}
			if expired.LastCVMEventVersion > event.Version {
				return nil
			}
			previous := expired.Status
			if expired.LastCVMEventVersion == event.Version {
				return s.emitTaskEventWithError(terminalOverlayEventForCVMState(expired.Status, expired.Status), model.OverlayActor{}, &expired, previous, "research retention expired")
			}
			expired.Version++
			if expired.StartedAt == nil && event.StartedAt != nil && cvmEventCarriesBusinessStart(event) {
				expired.StartedAt = event.StartedAt
			}
			if event.FinishedAt != nil {
				expired.FinishedAt = event.FinishedAt
			}
			if expired.Status != model.TaskStatusCompleted && expired.Status != model.TaskStatusFailed {
				expired.Status = model.TaskStatusCancelled
			}
			expired.ExecutionPhase = "terminal"
			expired.VMStatus = event.InstanceState
			expired.LastCVMEventVersion = event.Version
			if expired.FinishedAt == nil {
				now := time.Now().UTC()
				expired.FinishedAt = &now
			}
			if err := s.getDB().Unscoped().Model(&model.Task{}).Where("id=?", expired.ID).Updates(map[string]interface{}{"status": expired.Status, "execution_phase": "terminal", "vm_status": event.InstanceState, "last_cvm_event_version": event.Version, "finished_at": expired.FinishedAt, "started_at": expired.StartedAt, "version": expired.Version}).Error; err != nil {
				return err
			}
			return s.emitTaskEventWithError(terminalOverlayEventForCVMState(expired.Status, expired.Status), model.OverlayActor{}, &expired, previous, "research retention expired")
		}
	}
	task, err := s.repo.FindByUUID(event.TaskUUID)
	if err != nil {
		// A terminal callback can be replayed after the first delivery already
		// fulfilled a durable delete intent and soft-deleted the task. Treat that
		// authenticated replay as acknowledged so Squid can finish its outbox;
		// non-terminal events for unknown tasks remain errors.
		if errors.Is(err, gorm.ErrRecordNotFound) && (event.ExecutionPhase == "terminal" || cvmAttemptStateTerminal(event.InstanceState)) {
			return nil
		}
		return fmt.Errorf("task lookup failed for CVM event: %w", err)
	}
	if task.Executor != model.ExecutorCVM {
		return fmt.Errorf("task is not a CVM task")
	}
	if event.ExecutionPhase == "terminal" {
		fmt.Printf("CVM terminal callback reconcile: task_uuid=%s event_attempt=%q task_attempt=%q event_version=%d last_event_version=%d event_phase=%q task_phase=%q event_status=%q task_status=%q delete_requested=%t\n",
			event.TaskUUID, event.AttemptID, task.ExecutionAttemptID, event.Version, task.LastCVMEventVersion,
			event.ExecutionPhase, task.ExecutionPhase, event.TaskStatus, task.Status, task.DeleteRequestedAt != nil)
	}
	if !cvmStateEventMatchesCurrentAttempt(task, event) {
		return nil
	}
	if task.CVMInstanceID != "" && event.InstanceID != "" && task.CVMInstanceID != event.InstanceID {
		return fmt.Errorf("CVM instance does not match task")
	}
	if event.Version > 0 && event.Version < task.LastCVMEventVersion {
		// A lower-version callback is an out-of-order delivery from Squid. It
		// must never regress the task or emit a terminal billing event after a
		// newer callback has already won.
		return nil
	}
	if event.Version > 0 && event.Version == task.LastCVMEventVersion && !cvmTerminalEventNeedsReconciliation(task, event) {
		// Squid retries the same durable callback when Octopus persisted the
		// task transition but the follow-up settlement/refund event was not
		// acknowledged. The task version is already advanced in that case, so
		// replay the terminal overlay event without applying the callback a
		// second time. Returning early for the same version would leave an
		// attempt permanently pre-deducted after a transient overlay outage.
		if eventID := terminalOverlayEventForCVMState(event.TaskStatus, task.Status); eventID != "" {
			if err := s.emitTaskEventWithError(eventID, model.OverlayActor{}, task, task.Status, event.Message); err != nil {
				return err
			}
			if cvmTaskReadyForRequestedDelete(task) {
				return s.repo.DeleteByID(task.ID)
			}
		}
		return nil
	}
	if event.Version > 0 {
		task.LastCVMEventVersion = event.Version
	}
	if event.ExecutionPhase == "running" && task.SepiidaFirstReportExpectedAt == nil {
		expectedAt := event.OccurredAt.UTC()
		if event.OccurredAt.IsZero() {
			expectedAt = time.Now().UTC()
		}
		result := s.getDB().Model(&model.Task{}).
			Where("uuid = ? AND execution_attempt_id = ? AND sepiida_first_report_expected_at IS NULL", task.UUID, event.AttemptID).
			Update("sepiida_first_report_expected_at", expectedAt)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			task.SepiidaFirstReportExpectedAt = &expectedAt
		} else {
			var persisted model.Task
			if err := s.getDB().Select("sepiida_first_report_expected_at").Where("uuid = ? AND execution_attempt_id = ?", task.UUID, event.AttemptID).First(&persisted).Error; err == nil {
				task.SepiidaFirstReportExpectedAt = persisted.SepiidaFirstReportExpectedAt
			}
		}
	}
	if event.ExecutionPhase != "" && (task.ExecutionPhase != "terminating" || event.ExecutionPhase == "terminal" || event.ExecutionPhase == "release_failed") {
		phaseChanged := task.ExecutionPhase != event.ExecutionPhase
		task.ExecutionPhase = event.ExecutionPhase
		if phaseChanged {
			now := time.Now().UTC()
			task.PhaseUpdatedAt = &now
		}
	}
	if event.BootstrapPhase != "" {
		task.BootstrapPhase = event.BootstrapPhase
	}
	if event.LastHeartbeatAt != nil {
		task.BootstrapLastHeartbeatAt = event.LastHeartbeatAt
	}
	if event.DiagnosticSummary != "" {
		task.DiagnosticSummary = event.DiagnosticSummary
	}
	if event.DiagnosticHoldUntil != nil || (event.ExecutionPhase != "" && event.ExecutionPhase != "diagnostic_hold") {
		task.DiagnosticHoldUntil = event.DiagnosticHoldUntil
	}
	failureMessage, reasonCode := cvmFailureDiagnostic(task, event)
	task.ExecutionReasonCode = reasonCode
	previousStatus := task.Status
	// Squid may deliver a cancellation callback after the user-facing delete
	// request already transitioned the task locally.  Keep the state update
	// idempotent, but do not treat the same status as a reason to skip the
	// overlay event: the first delivery may have failed while Tencent's
	// request outcome was still unknown, and Squid needs this callback to finish
	// the deferred refund/runtime settlement.
	// A late cancellation callback must never regress a workflow that Octopus
	// has already recorded as failed. It may repeat an existing cancelled state
	// because the first cancellation event can have been rejected while Squid
	// was still reconciling the cloud request, so keep that retry path enabled.
	forceCancellationEvent := event.TaskStatus == model.TaskStatusCancelled && task.Status != model.TaskStatusCompleted && task.Status != model.TaskStatusFailed
	if event.InstanceID != "" {
		task.CVMInstanceID = event.InstanceID
	}
	// Preserve the timestamps held by Squid's durable attempt. A cancellation
	// can reconcile an instance after Octopus saw only a queued/DISPATCHING
	// response; without these values the overlay would mistake an already
	// created VM for a never-started task and refund the full pre-deduction.
	if event.StartedAt != nil && task.StartedAt == nil && cvmEventCarriesBusinessStart(event) {
		task.StartedAt = event.StartedAt
	}
	if event.FinishedAt != nil {
		task.FinishedAt = event.FinishedAt
	}
	task.VMStatus = strings.ToUpper(event.InstanceState)
	if event.RetryAt != nil {
		task.CVMDispatchNextRetryAt = event.RetryAt
	}
	if event.RetryDeadlineAt != nil {
		task.CVMDispatchRetryDeadlineAt = event.RetryDeadlineAt
	}
	if event.RetryCount > task.CVMDispatchRetryCount {
		task.CVMDispatchRetryCount = event.RetryCount
	}
	if event.TaskStatus == model.TaskStatusQueued && strings.TrimSpace(event.Message) != "" {
		task.Error = strings.TrimSpace(event.Message)
	}
	if event.ExecutionPhase == "release_failed" && strings.TrimSpace(event.Message) != "" {
		task.Error = strings.TrimSpace(event.Message)
	}
	if event.TaskStatus == model.TaskStatusRunning {
		task.CVMDispatchNextRetryAt = nil
		task.CVMDispatchRetryDeadlineAt = nil
		task.Error = ""
	}
	if event.TaskStatus == model.TaskStatusRunning && task.Status == model.TaskStatusQueued && task.ExecutionPhase != "terminating" {
		task.Status = model.TaskStatusRunning
		task.Error = ""
		task.Progress = 0
		if task.StartedAt == nil {
			now := time.Now()
			task.StartedAt = &now
		}
	}
	if forceCancellationEvent && task.Status != model.TaskStatusCompleted {
		if task.Status != model.TaskStatusCancelled {
			task.Status = model.TaskStatusCancelled
		}
		if task.FinishedAt == nil {
			now := time.Now()
			task.FinishedAt = &now
		}
	}
	if event.TaskStatus == model.TaskStatusFailed && task.Status != model.TaskStatusCompleted && task.Status != model.TaskStatusCancelled {
		task.Status = model.TaskStatusFailed
		task.Error = failureMessage
		now := time.Now()
		task.FinishedAt = &now
	}
	task.UpdatedAt = time.Now()
	if err := s.repo.Update(task); err != nil {
		return err
	}
	if forceCancellationEvent {
		if err := s.emitTaskEventWithError(model.OverlayTaskEventCancelled, model.OverlayActor{}, task, previousStatus, event.Message); err != nil {
			return err
		}
	} else {
		s.emitStatusEvent(task, previousStatus)
	}
	if cvmTaskReadyForRequestedDelete(task) {
		return s.repo.DeleteByID(task.ID)
	}
	return nil
}

func cvmTaskReadyForRequestedDelete(task *model.Task) bool {
	if task == nil || task.DeleteRequestedAt == nil || task.ExecutionPhase != "terminal" {
		return false
	}
	switch task.Status {
	case model.TaskStatusCompleted, model.TaskStatusPendingInterpretation, model.TaskStatusFailed, model.TaskStatusCancelled:
		return true
	default:
		return false
	}
}

func cvmTerminalEventNeedsReconciliation(task *model.Task, event model.CVMStateEvent) bool {
	return task != nil &&
		event.Version > 0 &&
		event.Version == task.LastCVMEventVersion &&
		event.ExecutionPhase == "terminal" &&
		task.ExecutionPhase != "terminal"
}

// terminalOverlayEventForCVMState identifies the idempotent business event
// which must be redelivered when a Squid callback is retried with an already
// observed version. It deliberately refuses to regress a task that has already
// reached a stronger terminal state.
func terminalOverlayEventForCVMState(eventStatus, currentStatus model.TaskStatus) string {
	switch eventStatus {
	case model.TaskStatusCancelled:
		if currentStatus == model.TaskStatusCompleted || currentStatus == model.TaskStatusFailed {
			return ""
		}
		return model.OverlayTaskEventCancelled
	case model.TaskStatusFailed:
		if currentStatus == model.TaskStatusCompleted || currentStatus == model.TaskStatusCancelled {
			return ""
		}
		return model.OverlayTaskEventFailed
	case model.TaskStatusCompleted:
		if currentStatus == model.TaskStatusCompleted {
			return model.OverlayTaskEventCompleted
		}
	}
	return ""
}

// A release acknowledgement can carry only task.failed after a concrete
// preflight error. Preserve that diagnosis for the already-matched attempt.
func cvmFailureDiagnostic(task *model.Task, event model.CVMStateEvent) (string, string) {
	message, reason := strings.TrimSpace(event.Message), event.ReasonCode
	if event.TaskStatus == model.TaskStatusFailed && task.Status == model.TaskStatusFailed &&
		reason == "" && (message == "" || message == model.OverlayTaskEventFailed) && strings.TrimSpace(task.Error) != "" {
		return task.Error, task.ExecutionReasonCode
	}
	if message == "" {
		message = "CVM instance terminated before the workflow completed"
	}
	return message, reason
}

func cvmStateEventMatchesCurrentAttempt(task *model.Task, event model.CVMStateEvent) bool {
	return task != nil && task.ExecutionAttemptID != "" && task.ExecutionAttemptID == event.AttemptID
}

func cvmEventCarriesBusinessStart(event model.CVMStateEvent) bool {
	if event.TaskStatus == model.TaskStatusRunning {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(event.ExecutionPhase)) {
	case "running", "archiving":
		return true
	case "dispatching", "waiting_quota", "waiting_capacity", "bootstrapping", "terminating":
		return false
	default:
		// Terminal callbacks from current Squid workers carry the durable
		// runtime timestamp while older workers may omit the phase. Preserve a
		// non-empty timestamp in that compatibility case, but never infer one
		// from a queued/dispatching callback.
		return event.TaskStatus == model.TaskStatusCompleted || event.TaskStatus == model.TaskStatusFailed || event.TaskStatus == model.TaskStatusCancelled
	}
}

func cvmTaskNeedsCancel(task *model.Task) bool {
	return task != nil && task.Executor == model.ExecutorCVM && strings.TrimSpace(task.ExecutionAttemptID) != ""
}



func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		for i := 0; i < len(s); i++ {
			end := i + len(sub)
			if end > len(s) {
				break
			}
			match := true
			for j := 0; j < len(sub); j++ {
				c1 := s[i+j]
				c2 := sub[j]
				if c1 >= 'A' && c1 <= 'Z' {
					c1 += 32
				}
				if c2 >= 'A' && c2 <= 'Z' {
					c2 += 32
				}
				if c1 != c2 {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}

func researchDeadline(cfg *config.Config, created time.Time) *time.Time {
	if !cfg.IsSaaS() {
		return nil
	}
	deadline := created.UTC().Add(720 * time.Hour)
	return &deadline
}
