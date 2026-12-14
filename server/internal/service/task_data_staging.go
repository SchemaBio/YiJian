package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/retention"
	"github.com/SchemaBio/YiJian/server/internal/workflow"
	"github.com/google/uuid"
)

// StartDataWaitSync starts a background goroutine that periodically checks tasks
// in waiting_for_data status. When the sample has a complete effective R1/R2
// match and the data is accessible, the task starts automatically.
func (s *TaskService) StartDataWaitSync(ctx context.Context, interval time.Duration) {
	go func() {
		s.checkWaitingDataTasks()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.checkWaitingDataTasks()
			}
		}
	}()
}

func (s *TaskService) checkWaitingDataTasks() {
	tasks, err := s.repo.FindByStatuses([]model.TaskStatus{model.TaskStatusWaitingData})
	if err != nil {
		return
	}

	for _, task := range tasks {
		if task.Template == "trio" && task.Executor != model.ExecutorCVM && s.supportsWaitingTrio() {
			actor := model.OverlayActor{UserID: task.CreatedBy, SharedInstance: true}
			// Local start checks and binds all six FASTQs under the task lock.
			// If data is still missing, the claim rolls back and the next poll retries.
			_, _ = s.StartTask(context.Background(), task.UUID, actor)
			continue
		}
		ready, _ := s.checkDataReady(&task)
		if ready {
			actor := model.OverlayActor{UserID: task.CreatedBy, OrgID: task.ExternalOrgID}
			if _, startErr := s.StartTask(context.Background(), task.UUID, actor); startErr != nil {
				task.Status = model.TaskStatusQueued
				task.Error = "automatic start deferred: " + startErr.Error()
				task.UpdatedAt = time.Now()
				_ = s.repo.Update(&task)
			}
		}
	}
}

func (s *TaskService) checkDataReady(task *model.Task) (ready bool, reason string) {
	var inputs map[string]interface{}
	if task.InputJSON != "" {
		if err := json.Unmarshal([]byte(task.InputJSON), &inputs); err != nil {
			return false, "failed to parse input JSON"
		}
	}
	if inputs == nil {
		inputs = make(map[string]interface{})
	}
	if task.SampleIDRef != 0 && task.Template != "vcf2anno" && task.Template != "trio" {
		sample, err := s.sampleRepo.FindByID(task.SampleIDRef)
		if err != nil {
			return false, "sample not found"
		}
		matchedPair := sample.GetMatchedPair()
		if !matchedPairComplete(matchedPair) {
			return false, "sample is waiting for a complete R1/R2 match"
		}
		if applySampleMatchedPairToInputs(inputs, matchedPair) {
			data, err := json.Marshal(inputs)
			if err != nil {
				return false, "failed to update input JSON"
			}
			task.InputJSON = string(data)
			task.UpdatedAt = time.Now()
			if err := s.repo.Update(task); err != nil {
				return false, "failed to update task inputs"
			}
		}
	}

	if task.UploadJobID != "" {
		uploadJob, err := s.uploadJobRepo.FindByUUID(task.UploadJobID)
		if err != nil {
			return false, "upload job not found"
		}
		if uploadJob.Status != model.UploadJobStatusCompleted {
			return false, fmt.Sprintf("upload job status is %s", uploadJob.Status)
		}
		files, err := s.uploadFileRepo.FindByJobID(uploadJob.ID)
		if err != nil {
			return false, "upload files not found"
		}
		for _, f := range files {
			if f.Status != model.FileStatusCompleted {
				return false, fmt.Sprintf("upload file %s status is %s", f.UUID, f.Status)
			}
			if strings.TrimSpace(f.StorageKey) == "" {
				return false, fmt.Sprintf("upload file %s has no storage path", f.UUID)
			}
		}
		if applyUploadFilesToInputs(inputs, files) {
			data, err := json.Marshal(inputs)
			if err != nil {
				return false, "failed to update input JSON"
			}
			task.InputJSON = string(data)
			task.UpdatedAt = time.Now()
			_ = s.repo.Update(task)
		}
	}
	if task.Executor != model.ExecutorCVM {
		if err := s.stageDataFiles(task); err != nil {
			return false, err.Error()
		}
	}
	if err := json.Unmarshal([]byte(task.InputJSON), &inputs); err != nil {
		return false, err.Error()
	}
	if task.Executor != model.ExecutorCVM {
		genome, _ := inputs["reference_genome"].(string)
		workflow.UseLocalReferenceDir(inputs, task.Template, genome, s.cfg.Task.ReferenceDir)
	}
	if task.SampleIDRef != 0 && task.Template != "vcf2anno" && task.Template != "trio" {
		if r1, ok := inputs["fastq_r1"].(string); !ok || strings.TrimSpace(r1) == "" {
			return false, "sample R1 data is not ready"
		}
		if r2, ok := inputs["fastq_r2"].(string); !ok || strings.TrimSpace(r2) == "" {
			return false, "sample R2 data is not ready"
		}
	}

	for key, val := range inputs {
		path, ok := val.(string)
		if !ok || path == "" || key == "reference_genome" {
			continue
		}
		if key != "VCF2Anno.vcf" && !containsAny(key, "fastq", "file", "bed", "reference") {
			continue
		}

		if task.Executor == model.ExecutorCVM {
			continue
		}
		if strings.HasPrefix(path, "cos://") || strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
			return false, fmt.Sprintf("remote file paths are not supported in local Octopus: %s", path)
		}

		if _, err := os.Stat(path); os.IsNotExist(err) {
			return false, fmt.Sprintf("file not found: %s", path)
		}
	}

	return true, ""
}

