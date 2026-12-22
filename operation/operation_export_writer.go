package operation

import (
	"archive/tar"
	"archive/zip"
	"cmp"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/mclucy/lucy/internal/importpack"
)

// ExportResult reports the reviewed plan and the number of archive bytes
// written. Callers that publish the archive to a file can set Output.
type ExportResult struct {
	Plan    *ExportPlan `json:"plan"`
	Written int64       `json:"written"`
	Output  string      `json:"output,omitempty"`
}

// Entries and Bytes describe the payload after index.json, not the index itself.
type projectIndex struct {
	Format   string   `json:"format"`
	Name     string   `json:"name"`
	Packages int      `json:"packages"`
	Tracked  int      `json:"tracked"`
	Worlds   []string `json:"worlds"`
	Entries  int      `json:"entries"`
	Bytes    int64    `json:"bytes"`
}

// Export writes a plan returned by PlanExport without closing dst. It refuses
// sensitive content and checks the workspace again after the final archive
// bytes have been written. Discard the output on any error.
func (s *Service) Export(ctx context.Context, plan *ExportPlan, dst io.Writer) (*ExportResult, error) {
	if plan == nil || dst == nil {
		return nil, errors.New("export requires a plan and destination")
	}
	if len(plan.Sensitive) > 0 {
		return nil, errors.New("export contains sensitive files; exclude or replace them before exporting")
	}
	if err := plan.check(ctx); err != nil {
		return nil, err
	}
	out := &exportOutput{ctx: ctx, dst: dst}
	if err := plan.writeArchive(ctx, out); err != nil {
		return nil, fmt.Errorf("write %s archive: %w", plan.Format, err)
	}
	if err := plan.check(ctx); err != nil {
		return nil, err
	}
	return &ExportResult{Plan: plan, Written: out.written}, nil
}

// Count the compressed stream, including buffered writes made during Close.
type exportOutput struct {
	ctx     context.Context
	dst     io.Writer
	written int64
	limit   int64
}

func (w *exportOutput) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if w.limit > 0 && int64(len(p)) > w.limit-w.written {
		return 0, fmt.Errorf("compressed project exceeds the %d byte import limit", w.limit)
	}
	// Do not expose unused capacity from another export's encoder buffer.
	n, err := w.dst.Write(p[:len(p):len(p)])
	w.written += int64(n)
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}

type exportArchive struct {
	root *os.Root
	zip  *zip.Writer
	tar  *tar.Writer
	buf  []byte
}

// Retain at most one idle encoder. Concurrent exports take exclusive ownership
// or allocate their own, without waiting for another destination to drain.
var idleProjectEncoder atomic.Pointer[zstd.Encoder]

func acquireProjectEncoder(dst io.Writer) (*zstd.Encoder, error) {
	if enc := idleProjectEncoder.Swap(nil); enc != nil {
		enc.Reset(dst)
		return enc, nil
	}
	return zstd.NewWriter(
		dst,
		zstd.WithEncoderConcurrency(1),
		zstd.WithEncoderCRC(true),
		zstd.WithEncoderLevel(zstd.SpeedFastest),
		zstd.WithWindowSize(1<<20),
	)
}

func (p *ExportPlan) writeArchive(ctx context.Context, out *exportOutput) (resultErr error) {
	root, err := os.OpenRoot(p.root)
	if err != nil {
		return err
	}
	defer func() { resultErr = cmp.Or(resultErr, root.Close()) }()
	a := exportArchive{root: root}
	switch p.Format {
	case "zip":
		a.zip = zip.NewWriter(out)
		defer func() { resultErr = cmp.Or(resultErr, a.zip.Close()) }()
		// Java's ZipInputStream requires Deflate for entries with data descriptors.
		// zip.Writer closes each entry before opening the next, so reuse one encoder.
		var enc *flate.Writer
		a.zip.RegisterCompressor(zip.Deflate, func(dst io.Writer) (io.WriteCloser, error) {
			if enc == nil {
				var err error
				enc, err = flate.NewWriter(dst, flate.BestSpeed)
				return enc, err
			}
			enc.Reset(dst)
			return enc, nil
		})
	case "lucy":
		out.limit = importpack.MaxSourceBytes
		enc, err := acquireProjectEncoder(out)
		if err != nil {
			return err
		}
		a.tar = tar.NewWriter(enc)
		defer func() {
			resultErr = cmp.Or(resultErr, a.tar.Close(), enc.Close())
			enc.Reset(nil) // Detach the destination, context and any write error.
			if resultErr == nil {
				idleProjectEncoder.Store(enc)
			}
		}()
	case "tar.gz":
		compressed, err := gzip.NewWriterLevel(out, gzip.BestSpeed)
		if err != nil {
			return err
		}
		a.tar = tar.NewWriter(compressed)
		defer func() { resultErr = cmp.Or(resultErr, a.tar.Close(), compressed.Close()) }()
	default:
		return fmt.Errorf("unsupported export format %q", p.Format)
	}
	if p.Format == "lucy" {
		index, err := json.Marshal(projectIndex{
			Format: "lucy", Name: p.Name, Packages: p.Packages, Tracked: p.Tracked,
			Worlds: p.Worlds, Entries: len(p.entries), Bytes: p.Bytes,
		})
		if err != nil {
			return err
		}
		if len(index) > projectMaxMetadataBytes {
			return errors.New("project index exceeds the import metadata limit")
		}
		if err := a.writeBytes("index.json", index, "", 0o644); err != nil {
			return fmt.Errorf("write index.json: %w", err)
		}
	}
	for i := range p.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := &p.entries[i]
		mode := fs.FileMode(0o644)
		if e.info != nil {
			mode |= e.info.Mode() & 0o111
		}
		if err := a.writeEntry(ctx, e, mode); err != nil {
			return fmt.Errorf("export %q: %w", e.path, err)
		}
	}
	return ctx.Err()
}

