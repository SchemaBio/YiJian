package service

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/SchemaBio/YiJian/server/internal/model"
)

var (
	// ErrInvalidUploadContent marks user-supplied files that fail format,
	// magic-byte, or bomb-expansion checks so HTTP handlers can return 400.
	ErrInvalidUploadContent = errors.New("invalid upload file content")
	// ErrGzipBomb indicates a compressed stream exceeded the safe expansion ratio.
	ErrGzipBomb = fmt.Errorf("%w: compressed stream exceeded safe expansion ratio", ErrInvalidUploadContent)
	// ErrDecompressedSizeLimit indicates a compressed stream exceeded the maximum decompressed bytes.
	ErrDecompressedSizeLimit = fmt.Errorf("%w: decompressed stream exceeded size limit", ErrInvalidUploadContent)
)

const (
	uploadHeaderInspectBytes        int64 = 64 << 10  // 64 KiB raw prefix read
	uploadHeaderMaxProbeBytes       int64 = 1 << 20   // 1 MiB max probe decompression
	uploadHeaderProbeRatioWarmup    int64 = 512 << 10 // 512 KiB warmup before ratio check
	defaultGzipMaxExpansionRatio    int64 = 100
	bedGzipRatioWarmupBytes         int64 = 4 << 20   // 4 MiB warmup for BED
	bedMaxDecompressedBytes         int64 = 256 << 20 // 256 MiB hard cap for BED
	localImportGzipRatioWarmupBytes int64 = 16 << 20  // 16 MiB warmup for local FASTQ/VCF
	localVCFMaxDecompressedBytes    int64 = 64 << 30  // 64 GiB hard cap for local VCF
	localFASTQMaxDecompressedBytes  int64 = 512 << 30 // 512 GiB hard cap for local FASTQ
)

func isFASTQFilename(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(lower, ".fastq") || strings.HasSuffix(lower, ".fq") ||
		strings.HasSuffix(lower, ".fastq.gz") || strings.HasSuffix(lower, ".fq.gz")
}

func isBEDFilename(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(lower, ".bed") || strings.HasSuffix(lower, ".bed.gz")
}

func isGzipFilename(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(lower, ".gz") || strings.HasSuffix(lower, ".bgz")
}

