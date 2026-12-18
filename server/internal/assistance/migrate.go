package assistance

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"github.com/SchemaBio/Octopus/pkg/ai/secure"
	"github.com/SchemaBio/Octopus/pkg/ai/store"
	"github.com/SchemaBio/YiJian/server/internal/germlineai"
	_ "github.com/jackc/pgx/v5/stdlib"
	"os"
	"strings"
	"time"
)

func migrationMasterKey() string {
	if k := readSecret("AI_ASSISTANCE_MASTER_KEY"); k != "" {
		return k
	}
	return readSecret("AI_MASTER_KEY")
}

func migrationAllowPrivate() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("AI_ALLOW_PRIVATE_ENDPOINTS")), "true") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("AI_ASSISTANCE_ALLOW_PRIVATE_ENDPOINTS")), "true")
}

func legacyUpstreamIDs() []string {
	urls := []string{"http://sepilens:8080", "http://127.0.0.1:18081"}
	if extra := strings.TrimRight(strings.TrimSpace(os.Getenv("AI_LEGACY_UPSTREAM_URL")), "/"); extra != "" {
		urls = append(urls, extra)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(urls))
	for _, u := range urls {
		if seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, fmt.Sprintf("%x", sha256.Sum256([]byte(u))))
	}
	return out
}

// MigrateLegacyAI consumes a consistent offline SQLite backup. No legacy job
// may be picked up by the new workers while it is still owned by the old queue.
func MigrateLegacyAI(ctx context.Context, path string) error {
	if f, err := os.Stat(path); err != nil || !f.Mode().IsRegular() || f.Size() == 0 {
		return errors.New("nonempty SQLite backup required")
	}
	key, err := secure.New(migrationMasterKey())
	if err != nil {
		return err
	}
	src, err := store.OpenSQLite(path, key)
	if err != nil {
		return err
	}
	defer src.Close()
	db, err := sql.Open("pgx", os.Getenv("DB_DSN"))
	if err != nil {
		return err
	}
	defer db.Close()
	dst, err := store.OpenPostgres(db, key)
	if err != nil {
		return err
	}
	var n int
	if err = src.DB().QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE status IN ('queued','running')").Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return errors.New("drain legacy jobs before migration")
	}
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM ai_assistance_requests WHERE state IN ('queued','running','submitting','hpo_running')").Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return errors.New("drain assistance requests before migration")
	}
	summary, err := store.MigrateSQLiteToStore(ctx, src, dst, time.Time{})
	if err != nil {
		return err
	}
	fmt.Printf("Copied %+v\n", summary)
	rows, err := src.DB().QueryContext(ctx, "SELECT tenant_id,profile_id,version,config FROM provider_profiles")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tenant, id, ciphertext, enc string
		var version int
		if err = rows.Scan(&tenant, &id, &version, &ciphertext); err != nil {
			return err
		}
		if tenant != germlineai.Tenant() {
			return errors.New("unexpected service tenant")
		}
		if err = db.QueryRowContext(ctx, "SELECT config FROM ai_provider_profiles WHERE tenant_id=$1 AND profile_id=$2 AND version=$3", tenant, id, version).Scan(&enc); err != nil {
			return err
		}
		binding := tenant + ":" + id + ":profile"
		old, e1 := key.Open(ciphertext, binding)
		newValue, e2 := key.Open(enc, binding)
		if e1 != nil || e2 != nil || old != newValue {
			return errors.New("encrypted profile mismatch")
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, table := range []string{"jobs", "job_events", "work_inputs", "reviews", "evidence_snapshots", "audit_versions", "profile_deleted", "provider_profiles"} {
		var a, b int
		if err = src.DB().QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&a); err != nil {
			return err
		}
		if err = db.QueryRowContext(ctx, "SELECT count(*) FROM ai_"+table).Scan(&b); err != nil {
			return err
		}
		if a != b {
			return fmt.Errorf("row count mismatch for %s", table)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	newID := fmt.Sprintf("%x", sha256.Sum256([]byte("octopus:ai:germline")))
	for _, oldID := range legacyUpstreamIDs() {
		for _, table := range []string{"ai_assistance_profiles", "ai_assistance_settings", "ai_assistance_requests"} {
			if _, err = tx.ExecContext(ctx, "UPDATE "+table+" SET upstream_id=$1 WHERE upstream_id=$2", newID, oldID); err != nil {
				return err
			}
		}
	}
	var profile string
	err = tx.QueryRowContext(ctx, "SELECT profile_id FROM ai_assistance_settings WHERE configured=true AND upstream_id=$1", newID).Scan(&profile)
	if err == nil {
		_, err = dst.GetProfile(ctx, germlineai.Tenant(), profile, 0, migrationAllowPrivate())
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return tx.Commit()
}
