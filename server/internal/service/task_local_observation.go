package service

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"

	"github.com/SchemaBio/YiJian/server/internal/model"
)

var cachedCallDone = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d+ wdl\.w:\S+\.t:(call-\S+) NOTICE done \(cached\)$`)

// Older Sepiida agents wait for a Docker exit that cached calls never emit.
// Only use the accepted workflow's log, never the previous attempt's task log.
func (s *TaskService) reconcileLocalCachedCalls(task *model.Task, report *model.SepiidaWorkflow, steps []model.SepiidaTask) {
	if task.Executor != model.ExecutorLocal || report.OutputDir == "" {
		return
	}
	pending := make(map[string]*model.SepiidaTask)
	for i := range steps {
		step := &steps[i]
		if step.Status == "pending" && step.JobName != "" && step.WorkflowID == report.ID {
			pending[step.JobName] = step
		}
	}
	if len(pending) == 0 {
		return
	}
	root := filepath.Join(s.cfg.Task.OutputDir, task.UUID)
	path, err := resolveRegularFileInsideBase(root, filepath.Join(report.OutputDir, "workflow.log"))
	if err != nil {
		return
	}
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.HasSuffix(line, []byte(" NOTICE done (cached)")) {
			continue
		}
		if match := cachedCallDone.FindSubmatch(line); match != nil {
			job := string(match[1])
			if step := pending[job]; step != nil {
				step.Status = model.SepiidaStatusSuccess
				delete(pending, job)
				if len(pending) == 0 {
					return
				}
			}
		}
	}
}

// currentWorkflowReport rejects the previous local execution while a retry is
// preparing or waiting for its first Agent report. Local Agent IDs are shared
// across attempts; CVM already filters reports by its per-attempt Agent ID.
func (s *TaskService) currentWorkflowReport(task *model.Task, report *model.SepiidaWorkflow) bool {
	if task.Executor == model.ExecutorCVM || task.RetryStartedAt == nil {
		return true
	}
	root := filepath.Join(s.cfg.Task.OutputDir, task.UUID)
	last := filepath.Join(root, "_LAST")
	info, err := os.Lstat(last)
	if err != nil || info.ModTime().Before(*task.RetryStartedAt) {
		return false
	}
	current, err := filepath.EvalSymlinks(last)
	if err != nil || ensurePathInsideBase(root, current) != nil {
		return false
	}
	reported, err := filepath.EvalSymlinks(report.OutputDir)
	if err != nil {
		return false
	}
	return filepath.Clean(current) == filepath.Clean(reported)
}