func matchedPairComplete(pair *model.MatchedPair) bool {
	return pair != nil && strings.TrimSpace(pair.R1Path) != "" && strings.TrimSpace(pair.R2Path) != ""
}

func applySampleMatchedPairToInputs(inputs map[string]interface{}, pair *model.MatchedPair) bool {
	if inputs == nil || !matchedPairComplete(pair) {
		return false
	}
	changed := false
	for key, value := range map[string]string{"fastq_r1": pair.R1Path, "fastq_r2": pair.R2Path} {
		if current, ok := inputs[key].(string); !ok || current != value {
			inputs[key] = value
			changed = true
		}
	}
	return changed
}

func applyUploadFilesToInputs(inputs map[string]interface{}, files []model.UploadFile) bool {
	changed := false
	set := func(key, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if current, ok := inputs[key].(string); ok {
			current = strings.TrimSpace(current)
			if current == value {
				return
			}
			if filepath.IsAbs(current) {
				if _, err := os.Stat(current); err == nil {
					return
				}
			}
		}
		inputs[key] = value
		changed = true
	}

	for _, f := range files {
		switch f.ReadType {
		case model.ReadTypeRead1:
			set("fastq_r1", f.StorageKey)
		case model.ReadTypeRead2:
			set("fastq_r2", f.StorageKey)
		case model.ReadTypeSingle:
			set("fastq_r1", f.StorageKey)
		case model.ReadTypeBed:
			set("bed_file", f.StorageKey)
		}
	}
	return changed
}