func (a *exportArchive) create(name string, size int64, mode fs.FileMode) (io.Writer, error) {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") {
		return nil, fmt.Errorf("unsafe archive path %q", name)
	}
	if a.zip != nil {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(mode)
		h.Modified = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
		return a.zip.CreateHeader(h)
	}
	err := a.tar.WriteHeader(&tar.Header{
		Name: name, Typeflag: tar.TypeReg, Mode: int64(mode), Size: size, Format: tar.FormatPAX,
	})
	return a.tar, err
}

func (a *exportArchive) writeBytes(name string, data []byte, expected string, mode fs.FileMode) error {
	if expected != "" {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != expected {
			return errors.New("content does not match the planned SHA-256")
		}
	}
	dst, err := a.create(name, int64(len(data)), mode)
	if err != nil {
		return err
	}
	_, err = dst.Write(data)
	return err
}

func (a *exportArchive) writeEntry(ctx context.Context, e *exportEntry, mode fs.FileMode) (resultErr error) {
	if e.source == "" {
		return a.writeBytes(e.path, e.data, e.hash, mode)
	}
	// Verify reviewed text before sending any of it to a caller-owned stream.
	size := e.size()
	if e.hash != "" && size <= importMetadataMaxBytes {
		data, err := readReviewedEntry(a.root, *e, a.buffer(size))
		if err != nil {
			return err
		}
		return a.writeBytes(e.path, data, "", mode)
	}
	file, err := openExportEntry(a.root, *e)
	if err != nil {
		return err
	}
	defer func() { resultErr = cmp.Or(resultErr, file.Close()) }()

	dst, err := a.create(e.path, size, mode)
	if err != nil {
		return err
	}
	var digest hash.Hash
	if e.hash != "" {
		digest = sha256.New()
		dst = io.MultiWriter(dst, digest)
	}
	if err := copyExportFile(
		ctx,
		dst,
		file,
		size,
		a.buffer(min(size, 128<<10)),
	); err != nil {
		return err
	}
	if digest != nil && hex.EncodeToString(digest.Sum(nil)) != e.hash {
		return errors.New("content does not match the planned SHA-256")
	}
	return e.checkFile(file.Stat())
}

// Use the planned size rather than reading to EOF on a growing file. The
// caller supplies a reusable nonempty buffer for nonempty files.
func copyExportFile(
	ctx context.Context,
	dst io.Writer,
	src *os.File,
	size int64,
	buf []byte,
) error {
	for left := size; left > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := buf[:min(left, int64(len(buf)))]
		if _, err := io.ReadFull(src, chunk); err != nil {
			return err
		}
		if n, err := dst.Write(chunk); err != nil {
			return err
		} else if n != len(chunk) {
			return io.ErrShortWrite
		}
		left -= int64(len(chunk))
	}
	return ctx.Err()
}

func (a *exportArchive) buffer(size int64) []byte {
	if size > int64(len(a.buf)) {
		a.buf = make([]byte, max(size, min(importMetadataMaxBytes, int64(len(a.buf))*2), 32<<10))
	}
	return a.buf[:size]
}

func (e exportEntry) size() int64 {
	if e.source == "" {
		return int64(len(e.data))
	}
	return e.info.Size()
}

func sameExportFile(a, b os.FileInfo) bool {
	return a.Mode().IsRegular() && a.Mode() == b.Mode() && a.Size() == b.Size() &&
		a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}

func (e exportEntry) checkFile(info os.FileInfo, err error) error {
	if err != nil {
		return err
	}
	if !sameExportFile(e.info, info) {
		return fmt.Errorf("%q changed since export planning", e.path)
	}
	return nil
}

// openExportEntry confines workspace reads to the opened root. Only explicit
// replacements may be outside it. Reject links and special files before Open,
// then verify the actual handle before reading any content.
func openExportEntry(root *os.Root, entry exportEntry) (*os.File, error) {
	name, err := filepath.Rel(root.Name(), entry.source)
	stat, open := root.Lstat, root.Open
	if err != nil || !filepath.IsLocal(name) {
		if !filepath.IsAbs(entry.source) {
			return nil, fmt.Errorf("invalid source for %q", entry.path)
		}
		name, stat, open = entry.source, os.Lstat, os.Open
	}
	if err := entry.checkFile(stat(name)); err != nil {
		return nil, err
	}
	file, err := open(name)
	if err != nil {
		return nil, err
	}
	if err := entry.checkFile(file.Stat()); err != nil {
		return nil, cmp.Or(err, file.Close())
	}
	return file, nil
}
