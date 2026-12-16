package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/SchemaBio/YiJian/server/internal/assistance"
	"net"
	"net/http"
	"os"
	"time"

	octapp "github.com/SchemaBio/Octopus/pkg/app"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/germline"
	"github.com/SchemaBio/YiJian/server/internal/service"
)

const (
	serverReadHeaderTimeout = octapp.DefaultReadHeaderTimeout
	serverIdleTimeout       = octapp.DefaultIdleTimeout
	serverShutdownTimeout   = octapp.DefaultShutdownTimeout
	serverMaxHeaderBytes    = octapp.DefaultMaxHeaderBytes
	serverRequestTimeout    = octapp.DefaultRequestTimeout
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "migrate-legacy-ai" {
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: migrate-legacy-ai <offline SQLite copy>")
			os.Exit(2)
		}
		if err := assistance.MigrateLegacyAI(context.Background(), os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	plugin := germline.NewPlugin(germline.CLICommands{
		ExampleTemplate:            runExampleTemplateCommand,
		ResearchRetentionPreflight: runResearchRetentionPreflight,
		HistoryBackfill:            runHistoryBackfill,
		BAMRetention:               runBAMRetentionCommand,
		ResultsParquet:             runResultsParquetCommand,
		ResultsImport:              runResultsImportCommand,
		ResultsAssessment:          runResultsAssessmentCommand,
	})
	if err := octapp.New(plugin).Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: %v\n", err)
		os.Exit(1)
	}
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return octapp.NewHTTPServer(addr, handler)
}

func serveHTTPServer(ctx context.Context, server *http.Server, listener net.Listener) error {
	return octapp.ServeHTTPServer(ctx, server, listener)
}

// loadManagedStorage is used by CLI maintenance commands to load applied SaaS COS credentials.
func loadManagedStorage(cfg *config.Config) error {
	if !cfg.IsSaaS() || os.Getenv("SAAS_MANAGED_STORAGE") != "true" {
		return nil
	}
	overlay := service.NewOverlayClient(cfg.Overlay)
	if overlay == nil {
		return errors.New("managed storage requires the SaaS overlay")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return overlay.LoadManagedStorage(ctx, &cfg.Storage)
}