// validateUploadJobFiles enforces an explicit file_type, read_type, and
// filename-extension allowlist at job creation time.
func validateUploadJobFiles(req *model.UploadJobCreateRequest) error {
	if req == nil || len(req.Files) == 0 {
		return fmt.Errorf("at least one file is required")
	}
	switch req.FileType {
	case model.UploadFileTypeVCF:
		if len(req.Files) != 1 || req.Files[0].ReadType != model.ReadTypeVCF || !isVCFFilename(req.Files[0].FileName) {
			return fmt.Errorf("VCF upload requires exactly one .vcf/.vcf.gz/.vcf.bgz file")
		}
	case model.UploadFileTypeBed:
		if len(req.Files) != 1 || req.Files[0].ReadType != model.ReadTypeBed {
			return fmt.Errorf("a BED upload must contain exactly one bed file")
		}
		if !isBEDFilename(req.Files[0].FileName) {
			return fmt.Errorf("BED file must use .bed or .bed.gz extension")
		}
		if req.Files[0].FileSize > maxBEDUploadBytes {
			return fmt.Errorf("BED file exceeds maximum size of 20 MB")
		}
	case model.UploadFileTypeFastqPaired:
		if len(req.Files) > 2 {
			return fmt.Errorf("paired FASTQ upload accepts at most two files (read1 and read2)")
		}
		seen := make(map[model.ReadType]bool, len(req.Files))
		for _, f := range req.Files {
			if f.ReadType != model.ReadTypeRead1 && f.ReadType != model.ReadTypeRead2 {
				return fmt.Errorf("paired FASTQ upload only accepts read1 and read2 files")
			}
			if seen[f.ReadType] {
				return fmt.Errorf("duplicate %s file in paired FASTQ upload", f.ReadType)
			}
			seen[f.ReadType] = true
			if !isFASTQFilename(f.FileName) {
				return fmt.Errorf("FASTQ file %s must use .fastq, .fq, .fastq.gz, or .fq.gz extension", f.FileName)
			}
		}
	case model.UploadFileTypeFastqSingle:
		if len(req.Files) != 1 || req.Files[0].ReadType != model.ReadTypeSingle {
			return fmt.Errorf("single-end FASTQ upload requires exactly one single file")
		}
		if !isFASTQFilename(req.Files[0].FileName) {
			return fmt.Errorf("FASTQ file %s must use .fastq, .fq, .fastq.gz, or .fq.gz extension", req.Files[0].FileName)
		}
	default:
		return fmt.Errorf("unsupported file_type %q", req.FileType)
	}
	return nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// guardedGzipReader wraps a gzip.Reader to bound total decompressed output
// and abort streams with bomb-like compression expansion ratios.
type guardedGzipReader struct {
	gz           *gzip.Reader
	compressed   *countingReader
	decompressed int64
	maxBytes     int64
	ratioWarmup  int64
	maxRatio     int64
	abortErr     error
}

func newGuardedGzipReader(r io.Reader, maxBytes, ratioWarmup, maxRatio int64) (*guardedGzipReader, error) {
	cr := &countingReader{r: r}
	gz, err := gzip.NewReader(cr)
	if err != nil {
		return nil, err
	}
	return &guardedGzipReader{
		gz:          gz,
		compressed:  cr,
		maxBytes:    maxBytes,
		ratioWarmup: ratioWarmup,
		maxRatio:    maxRatio,
	}, nil
}

func (g *guardedGzipReader) Read(p []byte) (int, error) {
	if g.abortErr != nil {
		return 0, g.abortErr
	}
	n, err := g.gz.Read(p)
	if n > 0 {
		g.decompressed += int64(n)
		if g.maxBytes > 0 && g.decompressed > g.maxBytes {
			g.abortErr = ErrDecompressedSizeLimit
			return 0, g.abortErr
		}
		if g.maxRatio > 0 && g.decompressed >= g.ratioWarmup {
			comp := g.compressed.n
			if comp < 1 {
				comp = 1
			}
			if g.decompressed/g.maxRatio > comp {
				g.abortErr = ErrGzipBomb
				return 0, g.abortErr
			}
		}
	}
	return n, err
}

func (g *guardedGzipReader) Err() error {
	if g == nil {
		return nil
	}
	return g.abortErr
}

func (g *guardedGzipReader) Close() error {
	return g.gz.Close()
}

type disallowedSignature struct {
	label  string
	prefix []byte
}

var disallowedUploadSignatures = []disallowedSignature{
	{label: "ZIP archive", prefix: []byte{0x50, 0x4b, 0x03, 0x04}},
	{label: "ZIP archive", prefix: []byte{0x50, 0x4b, 0x05, 0x06}},
	{label: "ZIP archive", prefix: []byte{0x50, 0x4b, 0x07, 0x08}},
	{label: "RAR archive", prefix: []byte{0x52, 0x61, 0x72, 0x21, 0x1a, 0x07}},
	{label: "7z archive", prefix: []byte{0x37, 0x7a, 0xbc, 0xaf, 0x27, 0x1c}},
	{label: "bzip2 archive", prefix: []byte{0x42, 0x5a, 0x68}},
	{label: "XZ archive", prefix: []byte{0xfd, 0x37, 0x7a, 0x58, 0x5a, 0x00}},
	{label: "PDF document", prefix: []byte("%PDF-")},
	{label: "ELF binary", prefix: []byte{0x7f, 'E', 'L', 'F'}},
	{label: "Windows executable", prefix: []byte{'M', 'Z'}},
}

// validateUploadedLocalFile reads up to uploadHeaderInspectBytes from a local
// file and verifies magic bytes, gzip integrity/expansion, and format header.
func validateUploadedLocalFile(filePath, fileName string, readType model.ReadType) error {
	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open uploaded file for validation: %w", err)
	}
	defer f.Close()
	prefix, err := io.ReadAll(io.LimitReader(f, uploadHeaderInspectBytes))
	if err != nil {
		return fmt.Errorf("read uploaded file header: %w", err)
	}
	return validateUploadedContentHeader(fileName, readType, prefix)
}

