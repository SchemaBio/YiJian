package germline

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	octapp "github.com/SchemaBio/Octopus/pkg/app"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"github.com/SchemaBio/YiJian/server/internal/retention"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestGermlinePluginBootsOnOctopusAppKernel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	called := false
	plugin := NewPlugin(CLICommands{
		BAMRetention: func(args []string) error {
			called = true
			return nil
		},
	})
	application := octapp.New(plugin)

	if err := application.Run([]string{"yijian-server", "bam-retention"}); err != nil {
		t.Fatalf("CLI dispatch failed: %v", err)
	}
	if !called {
		t.Fatal("expected germline bam-retention CLI command to run")
	}

	cfg := config.Load()
	cfg.Server.Mode = gin.TestMode
	deps, err := application.BuildDeps(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("BuildDeps: %v", err)
	}
	if deps.Config.Product != "germline" || deps.Config.Overlay.Product != "germline" {
		t.Fatalf("expected germline product, got %q / %q", deps.Config.Product, deps.Config.Overlay.Product)
	}
	if deps.TaskEngine.Product() != "germline" {
		t.Fatalf("expected taskengine product germline, got %q", deps.TaskEngine.Product())
	}

	r, err := application.BuildRouter(deps)
	if err != nil {
		t.Fatalf("BuildRouter: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on /health, got %d", w.Code)
	}
	var payload map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &payload)
	if payload["service"] != "yijian" || payload["product"] != "germline" {
		t.Fatalf("unexpected health payload: %+v", payload)
	}
}

func TestAppRunMigrationsOnPostgres18(t *testing.T) {
	dsn := os.Getenv("YIJIAN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("YIJIAN_TEST_POSTGRES_DSN not set")
	}

	rootDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open root postgres: %v", err)
	}
	schemaName := fmt.Sprintf("yijian_app_%d", time.Now().UnixNano())
	if err := rootDB.Exec("CREATE SCHEMA " + schemaName).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	defer rootDB.Exec("DROP SCHEMA IF EXISTS " + schemaName + " CASCADE")

	db, err := gorm.Open(postgres.Open(dsn+" search_path="+schemaName), &gorm.Config{})
	if err != nil {
		t.Fatalf("open schema db: %v", err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	application := octapp.New(NewPlugin(CLICommands{}))
	if err := application.RunMigrations(db); err != nil {
		t.Fatalf("first app.RunMigrations failed: %v", err)
	}
	if err := application.RunMigrations(db); err != nil {
		t.Fatalf("second app.RunMigrations (repeat startup) failed: %v", err)
	}

	// Verify writes to the 3 previously broken tables succeed through app.RunMigrations schema.
	sess := &model.UploadMultipartSession{
		UUID:       "app-sess-1",
		FileUUID:   "app-file-1",
		JobUUID:    "app-job-1",
		StorageKey: "uploads/test.fq.gz",
		UploadID:   "up-app-1",
		PartSize:   model.MultipartPartSizeBytes,
		FileSize:   model.MultipartPartSizeBytes * 2,
		Status:     "active",
	}
	if err := db.Create(sess).Error; err != nil {
		t.Fatalf("insert upload_multipart_sessions failed: %v", err)
	}
	part := &model.UploadMultipartPart{
		SessionUUID: sess.UUID,
		PartNumber:  1,
		ETag:        `"app-etag-1"`,
		Size:        model.MultipartPartSizeBytes,
	}
	if err := db.Create(part).Error; err != nil {
		t.Fatalf("insert upload_multipart_parts failed: %v", err)
	}
	tda := &model.TaskDataAsset{
		TaskUUID:   "app-task-1",
		AssetID:    99,
		InputRole:  model.TaskAssetRoleVCF,
		InputIndex: 0,
	}
	if err := db.Create(tda).Error; err != nil {
		t.Fatalf("insert task_data_assets failed: %v", err)
	}
}

func TestSaaSRetentionStopBlocksAndDrainsHTTPRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevTracker := retention.BindTracker(nil)
	defer retention.BindTracker(prevTracker)

	plugin := NewPlugin(CLICommands{})
	application := octapp.New(plugin)
	cfg := config.Load()
	cfg.Edition = "saas"
	cfg.Server.Mode = gin.TestMode

	deps, err := application.BuildDeps(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("BuildDeps: %v", err)
	}
	r, err := application.BuildRouter(deps)
	if err != nil {
		t.Fatalf("BuildRouter: %v", err)
	}

	// Verify RegisterRoutes bound the exact same RetentionTracker instance.
	if retention.Tracker() != deps.RetentionTracker {
		t.Fatal("expected internal/retention.Tracker() to share Octopus CoreDeps.RetentionTracker")
	}

	// Mount a lightweight probe on /api/v1/tasks/:id/retention-probe to assert
	// both normal 200 -> Stop() -> 410 Gone and active request cancellation/draining.
	entered := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	r.GET("/api/v1/tasks/:id/retention-probe", func(c *gin.Context) {
		if c.Query("hold") == "1" {
			close(entered)
			<-c.Request.Context().Done()
			close(cancelled)
			<-release
		}
		c.Status(http.StatusOK)
	})

	const taskID = "task-retention-410"

	// 1. Before Stop: request succeeds with 200.
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID+"/retention-probe", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("before Stop expected 200, got %d", w1.Code)
	}

	// 2. Start an in-flight request, invoke retention.Stop() (same path used by RetentionService),
	//    and confirm the in-flight request context is cancelled and Stop waits until drained.
	inFlightDone := make(chan struct{})
	go func() {
		defer close(inFlightDone)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID+"/retention-probe?hold=1", nil))
	}()
	<-entered

	stopDone := make(chan error, 1)
	go func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		stopDone <- retention.Stop(stopCtx, taskID)
	}()

	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("expected in-flight HTTP request context to be cancelled by retention.Stop")
	}

	select {
	case err := <-stopDone:
		t.Fatalf("retention.Stop returned before in-flight request drained: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(release)
	<-inFlightDone
	if err := <-stopDone; err != nil {
		t.Fatalf("retention.Stop failed after drain: %v", err)
	}

	// 3. After Stop: new requests to the same task MUST return 410 Gone.
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID+"/retention-probe", nil))
	if w2.Code != http.StatusGone {
		t.Fatalf("after Stop expected 410 Gone, got %d", w2.Code)
	}

	// 4. Real registered YiJian task route (/api/v1/tasks/:id/progress) also returns 410 Gone before auth.
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+taskID+"/progress", nil))
	if w3.Code != http.StatusGone {
		t.Fatalf("real route after Stop expected 410 Gone, got %d", w3.Code)
	}
}