func (s *TaskService) stageDataFiles(task *model.Task) error {
	if task == nil {
		return fmt.Errorf("task is required")
	}
	assets, directLinks, err := s.collectTaskAssets(task)
	if err != nil {
		return err
	}
	var remote []*model.DataAsset
	for _, asset := range assets {
		if asset.Provider == model.UploadProviderS3 {
			remote = append(remote, asset)
		}
	}
	sort.Slice(remote, func(i, j int) bool { return remote[i].UUID < remote[j].UUID })
	if len(remote) == 0 {
		return nil
	}

	inputDir := filepath.Join(task.OutputDir, "_inputs")
	if err := ensurePathInsideBase(s.cfg.Task.OutputDir, inputDir); err != nil {
		return err
	}
	if err := os.MkdirAll(inputDir, 0750); err != nil {
		return err
	}
	storage, err := newS3Storage(context.Background(), s.cfg.Storage)
	if err != nil {
		return err
	}
	var inputs map[string]interface{}
	if task.InputJSON != "" {
		_ = json.Unmarshal([]byte(task.InputJSON), &inputs)
	}
	if inputs == nil {
		inputs = make(map[string]interface{})
	}
	for _, asset := range remote {
		name := filepath.Base(strings.ReplaceAll(asset.FileName, `\`, "/"))
		destination := filepath.Join(inputDir, asset.UUID+"-"+name)
		if err := ensurePathInsideBase(inputDir, destination); err != nil {
			return err
		}
		if info, err := os.Stat(destination); err != nil || !info.Mode().IsRegular() || info.Size() != asset.FileSize {
			temporary := destination + ".part"
			_ = os.Remove(temporary)
			source, err := storage.open(context.Background(), asset.StorageKey)
			if err != nil {
				return fmt.Errorf("download data asset %s: %w", asset.UUID, err)
			}
			file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
			if err != nil {
				source.Close()
				return err
			}
			written, copyErr := io.Copy(file, source)
			closeErr := file.Close()
			source.Close()
			if copyErr != nil || closeErr != nil || written != asset.FileSize {
				_ = os.Remove(temporary)
				if copyErr != nil {
					return copyErr
				}
				if closeErr != nil {
					return closeErr
				}
				return fmt.Errorf("downloaded size mismatch for data asset %s", asset.UUID)
			}
			if err := os.Rename(temporary, destination); err != nil {
				_ = os.Remove(temporary)
				return err
			}
		}
		applyAssetInputPaths(inputs, asset, directLinks[asset.ID], destination)
	}
	encoded, err := json.Marshal(inputs)
	if err != nil {
		return err
	}
	task.InputJSON = string(encoded)
	task.UpdatedAt = time.Now()
	return s.repo.Update(task)
}

func (s *TaskService) collectTaskAssets(task *model.Task) (map[uint]*model.DataAsset, map[uint][]model.TaskDataAsset, error) {
	assets := make(map[uint]*model.DataAsset)
	directLinks := make(map[uint][]model.TaskDataAsset)
	var taskAssets []model.TaskDataAsset
	if err := s.getDB().Where("task_uuid = ?", task.UUID).Order("input_role, input_index").Find(&taskAssets).Error; err != nil {
		return nil, nil, err
	}
	for _, link := range taskAssets {
		asset, err := s.assetRepo.FindByID(link.AssetID)
		if err != nil || asset.Status != model.FileStatusCompleted {
			return nil, nil, fmt.Errorf("data asset for task input is not ready")
		}
		assets[asset.ID] = asset
		directLinks[asset.ID] = append(directLinks[asset.ID], link)
	}
	if task.SampleIDRef != 0 && task.Template != "vcf2anno" && task.Template != "trio" {
		var link model.SampleDataLink
		db := s.getDB()
		err := db.Where("sample_id = ? AND match_mode = ?", task.SampleIDRef, model.SampleMatchModeManual).First(&link).Error
		if err != nil {
			err = db.Where("sample_id = ? AND match_mode = ?", task.SampleIDRef, model.SampleMatchModeAutomatic).First(&link).Error
		}
		if err == nil {
			for _, id := range []uint{link.Read1AssetID, link.Read2AssetID} {
				if asset, err := s.assetRepo.FindByID(id); err == nil {
					assets[id] = asset
				}
			}
		}
	}
	if task.UploadJobID != "" {
		if job, err := s.uploadJobRepo.FindByUUID(task.UploadJobID); err == nil {
			if files, err := s.uploadFileRepo.FindByJobID(job.ID); err == nil {
				for i := range files {
					if asset, err := s.assetRepo.FindByUploadFileID(files[i].ID); err == nil {
						assets[asset.ID] = asset
					}
				}
			}
		}
	}
	for _, asset := range assets {
		if asset.Status != model.FileStatusCompleted || (asset.ReadType == model.ReadTypeBed && !bedUsable(asset)) {
			return nil, nil, fmt.Errorf("data asset %s is not ready or BED validation has not passed", asset.UUID)
		}
	}
	return assets, directLinks, nil
}

func (s *TaskService) stageCOSArchive(task *model.Task, metadata model.SepiidaArchiveMetadata) error {
	if task == nil || s.cfg.Storage.Provider != "s3" {
		return fmt.Errorf("COS/S3 storage is required for a CVM archive")
	}
	ctx := context.Background()
	if s.cfg.IsSaaS() {
		var done func()
		ctx, done = retention.Track(ctx, task.UUID)
		defer done()
		if err := ctx.Err(); err != nil {
			return err
		}
		var live model.Task
		if err := s.getDB().WithContext(ctx).Select("uuid").Where("uuid=? AND external_org_id=?", task.UUID, task.ExternalOrgID).First(&live).Error; err != nil {
			return fmt.Errorf("task unavailable")
		}
	}
	prefix, err := validatedCOSArchivePrefix(task, metadata, s.cfg.Storage)
	if err != nil {
		return err
	}
	storage, err := newS3Storage(ctx, s.cfg.Storage)
	if err != nil {
		return err
	}
	objects, err := storage.list(ctx, prefix+"/")
	if err != nil {
		return err
	}
	archiveDir, err := taskArchiveDir(s.cfg.Task.ArchiveDir, task)
	if err != nil {
		return err
	}
	if err := ensurePathInsideBase(s.cfg.Task.ArchiveDir, archiveDir); err != nil {
		return err
	}
	if err := os.MkdirAll(archiveDir, 0750); err != nil {
		return err
	}
	metadataNames := map[string]bool{}
	if task.Template == "vcf2anno" {
		source, err := storage.open(ctx, path.Join(prefix, "outputs.resolved.json"))
		if err != nil {
			return err
		}
		raw, readErr := io.ReadAll(io.LimitReader(source, maxArchiveOutputsJSONBytes+1))
		source.Close()
		if readErr != nil {
			return readErr
		}
		if len(raw) > maxArchiveOutputsJSONBytes {
			return fmt.Errorf("outputs manifest exceeds size limit")
		}
		metadataNames, err = vcfArchiveMetadataNames(raw)
		if err != nil {
			return err
		}
	}
	selected := 0
	for _, object := range objects {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := path.Base(object.Key)
		if name != "outputs.resolved.json" && !isStructuredResultFile(name) && !metadataNames[name] {
			continue
		}
		destination := filepath.Join(archiveDir, name)
		if err := ensurePathInsideBase(archiveDir, destination); err != nil {
			return err
		}
		if info, err := os.Stat(destination); err == nil && info.Mode().IsRegular() && info.Size() == object.Size {
			selected++
			continue
		}
		source, err := storage.open(ctx, object.Key)
		if err != nil {
			return err
		}
		temporary := destination + ".part"
		file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			source.Close()
			return err
		}
		written, copyErr := io.Copy(file, source)
		closeErr := file.Close()
		source.Close()
		if copyErr != nil || closeErr != nil || written != object.Size {
			_ = os.Remove(temporary)
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			return fmt.Errorf("COS archive object size mismatch: %s", object.Key)
		}
		if err := os.Rename(temporary, destination); err != nil {
			_ = os.Remove(temporary)
			return err
		}
		selected++
	}
	if selected == 0 {
		return fmt.Errorf("COS archive contains no importable result files")
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "outputs.resolved.json")); err != nil {
		return fmt.Errorf("COS archive is missing outputs.resolved.json")
	}
	if task.Template == "baseline_fix" {
		data, err := (&Archiver{cfg: s.cfg}).readArchiveJSONFile(archiveDir, "outputs.resolved.json")
		if err != nil {
			return err
		}
		reference, err := validatedCNVBaselineArchiveOutput(string(data), prefix,
			s.cfg.Storage.S3Bucket+".cos."+s.cfg.Storage.S3Region+".myqcloud.com", objects)
		if err != nil {
			return err
		}
		if err := s.registerArchivedCNVBaseline(task, reference); err != nil {
			return err
		}
	}
	return nil
}

func validatedCOSArchivePrefix(task *model.Task, metadata model.SepiidaArchiveMetadata, storageCfg config.StorageConfig) (string, error) {
	if task == nil || task.Executor != model.ExecutorCVM {
		return "", fmt.Errorf("CVM task is required for a COS archive")
	}
	if _, err := uuid.Parse(task.ExternalOrgID); err != nil {
		return "", fmt.Errorf("valid organization ID is required for a COS archive")
	}
	if _, err := uuid.Parse(task.UUID); err != nil {
		return "", fmt.Errorf("valid task UUID is required for a COS archive")
	}
	if _, err := uuid.Parse(task.ExecutionAttemptID); err != nil {
		return "", fmt.Errorf("valid execution attempt ID is required for a COS archive")
	}
	baseURL, err := url.Parse(strings.TrimSpace(metadata.ArchiveBase))
	if err != nil || !strings.EqualFold(baseURL.Scheme, "https") || baseURL.Hostname() == "" || baseURL.User != nil || baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return "", fmt.Errorf("Sepiida returned an invalid COS archive base")
	}
	expectedHost := storageCfg.S3Bucket + ".cos." + storageCfg.S3Region + ".myqcloud.com"
	if !strings.EqualFold(baseURL.Host, expectedHost) {
		return "", fmt.Errorf("Sepiida archive bucket does not match configured COS bucket")
	}
	prefix := strings.Trim(baseURL.Path, "/")
	expectedBasePrefix := path.Join("organizations", task.ExternalOrgID, "workflows", task.UUID, "attempts")
	if prefix != expectedBasePrefix {
		return "", fmt.Errorf("Sepiida archive prefix does not match the current tenant and task")
	}
	archivePrefix := strings.Trim(strings.TrimSpace(metadata.ArchivePrefix), "/")
	if archivePrefix != task.ExecutionAttemptID {
		return "", fmt.Errorf("Sepiida archive prefix does not match the current execution attempt")
	}
	expectedOutputsKey := path.Join(task.ExecutionAttemptID, "outputs.resolved.json")
	if strings.Trim(strings.TrimSpace(metadata.OutputsResolvedKey), "/") != expectedOutputsKey {
		return "", fmt.Errorf("Sepiida outputs manifest does not match the current execution attempt")
	}
	return path.Join(prefix, archivePrefix), nil
}

func taskArchiveDir(baseDir string, task *model.Task) (string, error) {
	if task == nil || strings.TrimSpace(task.UUID) == "" {
		return "", fmt.Errorf("task UUID is required for archive path")
	}
	if task.Executor != model.ExecutorCVM {
		return filepath.Join(baseDir, task.UUID), nil
	}
	if _, err := uuid.Parse(task.ExecutionAttemptID); err != nil {
		return "", fmt.Errorf("valid execution attempt ID is required for CVM archive path")
	}
	return filepath.Join(baseDir, task.UUID, "attempts", task.ExecutionAttemptID), nil
}

func isStructuredResultFile(name string) bool {
	name = strings.ToLower(name)
	if !strings.HasSuffix(name, ".txt") && !strings.HasSuffix(name, ".tsv") {
		return false
	}
	return strings.Contains(name, "snv_indel") || strings.Contains(name, "snv.indel") ||
		strings.Contains(name, "region.cnvanno") || strings.Contains(name, "gene.cnvanno") ||
		strings.Contains(name, ".str") || strings.Contains(name, "str.txt") ||
		strings.Contains(name, ".mei") || strings.Contains(name, "mei.txt") ||
		strings.Contains(name, "mt_report") || strings.Contains(name, ".mt_") || strings.Contains(name, "roh")
}

func applyAssetInputPaths(inputs map[string]interface{}, asset *model.DataAsset, links []model.TaskDataAsset, value string) {
	if len(links) > 0 {
		for _, link := range links {
			applyTaskAssetPath(inputs, link, value)
		}
		return
	}
	switch asset.ReadType {
	case model.ReadTypeRead1:
		inputs["fastq_r1"] = value
	case model.ReadTypeRead2:
		inputs["fastq_r2"] = value
	case model.ReadTypeSingle:
		inputs["fastq_r1"] = value
	case model.ReadTypeBed:
		inputs["bed_file"] = value
	}
}

func setIndexedInput(values []string, index int, value string) []string {
	if index < 0 {
		index = 0
	}
	for len(values) <= index {
		values = append(values, "")
	}
	values[index] = value
	return values
}

func applyTaskAssetPath(inputs map[string]interface{}, link model.TaskDataAsset, value string) {
	switch link.InputRole {
	case model.TaskAssetRoleVCF:
		inputs["VCF2Anno.vcf"] = value
	case model.TaskAssetRoleTrioRead1, model.TaskAssetRoleTrioRead2:
		meta, _ := inputs["TrioWES.meta_info"].(map[string]interface{})
		if meta == nil {
			meta = map[string]interface{}{}
		}
		key := "read_1"
		if link.InputRole == model.TaskAssetRoleTrioRead2 {
			key = "read_2"
		}
		values := make([]string, 0)
		switch current := meta[key].(type) {
		case []string:
			values = append(values, current...)
		case []interface{}:
			for _, item := range current {
				values = append(values, fmt.Sprint(item))
			}
		}
		meta[key] = setIndexedInput(values, link.InputIndex, value)
		inputs["TrioWES.meta_info"] = meta
	case model.TaskAssetRoleCNVRead1, model.TaskAssetRoleCNVRead2:
		key := "CNVBaselineFix.read_1"
		if link.InputRole == model.TaskAssetRoleCNVRead2 {
			key = "CNVBaselineFix.read_2"
		}
		values := make([]string, 0)
		switch current := inputs[key].(type) {
		case []string:
			values = append(values, current...)
		case []interface{}:
			for _, item := range current {
				values = append(values, fmt.Sprint(item))
			}
		}
		inputs[key] = setIndexedInput(values, link.InputIndex, value)
	case model.TaskAssetRoleCNVBED:
		inputs["CNVBaselineFix.bed"] = value
	case model.TaskAssetRoleAnalysisBED:
		inputs["bed_file"] = value
	}
}
