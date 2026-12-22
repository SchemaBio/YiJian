package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SchemaBio/YiJian/server/internal/config"
	"github.com/SchemaBio/YiJian/server/internal/model"
)

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		t.Fatalf("gzip.NewWriterLevel: %v", err)
	}
	if _, err := zw.Write(data); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestValidateUploadJobFilesEnforcesAllowlist(t *testing.T) {
	validCases := []struct {
		name string
		req  model.UploadJobCreateRequest
	}{
		{
			name: "paired fastq both reads",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeFastqPaired,
				Files: []model.UploadFileCreateItem{
					{FileName: "sample_R1.fastq.gz", ReadType: model.ReadTypeRead1, FileSize: 100},
					{FileName: "sample_R2.fq.gz", ReadType: model.ReadTypeRead2, FileSize: 100},
				},
			},
		},
		{
			name: "paired fastq single read1",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeFastqPaired,
				Files: []model.UploadFileCreateItem{
					{FileName: "sample_R1.fastq", ReadType: model.ReadTypeRead1, FileSize: 100},
				},
			},
		},
		{
			name: "single fastq",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeFastqSingle,
				Files: []model.UploadFileCreateItem{
					{FileName: "sample.fq", ReadType: model.ReadTypeSingle, FileSize: 100},
				},
			},
		},
		{
			name: "vcf bgz",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeVCF,
				Files: []model.UploadFileCreateItem{
					{FileName: "sample.vcf.bgz", ReadType: model.ReadTypeVCF, FileSize: 100},
				},
			},
		},
		{
			name: "bed gz",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeBed,
				Files: []model.UploadFileCreateItem{
					{FileName: "panel.bed.gz", ReadType: model.ReadTypeBed, FileSize: 100},
				},
			},
		},
	}
	for _, tc := range validCases {
		t.Run("accept/"+tc.name, func(t *testing.T) {
			if err := validateUploadJobFiles(&tc.req); err != nil {
				t.Fatalf("expected valid upload job, got error: %v", err)
			}
		})
	}

	invalidCases := []struct {
		name string
		req  model.UploadJobCreateRequest
	}{
		{
			name: "other file type rejected",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeOther,
				Files: []model.UploadFileCreateItem{
					{FileName: "bomb.zip", ReadType: model.ReadTypeSingle, FileSize: 100},
				},
			},
		},
		{
			name: "zip renamed to other extension in fastq_paired",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeFastqPaired,
				Files: []model.UploadFileCreateItem{
					{FileName: "bomb.zip", ReadType: model.ReadTypeRead1, FileSize: 100},
				},
			},
		},
		{
			name: "txt in fastq_single",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeFastqSingle,
				Files: []model.UploadFileCreateItem{
					{FileName: "notes.txt", ReadType: model.ReadTypeSingle, FileSize: 100},
				},
			},
		},
		{
			name: "duplicate read1 in fastq_paired",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeFastqPaired,
				Files: []model.UploadFileCreateItem{
					{FileName: "a_R1.fastq.gz", ReadType: model.ReadTypeRead1, FileSize: 100},
					{FileName: "b_R1.fastq.gz", ReadType: model.ReadTypeRead1, FileSize: 100},
				},
			},
		},
		{
			name: "bed read type under fastq_paired",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeFastqPaired,
				Files: []model.UploadFileCreateItem{
					{FileName: "panel.fastq.gz", ReadType: model.ReadTypeBed, FileSize: 100},
				},
			},
		},
		{
			name: "oversized bed",
			req: model.UploadJobCreateRequest{
				FileType: model.UploadFileTypeBed,
				Files: []model.UploadFileCreateItem{
					{FileName: "panel.bed.gz", ReadType: model.ReadTypeBed, FileSize: maxBEDUploadBytes + 1},
				},
			},
		},
	}
	for _, tc := range invalidCases {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			if err := validateUploadJobFiles(&tc.req); err == nil {
				t.Fatalf("expected invalid upload job to be rejected: %+v", tc.req)
			}
		})
	}
}

