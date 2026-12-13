package germline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	octapp "github.com/SchemaBio/Octopus/pkg/app"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/gin-gonic/gin"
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
