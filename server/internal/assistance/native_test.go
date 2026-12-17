package assistance

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/SchemaBio/Octopus/pkg/ai/runtime"
	"github.com/SchemaBio/Octopus/pkg/ai/secure"
	"github.com/SchemaBio/Octopus/pkg/ai/store"
	"github.com/SchemaBio/YiJian/server/internal/germlineai"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeRuntime(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AI_CANDIDATE_ENGINES", "acmg_amp_2015,cnv_gain_2020,cnv_loss_2020")
	t.Setenv("AI_HPO_KNOWLEDGE_DIR", "../../knowledge/hpo")
	key, err := secure.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg := runtime.Config{StoreDriver: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "test.db"), MasterKey: key, Enabled: true, AIOnly: true, RequireRuleApproval: true, AllowPrivateEndpoints: true, Workers: 1}
	var opts []runtime.Option
	// Optional integration target must be an empty, disposable database.
	if dsn := os.Getenv("YIJIAN_NATIVE_TEST_DSN"); dsn != "" {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var empty bool
		if err = db.QueryRow("select current_database()='yijian_native_test' and not exists(select from pg_tables where schemaname=current_schema())").Scan(&empty); err != nil || !empty {
			t.Fatal("expected empty yijian_native_test")
		}
		cipher, err := secure.New(key)
		if err != nil {
			t.Fatal(err)
		}
		pg, err := store.OpenPostgres(db, cipher)
		if err != nil {
			t.Fatal(err)
		}
		opts = append(opts, runtime.WithStore(pg))
	}
	rt, err := runtime.New(cfg, opts...)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := germlineai.New(rt)
	if err != nil {
		t.Fatal(err)
	}
	if err = rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if len(rt.Capabilities().Engines) != 4 {
		t.Fatal("missing engine")
	}
	for _, d := range rt.Capabilities().Engines {
		if d.Enabled || !d.AIAvailable || d.RulesetHash == "" {
			t.Fatalf("invalid gate %v", d)
		}
	}
	var caps map[string]any
	if _, err = srv.Call(ctx, "GET", "/v2/capabilities", "", nil, &caps); err != nil || caps["hpo_candidate_extraction_available"] != true {
		t.Fatal(err, caps)
	}
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := `{"symptoms":["眩晕"],"negated_symptoms":["头痛"],"medical_history":["高血压"],"diagnosis":[],"family_history":[],"inferred_symptoms":[]}`
		if calls.Add(1) > 1 {
			content = `{"terms":[{"hpo_id":"HP:0002321","confidence":"high","original_symptom":"眩晕","polarity":"present"},{"hpo_id":"HP:0002315","confidence":"high","original_symptom":"头痛","polarity":"present"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": content}}}})
	}))
	defer model.Close()
	if _, err = srv.Call(ctx, "PUT", "/v2/providers/hpo", "", map[string]string{"base_url": model.URL + "/v1", "model": "mock", "protocol": "openai_chat", "api_key": "synthetic"}, nil); err != nil {
		t.Fatal(err)
	}
	hpath, hpayload, err := BuildPayload(Input{Feature: "hpo", Diagnosis: "患者眩晕，无头痛，既往高血压"}, "hpo")
	if err != nil {
		t.Fatal(err)
	}
	var hresult map[string]any
	if _, err = srv.Call(ctx, "POST", hpath, "test-hpo", hpayload, &hresult); err != nil {
		t.Fatal(err)
	}
	mapped, _, err := normalizeResult("hpo", "mock", hresult, false)
	if err != nil || len(mapped.HPOTerms) != 1 || mapped.HPOTerms[0].ID != "HP:0002321" {
		t.Fatalf("HPO extraction failed: %v", err)
	}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(400) }))
	defer fake.Close()
	if _, err = srv.Call(ctx, "PUT", "/v2/providers/mock", "", map[string]string{"base_url": fake.URL + "/v1", "model": "mock", "protocol": "openai_responses", "api_key": "synthetic"}, nil); err != nil {
		t.Fatal(err)
	}
	path, payload, err := BuildPayload(Input{Feature: "acmg", Reference: "hg38", Variant: map[string]any{"chromosome": "1", "position": float64(1), "ref": "A", "alt": "G", "gene": "TEST"}}, "mock")
	if err != nil {
		t.Fatal(err)
	}
	var job map[string]string
	if _, err = srv.Call(ctx, "POST", path, "test-native", payload, &job); err != nil {
		t.Fatal(err)
	}
	if !validJobID(job["job_id"]) {
		t.Fatal("invalid job id")
	}
	for i := 0; i < 100; i++ {
		var result map[string]any
		code, err := srv.Call(ctx, "GET", "/v2/jobs/"+job["job_id"]+"/result", "", nil, &result)
		if code == 202 {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if err != nil || result["delivery_status"] != "failed" || result["settlement_eligible"] != false || result["clinical_use"] != "forbidden" {
			t.Fatalf("failed delivery must never settle %v %v", code, err)
		}
		return
	}
	t.Fatal("job timeout")
}

func TestMigrationHelpersSupportPrivateEndpointsAndLegacyUpstreams(t *testing.T) {
	t.Setenv("AI_ASSISTANCE_MASTER_KEY", "")
	t.Setenv("AI_MASTER_KEY", "fallback-master-key")
	if got := migrationMasterKey(); got != "fallback-master-key" {
		t.Fatalf("expected AI_MASTER_KEY fallback, got %q", got)
	}

	t.Setenv("AI_ALLOW_PRIVATE_ENDPOINTS", "false")
	t.Setenv("AI_ASSISTANCE_ALLOW_PRIVATE_ENDPOINTS", "true")
	if !migrationAllowPrivate() {
		t.Fatal("expected migrationAllowPrivate=true when AI_ASSISTANCE_ALLOW_PRIVATE_ENDPOINTS=true")
	}

	t.Setenv("AI_LEGACY_UPSTREAM_URL", "http://legacy-ai:18081/")
	ids := legacyUpstreamIDs()
	if len(ids) != 3 {
		t.Fatalf("expected 3 unique legacy upstream IDs, got %d", len(ids))
	}
}