// validateUploadedContentHeader performs a bounded, fast inspection of the
// uploaded file prefix (<= 64 KiB) to block ZIP archives, mislabeled binaries,
// malformed gzip streams, small gzip bombs, and non-matching text headers.
func validateUploadedContentHeader(fileName string, readType model.ReadType, prefix []byte) error {
	if len(prefix) == 0 {
		return fmt.Errorf("%w: uploaded file is empty", ErrInvalidUploadContent)
	}
	for _, sig := range disallowedUploadSignatures {
		if bytes.HasPrefix(prefix, sig.prefix) {
			return fmt.Errorf("%w: %s is not allowed", ErrInvalidUploadContent, sig.label)
		}
	}

	expectGzip := isGzipFilename(fileName)
	hasGzipMagic := len(prefix) >= 2 && prefix[0] == 0x1f && prefix[1] == 0x8b
	if expectGzip && !hasGzipMagic {
		return fmt.Errorf("%w: file extension indicates gzip compression, but content is not a valid gzip stream", ErrInvalidUploadContent)
	}
	if !expectGzip && hasGzipMagic {
		return fmt.Errorf("%w: uncompressed file extension does not match gzip-compressed content", ErrInvalidUploadContent)
	}

	sample := prefix
	if hasGzipMagic {
		var err error
		sample, err = inspectGzipPrefix(prefix)
		if err != nil {
			return err
		}
	}
	if len(sample) == 0 {
		return fmt.Errorf("%w: file has no readable content", ErrInvalidUploadContent)
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return fmt.Errorf("%w: binary content is not allowed", ErrInvalidUploadContent)
	}

	switch readType {
	case model.ReadTypeRead1, model.ReadTypeRead2, model.ReadTypeSingle:
		return validateFASTQHeaderSample(sample)
	case model.ReadTypeVCF:
		return validateVCFHeaderSample(sample)
	case model.ReadTypeBed:
		return validateBEDHeaderSample(sample)
	default:
		return fmt.Errorf("%w: unsupported read type %q", ErrInvalidUploadContent, readType)
	}
}

func inspectGzipPrefix(prefix []byte) ([]byte, error) {
	gr, err := newGuardedGzipReader(bytes.NewReader(prefix), uploadHeaderMaxProbeBytes, uploadHeaderProbeRatioWarmup, defaultGzipMaxExpansionRatio)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid gzip header", ErrInvalidUploadContent)
	}
	defer gr.Close()

	var sample bytes.Buffer
	buf := make([]byte, 32<<10)
	var total int64
	for total < uploadHeaderMaxProbeBytes {
		toRead := len(buf)
		if rem := uploadHeaderMaxProbeBytes - total; int64(toRead) > rem {
			toRead = int(rem)
		}
		n, readErr := gr.Read(buf[:toRead])
		if n > 0 {
			total += int64(n)
			if int64(sample.Len()) < uploadHeaderInspectBytes {
				keep := int(uploadHeaderInspectBytes) - sample.Len()
				if n < keep {
					keep = n
				}
				sample.Write(buf[:keep])
			}
		}
		if readErr != nil {
			if errors.Is(readErr, ErrGzipBomb) || errors.Is(readErr, ErrDecompressedSizeLimit) {
				return nil, readErr
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
			// A 64 KiB prefix truncated mid-stream of a larger valid .gz file
			// legitimately yields io.ErrUnexpectedEOF after producing decompressed bytes.
			if errors.Is(readErr, io.ErrUnexpectedEOF) && len(prefix) == int(uploadHeaderInspectBytes) && sample.Len() > 0 {
				break
			}
			return nil, fmt.Errorf("%w: corrupted gzip stream", ErrInvalidUploadContent)
		}
	}
	if sample.Len() == 0 {
		return nil, fmt.Errorf("%w: empty gzip stream", ErrInvalidUploadContent)
	}
	return sample.Bytes(), nil
}