func TestValidateUploadedContentHeader(t *testing.T) {
	validFASTQ := []byte("@read1/1\nACGTACGT\n+\nIIIIIIII\n")
	validVCF := []byte("##fileformat=VCFv4.2\n#CHROM\tPOS\tID\tREF\tALT\tQUAL\tFILTER\tINFO\tFORMAT\tS1\n1\t10\t.\tA\tG\t.\tPASS\t.\tGT\t0/1\n")
	validBED := []byte("# header\nchr1\t0\t100\n")

	if err := validateUploadedContentHeader("r1.fastq", model.ReadTypeRead1, validFASTQ); err != nil {
		t.Fatalf("plain fastq rejected: %v", err)
	}
	if err := validateUploadedContentHeader("r1.fastq.gz", model.ReadTypeRead1, gzipBytes(t, validFASTQ)); err != nil {
		t.Fatalf("gzipped fastq rejected: %v", err)
	}
	if err := validateUploadedContentHeader("sample.vcf.gz", model.ReadTypeVCF, gzipBytes(t, validVCF)); err != nil {
		t.Fatalf("gzipped vcf rejected: %v", err)
	}
	if err := validateUploadedContentHeader("panel.bed.gz", model.ReadTypeBed, gzipBytes(t, validBED)); err != nil {
		t.Fatalf("gzipped bed rejected: %v", err)
	}

	// Simulate an S3 Range=bytes=0-65535 prefix read of a multi-megabyte valid .fastq.gz.
	var largeFASTQ bytes.Buffer
	rng := rand.New(rand.NewSource(42))
	bases := "ACGT"
	quals := "!\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHI"
	for i := 0; i < 2000; i++ {
		seq := make([]byte, 150)
		q := make([]byte, 150)
		for j := range seq {
			seq[j] = bases[rng.Intn(len(bases))]
			q[j] = quals[rng.Intn(len(quals))]
		}
		fmt.Fprintf(&largeFASTQ, "@read_%06d/1\n%s\n+\n%s\n", i, seq, q)
	}
	largeGzipped := gzipBytes(t, largeFASTQ.Bytes())
	if len(largeGzipped) <= int(uploadHeaderInspectBytes) {
		t.Fatalf("fixture should exceed 64 KiB compressed, got %d bytes", len(largeGzipped))
	}
	if err := validateUploadedContentHeader("large_R1.fastq.gz", model.ReadTypeRead1, largeGzipped[:uploadHeaderInspectBytes]); err != nil {
		t.Fatalf("truncated 64 KiB prefix of valid large fastq.gz rejected: %v", err)
	}

	zipPayload := append([]byte{0x50, 0x4b, 0x03, 0x04}, []byte("fake zip bomb payload")...)
	rejectCases := []struct {
		name     string
		fileName string
		readType model.ReadType
		payload  []byte
		wantErr  error
	}{
		{"zip disguised as fastq.gz", "bomb.fastq.gz", model.ReadTypeRead1, zipPayload, ErrInvalidUploadContent},
		{"zip disguised as vcf.gz", "bomb.vcf.gz", model.ReadTypeVCF, zipPayload, ErrInvalidUploadContent},
		{"zip disguised as bed.gz", "bomb.bed.gz", model.ReadTypeBed, zipPayload, ErrInvalidUploadContent},
		{"plain text disguised as fastq.gz", "plain.fastq.gz", model.ReadTypeRead1, validFASTQ, ErrInvalidUploadContent},
		{"gzip disguised as plain fastq", "compressed.fastq", model.ReadTypeRead1, gzipBytes(t, validFASTQ), ErrInvalidUploadContent},
		{"non-fastq text", "bad.fastq", model.ReadTypeRead1, []byte("not a fastq file\n"), ErrInvalidUploadContent},
		{"non-vcf text", "bad.vcf", model.ReadTypeVCF, []byte("chr1\t10\tA\tG\n"), ErrInvalidUploadContent},
		{"binary NUL bytes in fastq", "bin.fastq", model.ReadTypeRead1, []byte("@r1\nACGT\x00\n+\nIIIII\n"), ErrInvalidUploadContent},
		{
			"valid-syntax fastq gzip bomb caught at upload header",
			"bomb.fastq.gz",
			model.ReadTypeRead1,
			gzipBytes(t, bytes.Repeat(validFASTQ, 40000)), // ~1.08 MiB uncompressed from ~2 KiB compressed (>500x)
			ErrGzipBomb,
		},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateUploadedContentHeader(tc.fileName, tc.readType, tc.payload)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestBEDAndLocalImportRejectGzipBombs(t *testing.T) {
	t.Run("BED gzip bomb stops early at warmup ratio", func(t *testing.T) {
		index := map[string]int64{"1": 1000}
		// ~5 MiB of repeated valid BED intervals compresses to ~8 KiB (>600x ratio).
		bomb := gzipBytes(t, bytes.Repeat([]byte("chr1\t0\t100\n"), 500000))
		err := validateBEDStream(context.Background(), bytes.NewReader(bomb), true, index)
		if !errors.Is(err, errBEDContent) {
			t.Fatalf("BED gzip bomb error = %v, want errBEDContent", err)
		}
	})

	t.Run("local VCF import rejects gzip bomb", func(t *testing.T) {
		root := t.TempDir()
		vcfPath := filepath.Join(root, "bomb.vcf.gz")
		var payload bytes.Buffer
		payload.WriteString("##fileformat=VCFv4.2\n#CHROM\tPOS\tID\tREF\tALT\tQUAL\tFILTER\tINFO\tFORMAT\tS1\n")
		row := []byte("1\t10\t.\tA\tG\t.\tPASS\t.\tGT\t0/1\n")
		// ~18 MiB uncompressed from ~30 KiB compressed (>500x ratio) exceeds 16 MiB warmup.
		for payload.Len() < 18<<20 {
			payload.Write(row)
		}
		if err := os.WriteFile(vcfPath, gzipBytes(t, payload.Bytes()), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := validateLocalVCF(context.Background(), root, vcfPath); err == nil || err.Error() != "local_import_integrity" {
			t.Fatalf("local VCF gzip bomb error = %v, want local_import_integrity", err)
		}
	})

	t.Run("local FASTQ pair import rejects gzip bomb", func(t *testing.T) {
		root := t.TempDir()
		r1Path := filepath.Join(root, "bomb_R1.fastq.gz")
		r2Path := filepath.Join(root, "bomb_R2.fastq.gz")
		r1Rec := []byte("@r1/1\nACGTACGTACGTACGT\n+\nIIIIIIIIIIIIIIII\n")
		r2Rec := []byte("@r1/2\nACGTACGTACGTACGT\n+\nIIIIIIIIIIIIIIII\n")
		count := (18 << 20) / len(r1Rec)
		if err := os.WriteFile(r1Path, gzipBytes(t, bytes.Repeat(r1Rec, count)), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(r2Path, gzipBytes(t, bytes.Repeat(r2Rec, count)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := validateLocalPair(context.Background(), root, r1Path, r2Path); err == nil || err.Error() != "local_import_integrity" {
			t.Fatalf("local FASTQ gzip bomb error = %v, want local_import_integrity", err)
		}
	})
}

func TestS3PresignUploadBindsContentLength(t *testing.T) {
	store, err := newS3Storage(context.Background(), config.StorageConfig{
		Provider:       "s3",
		S3Bucket:       "test-bucket",
		S3Region:       "ap-shanghai",
		S3Endpoint:     "https://cos.ap-shanghai.myqcloud.com",
		S3AccessKey:    "test-ak",
		S3SecretKey:    "test-sk",
		PresignExpiry:  10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("newS3Storage: %v", err)
	}

	singleURL, err := store.presignUpload(context.Background(), "organizations/org/uploads/fastq/paired/job/r1.fastq.gz", 123456)
	if err != nil {
		t.Fatalf("presignUpload: %v", err)
	}
	parsedSingle, err := url.Parse(singleURL)
	if err != nil {
		t.Fatalf("parse singleURL: %v", err)
	}
	if !strings.Contains(strings.ToLower(parsedSingle.Query().Get("X-Amz-SignedHeaders")), "content-length") {
		t.Fatalf("presignUpload URL did not sign content-length: %s", singleURL)
	}

	partURL, err := store.presignUploadPart(context.Background(), "organizations/org/uploads/fastq/paired/job/r1.fastq.gz", "upload-1", 1, 64<<20)
	if err != nil {
		t.Fatalf("presignUploadPart: %v", err)
	}
	parsedPart, err := url.Parse(partURL)
	if err != nil {
		t.Fatalf("parse partURL: %v", err)
	}
	if !strings.Contains(strings.ToLower(parsedPart.Query().Get("X-Amz-SignedHeaders")), "content-length") {
		t.Fatalf("presignUploadPart URL did not sign content-length: %s", partURL)
	}
}
