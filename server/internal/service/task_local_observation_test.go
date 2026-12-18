package service

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/workflow"
)

func TestLocalCachedCalls(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "task", "run")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	log := `2026-12-18 08:57:25.609 wdl.w:SingleWES.t:call-Fastp NOTICE done (cached)
2026-12-18 08:57:25.610 wdl.w:SingleWES.t:call-FixBed INFO cached output :: name: "bed"
2026-12-18 08:57:25.611 wdl.w:SingleWES.t:call-TargetBed NOTICE done (cached)
2026-12-18 08:57:25.612 wdl.w:SingleWES.t:call-BwaAlign NOTICE done (cached)
2026-12-18 08:57:25.613 wdl.w:SingleWES NOTICE done (cached)
`
	if err := os.WriteFile(filepath.Join(dir, "workflow.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	s := &TaskService{cfg: &config.Config{Task: config.TaskConfig{OutputDir: root}}}
	task := &model.Task{UUID: "task", Executor: model.ExecutorLocal}
	report := &model.SepiidaWorkflow{ID: "run", OutputDir: dir}
	steps := []model.SepiidaTask{
		{WorkflowID: "run", JobName: "call-Fastp", Status: "pending"},
		{WorkflowID: "run", JobName: "call-FixBed", Status: "pending"},
		{WorkflowID: "run", JobName: "call-TargetBed", Status: "failed"},
		{WorkflowID: "run", JobName: "call-BwaAlign", Status: "running"},
		{WorkflowID: "old", JobName: "call-Fastp", Status: "pending"},
		{WorkflowID: "run", JobName: "call-Fastp-1", Status: "pending"},
	}
	before := workflow.CalculateAnalysisProgress("germline_single", steps, false).Percent
	s.reconcileLocalCachedCalls(task, report, steps)
	for i, want := range []model.SepiidaStatus{"success", "pending", "failed", "running", "pending", "pending"} {
		if steps[i].Status != want {
			t.Errorf("step %d: got %s, want %s", i, steps[i].Status, want)
		}
	}
	if workflow.CalculateAnalysisProgress("germline_single", steps, false).Percent <= before {
		t.Error("cached call did not contribute to progress")
	}
	task.Executor = model.ExecutorCVM
	steps[0].Status = "pending"
	s.reconcileLocalCachedCalls(task, report, steps)
	if steps[0].Status != "pending" {
		t.Error("local log overrode cloud progress")
	}
}

func TestLocalRetryRejectsPreviousWorkflowReports(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "task")
	old := filepath.Join(base, "old-run")
	current := filepath.Join(base, "new-run")
	for _, dir := range []string{old, current} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	s := &TaskService{cfg: &config.Config{Task: config.TaskConfig{OutputDir: root}}}
	started := time.Now().Add(-time.Second)
	task := &model.Task{UUID: "task", Executor: model.ExecutorLocal, RetryStartedAt: &started}
	report := &model.SepiidaWorkflow{OutputDir: old, Status: model.SepiidaStatusFailed}
	if s.currentWorkflowReport(task, report) {
		t.Fatal("report must be ignored before a new run directory exists")
	}
	last := filepath.Join(base, "_LAST")
	if err := os.Symlink(old, last); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("MiniWDL symlink test requires Windows symlink privileges; run on Linux: %v", err)
		}
		t.Fatal(err)
	}
	future := time.Now().Add(time.Second)
	task.RetryStartedAt = &future
	if s.currentWorkflowReport(task, report) {
		t.Fatal("previous _LAST cannot belong to a retry that has not started")
	}
	if err := os.Remove(last); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(current, last); err != nil {
		t.Fatal(err)
	}
	task.RetryStartedAt = &started
	for _, status := range []model.SepiidaStatus{model.SepiidaStatusFailed, model.SepiidaStatusSuccess, model.SepiidaStatusRunning} {
		report.Status = status
		if s.currentWorkflowReport(task, report) {
			t.Fatalf("old %s report replaced the retry", status)
		}
		report.OutputDir = current
		if !s.currentWorkflowReport(task, report) {
			t.Fatalf("new %s report was rejected", status)
		}
		report.OutputDir = old
	}
	// CVM uses Agent attempt identity rather than local filesystem pointers.
	task.Executor = model.ExecutorCVM
	if !s.currentWorkflowReport(task, report) {
		t.Fatal("local retry gating must not change CVM behavior")
	}
}