func isValidFASTQBases(line string) bool {
	if len(line) == 0 {
		return false
	}
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case 'A', 'C', 'G', 'T', 'U', 'N', 'R', 'Y', 'S', 'W', 'K', 'M', 'B', 'D', 'H', 'V',
			'a', 'c', 'g', 't', 'u', 'n', 'r', 'y', 's', 'w', 'k', 'm', 'b', 'd', 'h', 'v':
		default:
			return false
		}
	}
	return true
}

func validateFASTQHeaderSample(sample []byte) error {
	if len(sample) < 2 || sample[0] != '@' {
		return fmt.Errorf("%w: FASTQ file must start with '@' header line", ErrInvalidUploadContent)
	}
	lines, complete := splitSampleLines(sample, 4)
	if len(lines) == 0 || len(lines[0]) < 2 || lines[0][0] != '@' {
		return fmt.Errorf("%w: invalid FASTQ header line", ErrInvalidUploadContent)
	}
	if len(lines) >= 2 && (complete[1] || len(lines[1]) > 0) {
		if !isValidFASTQBases(lines[1]) {
			return fmt.Errorf("%w: invalid FASTQ sequence line", ErrInvalidUploadContent)
		}
	}
	if len(lines) >= 3 && (complete[2] || len(lines[2]) > 0) {
		if len(lines[2]) == 0 || lines[2][0] != '+' {
			return fmt.Errorf("%w: invalid FASTQ separator line", ErrInvalidUploadContent)
		}
	}
	if len(lines) >= 4 && complete[3] {
		if len(lines[3]) != len(lines[1]) {
			return fmt.Errorf("%w: FASTQ quality length does not match sequence length", ErrInvalidUploadContent)
		}
		for i := 0; i < len(lines[3]); i++ {
			if lines[3][i] < 33 || lines[3][i] > 126 {
				return fmt.Errorf("%w: invalid FASTQ quality score", ErrInvalidUploadContent)
			}
		}
	}
	return nil
}

func validateVCFHeaderSample(sample []byte) error {
	lines, _ := splitSampleLines(sample, 1)
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "##fileformat=VCFv") {
		return fmt.Errorf("%w: VCF file must begin with ##fileformat=VCFv header", ErrInvalidUploadContent)
	}
	return nil
}

func validateBEDHeaderSample(sample []byte) error {
	scanner := bufio.NewScanner(bytes.NewReader(sample))
	scanner.Buffer(make([]byte, 4096), int(uploadHeaderInspectBytes))
	hasCompleteTrailingNewline := bytes.HasSuffix(sample, []byte("\n"))
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if len(lines) == 0 {
		return fmt.Errorf("%w: empty BED file", ErrInvalidUploadContent)
	}
	limit := len(lines)
	if !hasCompleteTrailingNewline && len(sample) == int(uploadHeaderInspectBytes) && limit > 0 {
		// Last line may be truncated at the 64 KiB boundary; skip validating it.
		limit--
	}
	for i := 0; i < limit; i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") || line == "track" || strings.HasPrefix(line, "track ") || line == "browser" || strings.HasPrefix(line, "browser ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			return fmt.Errorf("%w: BED record requires at least 3 columns", ErrInvalidUploadContent)
		}
		start, e1 := strconv.ParseInt(fields[1], 10, 64)
		end, e2 := strconv.ParseInt(fields[2], 10, 64)
		if e1 != nil || e2 != nil || start < 0 || end < start {
			return fmt.Errorf("%w: invalid BED coordinates", ErrInvalidUploadContent)
		}
		return nil
	}
	return nil
}

func splitSampleLines(sample []byte, maxLines int) ([]string, []bool) {
	lines := make([]string, 0, maxLines)
	complete := make([]bool, 0, maxLines)
	rest := sample
	for len(rest) > 0 && len(lines) < maxLines {
		idx := bytes.IndexByte(rest, '\n')
		if idx < 0 {
			lines = append(lines, strings.TrimSuffix(string(rest), "\r"))
			complete = append(complete, false)
			break
		}
		lines = append(lines, strings.TrimSuffix(string(rest[:idx]), "\r"))
		complete = append(complete, true)
		rest = rest[idx+1:]
	}
	return lines, complete
}
