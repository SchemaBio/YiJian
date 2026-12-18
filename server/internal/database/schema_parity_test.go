package database

import (
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/SchemaBio/Octopus/pkg/coremodel"
	octdb "github.com/SchemaBio/Octopus/pkg/database"
	"github.com/SchemaBio/YiJian/server/internal/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// TestCoreModelsParityAndDeduplication ensures every shared table has one
// authoritative schema and that coremodel.CoreModels() + GermlineModels()
// deduplicate cleanly with zero conflicting column definitions.
func TestCoreModelsParityAndDeduplication(t *testing.T) {
	// Parse schemas using a dry-run postgres dialector (no live DB required).
	db, err := gorm.Open(postgres.New(postgres.Config{
		DSN: "host=localhost user=test password=test dbname=test port=5432 sslmode=disable",
	}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		// Fallback to naming strategy schema parsing without a connection.
		t.Logf("dry-run open note: %v", err)
	}

	// Verify table names of critical core models match legacy production PostgreSQL tables.
	wantTables := map[string]interface{}{
		"organization_resets":       &coremodel.OrganizationReset{},
		"c_vm_submissions":          &coremodel.CVMSubmission{},
		"c_vm_cancellations":        &coremodel.CVMCancellation{},
		"execution_outboxes":        &coremodel.ExecutionOutbox{},
		"retention_jobs":            &coremodel.RetentionJob{},
		"bam_retention_jobs":        &coremodel.BAMRetentionJob{},
		"bam_retention_events":      &coremodel.BAMRetentionEvent{},
		"users":                     &coremodel.User{},
		"projects":                  &coremodel.Project{},
		"tasks":                     &coremodel.Task{},
		"upload_jobs":               &coremodel.UploadJob{},
		"upload_files":              &coremodel.UploadFile{},
		"upload_multipart_sessions": &coremodel.UploadMultipartSession{},
		"upload_multipart_parts":    &coremodel.UploadMultipartPart{},
		"data_assets":               &coremodel.DataAsset{},
		"task_data_assets":          &coremodel.TaskDataAsset{},
	}

	namer := schema.NamingStrategy{}
	parse := func(v interface{}) *schema.Schema {
		t.Helper()
		s, err := schema.Parse(v, &sync.Map{}, namer)
		if err != nil {
			t.Fatalf("parse schema for %T: %v", v, err)
		}
		return s
	}

	for wantTable, m := range wantTables {
		s := parse(m)
		if s.Table != wantTable {
			t.Errorf("model %T resolved table %q, want %q", m, s.Table, wantTable)
		}
	}

	// Verify User schema parity (model.User has identical DB columns to coremodel.User).
	coreUser := parse(&coremodel.User{})
	localUser := parse(&model.User{})
	assertSchemaSubset(t, "users", coreUser, localUser)
	assertSchemaSubset(t, "users(reverse)", localUser, coreUser)

	// Verify Task schema parity (every coremodel.Task column exists identically on model.Task).
	coreTask := parse(&coremodel.Task{})
	localTask := parse(&model.Task{})
	assertSchemaSubset(t, "tasks", coreTask, localTask)
	if localTask.LookUpField("PedigreeID") == nil {
		t.Fatalf("expected germline model.Task to carry pedigree_id")
	}

	// Verify the 3 previously broken tables carry exact authoritative columns and NO bogus columns.
	sessSchema := parse(&coremodel.UploadMultipartSession{})
	for _, forbidden := range []string{"file_id", "total_parts"} {
		if sessSchema.LookUpField(forbidden) != nil {
			t.Errorf("upload_multipart_sessions must not define legacy-breaking column %q", forbidden)
		}
	}
	partSchema := parse(&coremodel.UploadMultipartPart{})
	if partSchema.LookUpField("session_id") != nil {
		t.Errorf("upload_multipart_parts must not define session_id (must use session_uuid)")
	}
	if partSchema.LookUpField("session_uuid") == nil || partSchema.LookUpField("updated_at") == nil {
		t.Errorf("upload_multipart_parts must define session_uuid and updated_at")
	}
	tdaSchema := parse(&coremodel.TaskDataAsset{})
	for _, forbidden := range []string{"asset_uuid", "role"} {
		if tdaSchema.LookUpField(forbidden) != nil {
			t.Errorf("task_data_assets must not define legacy-breaking column %q", forbidden)
		}
	}
	for _, required := range []string{"task_uuid", "asset_id", "input_role", "input_index"} {
		if tdaSchema.LookUpField(required) == nil {
			t.Errorf("task_data_assets missing required column %q", required)
		}
	}

	// Verify DeduplicateModels collapses tasks into a single model (model.Task).
	if db != nil {
		all := append(coremodel.CoreModels(), GermlineModels()...)
		deduped, err := octdb.DeduplicateModels(db, all)
		if err != nil {
			t.Fatalf("DeduplicateModels: %v", err)
		}
		taskCount := 0
		for _, item := range deduped {
			s := parse(item)
			if s.Table == "tasks" {
				taskCount++
				if _, ok := item.(*model.Task); !ok {
					t.Errorf("expected tasks table to resolve to *model.Task, got %T", item)
				}
			}
		}
		if taskCount != 1 {
			t.Errorf("expected exactly 1 tasks model after deduplication, got %d", taskCount)
		}
	}
}

func assertSchemaSubset(t *testing.T, label string, subset, superset *schema.Schema) {
	t.Helper()
	for _, f := range subset.Fields {
		if f.DBName == "" {
			continue
		}
		other := superset.LookUpField(f.DBName)
		if other == nil {
			t.Errorf("%s: column %q missing from superset schema", label, f.DBName)
			continue
		}
		if f.NotNull != other.NotNull {
			t.Errorf("%s: column %q NotNull mismatch: %v vs %v", label, f.DBName, f.NotNull, other.NotNull)
		}
		if f.Size != other.Size {
			t.Errorf("%s: column %q Size mismatch: %d vs %d", label, f.DBName, f.Size, other.Size)
		}
	}
}

// TestPostgres18MigrationsAndWrites verifies empty-DB install, in-place legacy
// upgrade, real GORM inserts into previously broken tables, and repeated
// migration idempotency against a live PostgreSQL 18 instance when
// YIJIAN_TEST_POSTGRES_DSN is provided.
func TestPostgres18MigrationsAndWrites(t *testing.T) {
	dsn := os.Getenv("YIJIAN_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("YIJIAN_TEST_POSTGRES_DSN not set")
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}

	// Scenario 1: Fresh empty schema -> AutoMigrateWithDB -> write all critical tables -> repeat AutoMigrateWithDB.
	t.Run("EmptyDBInstallWriteAndRepeat", func(t *testing.T) {
		schemaName := fmt.Sprintf("yijian_clean_%d", time.Now().UnixNano())
		if err := db.Exec("CREATE SCHEMA " + schemaName).Error; err != nil {
			t.Fatalf("create schema: %v", err)
		}
		defer db.Exec("DROP SCHEMA IF EXISTS " + schemaName + " CASCADE")

		sDB, err := gorm.Open(postgres.Open(dsn+" search_path="+schemaName), &gorm.Config{})
		if err != nil {
			t.Fatalf("open schema db: %v", err)
		}
		sqlDB, _ := sDB.DB()
		defer sqlDB.Close()

		if err := AutoMigrateWithDB(sDB); err != nil {
			t.Fatalf("first AutoMigrateWithDB on empty DB failed: %v", err)
		}
		// Repeat startup migration idempotency.
		if err := AutoMigrateWithDB(sDB); err != nil {
			t.Fatalf("second AutoMigrateWithDB (idempotency) failed: %v", err)
		}

		verifyCriticalWrites(t, sDB, "clean")
	})

	// Scenario 2: Simulate legacy production tables with existing rows -> in-place upgrade -> verify existing & new writes.
	t.Run("LegacyInPlaceUpgradeAndWrite", func(t *testing.T) {
		schemaName := fmt.Sprintf("yijian_legacy_%d", time.Now().UnixNano())
		if err := db.Exec("CREATE SCHEMA " + schemaName).Error; err != nil {
			t.Fatalf("create schema: %v", err)
		}
		defer db.Exec("DROP SCHEMA IF EXISTS " + schemaName + " CASCADE")

		sDB, err := gorm.Open(postgres.Open(dsn+" search_path="+schemaName), &gorm.Config{})
		if err != nil {
			t.Fatalf("open schema db: %v", err)
		}
		sqlDB, _ := sDB.DB()
		defer sqlDB.Close()

		// Seed legacy schema DDL matching pre-refactor GORM production PostgreSQL tables
		// (uniqueIndex -> idx_* unique indexes, NOT inline table UNIQUE constraints).
		legacyDDL := []string{
			`CREATE TABLE users (id bigserial primary key, permissions jsonb not null default '[]', username varchar(50) not null, password varchar(255) not null, email varchar(100) not null, name varchar(100) not null, system_role varchar(20) default 'USER', storage_folder varchar(36), is_active boolean default true, approval_status varchar(20) default 'approved', token_version bigint default 0, reset_token varchar(100), reset_token_expiry timestamptz, created_at timestamptz, updated_at timestamptz)`,
			`CREATE UNIQUE INDEX idx_users_username ON users (username)`,
			`CREATE UNIQUE INDEX idx_users_email ON users (email)`,
			`CREATE TABLE upload_multipart_sessions (id bigserial primary key, uuid varchar(36) not null, file_uuid varchar(36) not null, job_uuid varchar(36) not null, storage_key varchar(1000) not null, upload_id varchar(500) not null, part_size bigint not null, file_size bigint not null, status varchar(20) not null default 'active', created_at timestamptz, updated_at timestamptz, completed_at timestamptz)`,
			`CREATE UNIQUE INDEX idx_upload_multipart_sessions_uuid ON upload_multipart_sessions (uuid)`,
			`CREATE TABLE upload_multipart_parts (id bigserial primary key, session_uuid varchar(36) not null, part_number bigint not null, e_tag varchar(500) not null, size bigint not null, created_at timestamptz, updated_at timestamptz)`,
			`CREATE UNIQUE INDEX upload_multipart_part ON upload_multipart_parts (session_uuid, part_number)`,
			`CREATE TABLE task_data_assets (id bigserial primary key, task_uuid varchar(36) not null, asset_id bigint not null, input_role varchar(40) not null, input_index bigint not null)`,
			`CREATE UNIQUE INDEX idx_task_asset_role ON task_data_assets (task_uuid, input_role, input_index)`,
			`CREATE TABLE c_vm_submissions (request_json text default '', attempt_id varchar(36) primary key, task_uuid varchar(36), delivered boolean default false, next_retry_at timestamptz, created_at timestamptz, last_error text)`,
			`CREATE TABLE c_vm_cancellations (attempt_id varchar(36) primary key, task_uuid varchar(36), payload text, delivered boolean default false, next_retry_at timestamptz, created_at timestamptz, last_error text)`,
			`INSERT INTO users (username, password, email, name, token_version) VALUES ('legacy_admin', 'hash', 'legacy@example.com', 'Legacy Admin', 0)`,
			`INSERT INTO upload_multipart_sessions (uuid, file_uuid, job_uuid, storage_key, upload_id, part_size, file_size, status, created_at, updated_at) VALUES ('sess-legacy-1', 'file-legacy-1', 'job-legacy-1', 'k/1', 'up-1', 33554432, 67108864, 'active', NOW(), NOW())`,
			`INSERT INTO upload_multipart_parts (session_uuid, part_number, e_tag, size, created_at, updated_at) VALUES ('sess-legacy-1', 1, '"etag1"', 33554432, NOW(), NOW())`,
			`INSERT INTO task_data_assets (task_uuid, asset_id, input_role, input_index) VALUES ('task-legacy-1', 42, 'analysis_vcf', 0)`,
			`INSERT INTO c_vm_submissions (attempt_id, task_uuid, delivered, next_retry_at, created_at) VALUES ('att-legacy-1', 'task-legacy-1', false, NOW(), NOW())`,
		}
		for _, stmt := range legacyDDL {
			if err := sDB.Exec(stmt).Error; err != nil {
				t.Fatalf("seed legacy DDL (%s): %v", stmt, err)
			}
		}

		// Execute full single-pass upgrade migration (first + repeat).
		if err := AutoMigrateWithDB(sDB); err != nil {
			t.Fatalf("legacy in-place upgrade failed: %v", err)
		}
		if err := AutoMigrateWithDB(sDB); err != nil {
			t.Fatalf("second migration after legacy upgrade failed: %v", err)
		}

		// Verify legacy user token_version was migrated 0 -> 1.
		var tokenVersion int
		if err := sDB.Raw(`SELECT token_version FROM users WHERE username = 'legacy_admin'`).Scan(&tokenVersion).Error; err != nil {
			t.Fatalf("query legacy user: %v", err)
		}
		if tokenVersion != 1 {
			t.Fatalf("expected legacy token_version=1, got %d", tokenVersion)
		}

		// Verify legacy c_vm_submissions row survived in-place.
		var subCount int64
		if err := sDB.Model(&model.CVMSubmission{}).Where("attempt_id = ?", "att-legacy-1").Count(&subCount).Error; err != nil || subCount != 1 {
			t.Fatalf("expected legacy c_vm_submissions row to survive, count=%d err=%v", subCount, err)
		}

		verifyCriticalWrites(t, sDB, "upgraded")
	})
}

func verifyCriticalWrites(t *testing.T, db *gorm.DB, prefix string) {
	t.Helper()
	now := time.Now().UTC()

	u := &model.User{
		Username: prefix + "_user",
		Password: "hashed-password",
		Email:    prefix + "@example.com",
		Name:     "Test User",
	}
	if err := db.Create(u).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	job := &model.UploadJob{
		UUID:     prefix + "-job-1",
		UserID:   u.ID,
		Name:     "sample.fastq.gz",
		FileType: model.UploadFileTypeFastqPaired,
		Provider: model.UploadProviderS3,
		Status:   model.UploadJobStatusUploading,
	}
	if err := db.Create(job).Error; err != nil {
		t.Fatalf("create upload_job: %v", err)
	}

	file := &model.UploadFile{
		UUID:       prefix + "-file-1",
		JobID:      job.ID,
		JobUUID:    job.UUID,
		FileName:   "sample_R1.fastq.gz",
		StorageKey: "uploads/sample_R1.fastq.gz",
		FileSize:   128 * 1024 * 1024,
		ReadType:   model.ReadTypeRead1,
		Status:     model.FileStatusUploading,
	}
	if err := db.Create(file).Error; err != nil {
		t.Fatalf("create upload_file: %v", err)
	}

	sess := &model.UploadMultipartSession{
		UUID:       prefix + "-sess-1",
		FileUUID:   file.UUID,
		JobUUID:    job.UUID,
		StorageKey: file.StorageKey,
		UploadID:   "upload-id-xyz",
		PartSize:   model.MultipartPartSizeBytes,
		FileSize:   file.FileSize,
		Status:     "active",
	}
	if err := db.Create(sess).Error; err != nil {
		t.Fatalf("create upload_multipart_session: %v", err)
	}

	part := &model.UploadMultipartPart{
		SessionUUID: sess.UUID,
		PartNumber:  1,
		ETag:        `"etag-part-1"`,
		Size:        model.MultipartPartSizeBytes,
	}
	if err := db.Create(part).Error; err != nil {
		t.Fatalf("create upload_multipart_part: %v", err)
	}

	asset := &model.DataAsset{
		UUID:       prefix + "-asset-1",
		CreatedBy:  u.ID,
		Provider:   model.UploadProviderS3,
		StorageKey: "assets/sample.vcf.gz",
		FileName:   "sample.vcf.gz",
		ReadType:   model.ReadTypeVCF,
		Status:     model.FileStatusCompleted,
		Source:     model.DataAssetSourceUpload,
	}
	if err := db.Create(asset).Error; err != nil {
		t.Fatalf("create data_asset: %v", err)
	}

	task := &model.Task{
		ID:         prefix + "-task-1",
		UUID:       prefix + "-task-1",
		Name:       "Germline Test",
		PedigreeID: prefix + "-ped-1",
		Executor:   model.ExecutorCVM,
		InputJSON:  "{}",
		Status:     model.TaskStatusQueued,
		TenantID:   fmt.Sprintf("user:%d", u.ID),
		CreatedBy:  u.ID,
	}
	if err := db.Create(task).Error; err != nil {
		t.Fatalf("create task: %v", err)
	}

	tda := &model.TaskDataAsset{
		TaskUUID:   task.UUID,
		AssetID:    asset.ID,
		InputRole:  model.TaskAssetRoleVCF,
		InputIndex: 0,
	}
	if err := db.Create(tda).Error; err != nil {
		t.Fatalf("create task_data_asset: %v", err)
	}

	sub := &model.CVMSubmission{
		AttemptID:   prefix + "-att-1",
		TaskUUID:    task.UUID,
		RequestJSON: `{"product":"germline"}`,
		NextRetryAt: now,
	}
	if err := db.Create(sub).Error; err != nil {
		t.Fatalf("create c_vm_submission: %v", err)
	}

	cancel := &model.CVMCancellation{
		AttemptID:   prefix + "-att-1",
		TaskUUID:    task.UUID,
		Payload:     `{"reason":"user"}`,
		NextRetryAt: now,
	}
	if err := db.Create(cancel).Error; err != nil {
		t.Fatalf("create c_vm_cancellation: %v", err)
	}
}
