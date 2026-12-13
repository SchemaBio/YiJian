package service

import (
	"context"
	"io"
	"time"

	octretention "github.com/SchemaBio/Octopus/pkg/retention"
	octstorage "github.com/SchemaBio/Octopus/pkg/storage"
	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/database"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type s3ObjectInfo = octstorage.ObjectInfo
type multipartPart = octstorage.MultipartPart

type s3Storage struct {
	inner         *octstorage.S3Client
	taskRetention bool
	bucket        string
	client        *s3.Client
	expiry        time.Duration
}

func newS3Storage(ctx context.Context, cfg config.StorageConfig) (*s3Storage, error) {
	var guard octstorage.RetentionGuard
	if db := database.GetDB(); db != nil {
		guard = octretention.NewGORMStorageGuard(db)
	}
	inner, err := octstorage.NewS3Client(ctx, cfg, guard)
	if err != nil {
		return nil, err
	}
	return &s3Storage{
		inner:         inner,
		taskRetention: cfg.TaskRetentionEnabled,
		bucket:        inner.Bucket(),
		client:        inner.RawClient(),
		expiry:        inner.Expiry(),
	}, nil
}

func (s *s3Storage) withTaskWrite(ctx context.Context, key string, write func() error) error {
	if !s.taskRetention {
		return write()
	}
	return octretention.NewGORMStorageGuard(database.GetDB()).WithWriteLock(ctx, key, write)
}

func capRetentionTTL(now time.Time, ttl time.Duration, deadline time.Time) (time.Duration, error) {
	return octstorage.CapRetentionTTL(now, ttl, deadline)
}

func (s *s3Storage) presignUpload(ctx context.Context, key string) (string, error) {
	return s.inner.PresignUpload(ctx, key)
}

func (s *s3Storage) createMultipartUnchecked(ctx context.Context, key, contentType string) (string, error) {
	return s.inner.CreateMultipartUnchecked(ctx, key, contentType)
}

func (s *s3Storage) createMultipart(ctx context.Context, key, contentType string) (string, error) {
	return s.inner.CreateMultipart(ctx, key, contentType)
}

func (s *s3Storage) presignUploadPart(ctx context.Context, key, uploadID string, partNumber int) (string, error) {
	return s.inner.PresignUploadPart(ctx, key, uploadID, partNumber)
}

func (s *s3Storage) completeMultipartUnchecked(ctx context.Context, key, uploadID string, parts []multipartPart) error {
	return s.inner.CompleteMultipartUnchecked(ctx, key, uploadID, parts)
}

func (s *s3Storage) completeMultipart(ctx context.Context, key, uploadID string, parts []multipartPart) error {
	return s.inner.CompleteMultipart(ctx, key, uploadID, parts)
}

func (s *s3Storage) abortMultipart(ctx context.Context, key, uploadID string) error {
	return s.inner.AbortMultipart(ctx, key, uploadID)
}

func (s *s3Storage) putUnchecked(ctx context.Context, key, contentType string, body []byte) error {
	return s.inner.PutUnchecked(ctx, key, contentType, body)
}

func (s *s3Storage) put(ctx context.Context, key, contentType string, body []byte) error {
	return s.inner.Put(ctx, key, contentType, body)
}

func (s *s3Storage) putReaderUnchecked(ctx context.Context, key, contentType string, body io.Reader, size int64) error {
	return s.inner.PutReaderUnchecked(ctx, key, contentType, body, size)
}

func (s *s3Storage) putReader(ctx context.Context, key, contentType string, body io.Reader, size int64) error {
	return s.inner.PutReader(ctx, key, contentType, body, size)
}

func (s *s3Storage) presignDownload(ctx context.Context, key, filename string) (string, error) {
	return s.inner.PresignDownload(ctx, key, filename)
}

func (s *s3Storage) presignDownloadWithExpiry(ctx context.Context, key, filename string, expiry time.Duration) (string, error) {
	return s.inner.PresignDownloadWithExpiry(ctx, key, filename, expiry)
}

func (s *s3Storage) presignRead(ctx context.Context, key string, expiry time.Duration) (string, error) {
	return s.inner.PresignRead(ctx, key, expiry)
}

func (s *s3Storage) stat(ctx context.Context, key string) (int64, error) {
	return s.inner.Stat(ctx, key)
}

func (s *s3Storage) delete(ctx context.Context, key string) error {
	return s.inner.Delete(ctx, key)
}

func (s *s3Storage) open(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.inner.Open(ctx, key)
}

func (s *s3Storage) list(ctx context.Context, prefix string) ([]s3ObjectInfo, error) {
	return s.inner.List(ctx, prefix)
}
