// Package germline implements the Octopus pkg/app.Plugin for YiJian, binding
// germline-specific models, historical idempotent migrations, AutomaticACMG
// result profile, SepiLens germline assistance, and germline routes onto the
// shared Octopus core framework.
package germline

import (
	"context"
	"fmt"
	"time"

	airuntime "github.com/SchemaBio/Octopus/pkg/ai/runtime"
	octapp "github.com/SchemaBio/Octopus/pkg/app"
	octconfig "github.com/SchemaBio/Octopus/pkg/config"
	octengine "github.com/SchemaBio/Octopus/pkg/resultengine"
	octtask "github.com/SchemaBio/Octopus/pkg/taskengine"
	"github.com/SchemaBio/YiJian/server/internal/assistance"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/database"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/resultengine"
	"github.com/SchemaBio/YiJian/server/internal/retention"
	"github.com/SchemaBio/YiJian/server/internal/router"
	"github.com/SchemaBio/YiJian/server/internal/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// CLICommands injects maintenance subcommands built in cmd/yijian-server.
type CLICommands struct {
	ExampleTemplate            octapp.CLICommand
	ResearchRetentionPreflight octapp.CLICommand
	HistoryBackfill            octapp.CLICommand
	BAMRetention               octapp.CLICommand
	ResultsParquet             octapp.CLICommand
	ResultsImport              octapp.CLICommand
	ResultsAssessment          octapp.CLICommand
}

// Plugin wires the YiJian germline domain into the Octopus unified kernel.
type Plugin struct {
	octapp.BasePlugin
	cli CLICommands
}

// NewPlugin constructs the YiJian germline plugin.
func NewPlugin(cli CLICommands) *Plugin {
	return &Plugin{cli: cli}
}

func (*Plugin) Name() string    { return "yijian" }
func (*Plugin) Product() string { return model.GermlineProduct }

func (*Plugin) ConfigDefaults() octconfig.Defaults {
	return config.GermlineDefaults()
}

func (*Plugin) Permissions() []string {
	return append([]string{}, model.BusinessPermissions...)
}

func (*Plugin) ResultProfile() octengine.DomainProfile {
	return resultengine.GermlineProfile{}
}

// TaskHooks supplies germline task hooks to the Octopus generic taskengine.
func (*Plugin) TaskHooks(_ *octapp.CoreDeps) octtask.DomainHooks {
	return germlineTaskHooks{}
}

type germlineTaskHooks struct {
	octtask.BaseHooks
}

func (germlineTaskHooks) Product() string { return model.GermlineProduct }

func (germlineTaskHooks) ResultCapabilities(template string) []string {
	t := &model.Task{Template: template}
	return t.ResultCapabilities()
}

func (p *Plugin) RegisterCLICommands(reg *octapp.CLIRegistry) {
	reg.Register("example-template", p.cli.ExampleTemplate)
	reg.Register("research-retention-preflight", p.cli.ResearchRetentionPreflight)
	reg.Register("history-backfill", p.cli.HistoryBackfill)
	reg.Register("bam-retention", p.cli.BAMRetention)
	reg.Register("results-parquet", p.cli.ResultsParquet)
	reg.Register("results-import", p.cli.ResultsImport)
	reg.Register("results-assessment", p.cli.ResultsAssessment)
}

// Models returns YiJian's germline-specific GORM models (including the extended
// tasks model with pedigree_id) to be merged with Octopus CoreModels in a
// single deduplicated AutoMigrate pass.
func (*Plugin) Models() []interface{} {
	return database.GermlineModels()
}

// PreMigrate binds the explicit *gorm.DB opened by Octopus pkg/app and executes
// pre-DDL hooks before the single deduplicated AutoMigrate pass.
func (*Plugin) PreMigrate(db *gorm.DB) error {
	return database.PreMigrateSchema(db)
}

// PostMigrate runs post-DDL schema constraints/indexes, data backfills, and SaaS retention setup.
func (*Plugin) PostMigrate(db *gorm.DB) error {
	if err := database.PostMigrateSchema(db); err != nil {
		return err
	}
	cfg := config.Load()
	if err := service.BackfillSampleParents(cfg); err != nil {
		return fmt.Errorf("failed to migrate sample parents: %w", err)
	}
	if cfg.IsSaaS() {
		if err := service.MigrateDownloadProtection(cfg); err != nil {
			return fmt.Errorf("download protection migration: %w", err)
		}
		if err := service.MigrateExampleData(cfg); err != nil {
			return fmt.Errorf("example data migration: %w", err)
		}
		if err := database.EnableSaaSRetention(); err != nil {
			return fmt.Errorf("retention initialization: %w", err)
		}
	}
	return nil
}

func (*Plugin) ConfigureAI(rt *airuntime.Runtime, deps *octapp.CoreDeps) error {
	return assistance.BindRuntime(deps.DB, rt)
}

// RegisterRoutes mounts all YiJian germline HTTP routes onto /api/v1.
func (*Plugin) RegisterRoutes(_ *gin.Engine, v1 *gin.RouterGroup, deps *octapp.CoreDeps) error {
	if deps != nil && deps.RetentionTracker != nil {
		retention.BindTracker(deps.RetentionTracker)
	}
	router.RegisterV1RoutesWithDeps(v1, deps)
	return nil
}

// StartWorkers launches all YiJian germline background workers and returns
// graceful shutdown wait callbacks.
func (*Plugin) StartWorkers(ctx context.Context, deps *octapp.CoreDeps) ([]func(), error) {
	cfg := deps.Config
	if deps.RetentionTracker != nil {
		retention.BindTracker(deps.RetentionTracker)
	}
	workerCtx, cancel := context.WithCancel(ctx)

	aiService := assistance.New(deps.DB, cfg.ExternalAuth.Enabled, cfg.Overlay.BaseURL, cfg.Overlay.SharedSecret)
	waitAI := aiService.Start(workerCtx)

	taskSvc := service.NewTaskServiceWithDeps(cfg, deps.DB, deps.TaskEngine)
	retentionSvc := service.NewRetentionService(cfg, taskSvc).WithDB(deps.DB)
	retentionSvc.Tracker = deps.RetentionTracker
	retentionSvc.AI = aiService
	retentionSvc.Start(workerCtx)
	service.NewBAMRetentionService(cfg).WithDB(deps.DB).Start(workerCtx)
	service.NewExampleDataService(cfg).WithDB(deps.DB).Start(workerCtx)
	service.StartDownloadUsageSync(workerCtx, cfg)
	waitSepiida := taskSvc.StartSepiidaSync(workerCtx, 30*time.Second)
	waitDelivery := taskSvc.StartExecutionDelivery(workerCtx)
	taskSvc.StartDataWaitSync(workerCtx, 30*time.Second)

	assetSvc := service.NewDataAssetService(cfg).WithDB(deps.DB)
	assetSvc.StartLocalFASTQWait(workerCtx, 30*time.Second)
	assetSvc.StartRetentionCleanup(workerCtx, time.Hour)

	matcher := service.NewSampleMatcher(cfg).WithDB(deps.DB)
	matcher.Start(workerCtx, time.Minute)
	scanner := service.NewDataScanner(cfg)
	scanner.Start(workerCtx)

	return []func(){
		func() {
			cancel()
			waitDelivery()
			waitSepiida()
			waitAI()

		},
	}, nil
}
