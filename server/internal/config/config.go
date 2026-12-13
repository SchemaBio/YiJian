// Package config delegates configuration loading and validation to Octopus
// pkg/config while supplying YiJian germline product defaults.
package config

import (
	"time"

	octconfig "github.com/SchemaBio/Octopus/pkg/config"
)

type (
	Config             = octconfig.Config
	ServerConfig       = octconfig.ServerConfig
	DatabaseConfig     = octconfig.DatabaseConfig
	TaskConfig         = octconfig.TaskConfig
	SepiidaConfig      = octconfig.SepiidaConfig
	ParquetConfig      = octconfig.ParquetConfig
	ResultQueryConfig  = octconfig.ResultQueryConfig
	JWTConfig          = octconfig.JWTConfig
	ExternalAuthConfig = octconfig.ExternalAuthConfig
	OverlayConfig      = octconfig.OverlayConfig
	LLMConfig          = octconfig.LLMConfig
	StorageConfig      = octconfig.StorageConfig
	ReportConfig       = octconfig.ReportConfig
	IGVConfig          = octconfig.IGVConfig
	IGVReferenceConfig = octconfig.IGVReferenceConfig
)

// GermlineDefaults returns the default runtime configuration parameters for YiJian.
func GermlineDefaults() octconfig.Defaults {
	return octconfig.Defaults{
		Product:     "germline",
		DefaultDSN:  "host=localhost user=octopus password=octopus dbname=octopus port=5432 sslmode=disable TimeZone=Asia/Shanghai",
		TemplateDir: "/home/ubuntu/schema-germline",
		JWTIssuer:   "octopus",
	}
}

func Load() *Config {
	return octconfig.Load(GermlineDefaults())
}

func GetEnv(key, defaultValue string) string      { return octconfig.GetEnv(key, defaultValue) }
func getEnv(key, defaultValue string) string      { return octconfig.GetEnv(key, defaultValue) }
func getEnvOrFile(key, def string) string         { return octconfig.GetEnvOrFile(key, def) }
func parseDuration(s string) time.Duration        { return octconfig.ParseDuration(s) }
func parseIntEnv(key string, def int) int         { return octconfig.ParseIntEnv(key, def) }
func getEnvFloat(key string, def float64) float64 { return octconfig.GetEnvFloat(key, def) }
func splitComma(s string) []string                { return octconfig.SplitComma(s) }
func loadAllowedModels(model string) []string     { return octconfig.LoadAllowedModels(model) }

func RequireSecureRuntime(mode string) error { return octconfig.RequireSecureRuntime(mode) }
func AllowSeed(mode string) error            { return octconfig.AllowSeed(mode) }
func ValidateStartup(cfg *Config) error      { return octconfig.ValidateStartup(cfg) }
