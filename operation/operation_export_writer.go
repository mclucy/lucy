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
	"time"

	"github.com/klauspost/compress/zstd"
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
	Format  string   `json:"format"`
	Worlds  []string `json:"worlds"`
	Entries int      `json:"entries"`
	Bytes   int64    `json:"bytes"`
}

// Export writes a plan without closing dst. It checks the workspace again
// after writing the archive. Discard the output on any error.
func (s *Service) Export(ctx context.Context, plan *ExportPlan, dst io.Writer) (*ExportResult, error) {
	if plan == nil || dst == nil {
		return nil, errors.New("export requires a plan and destination")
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
}

func (w *exportOutput) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.dst.Write(p)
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
	buf  [128 << 10]byte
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
		enc, err := zstd.NewWriter(
			out,
			zstd.WithEncoderConcurrency(1),
			zstd.WithEncoderCRC(true),
			zstd.WithEncoderLevel(zstd.SpeedFastest),
			zstd.WithWindowSize(1<<20),
		)
		if err != nil {
			return err
		}
		a.tar = tar.NewWriter(enc)
		defer func() { resultErr = cmp.Or(resultErr, a.tar.Close(), enc.Close()) }()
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
			Format: "lucy", Worlds: p.Worlds, Entries: len(p.entries), Bytes: p.Bytes,
		})
		if err != nil {
			return err
		}
		if len(index) > projectMaxMetadataBytes {
			return errors.New("project index exceeds the import metadata limit")
		}
		if err := a.writeBytes("index.json", index, 0o644); err != nil {
			return fmt.Errorf("write index.json: %w", err)
		}
	}
	for i := range p.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := &p.entries[i]
		name := e.path
		// The manifest and lock precede all workspace files in a native archive.
		if p.Format == "lucy" && i >= 2 {
			name = "files/" + name
		}
		if err := a.writeEntry(ctx, name, e); err != nil {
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

func (a *exportArchive) writeBytes(name string, data []byte, mode fs.FileMode) error {
	dst, err := a.create(name, int64(len(data)), mode)
	if err != nil {
		return err
	}
	_, err = dst.Write(data)
	return err
}

func (a *exportArchive) writeEntry(ctx context.Context, name string, e *exportEntry) (resultErr error) {
	mode := fs.FileMode(0o644)
	if e.info != nil {
		mode |= e.info.Mode() & 0o111
	}
	if e.source == "" {
		return a.writeBytes(name, e.data, mode)
	}
	file, err := openExportEntry(a.root, *e)
	if err != nil {
		return err
	}
	defer func() { resultErr = cmp.Or(resultErr, file.Close()) }()

	size := e.size()
	dst, err := a.create(name, size, mode)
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
		a.buf[:],
	); err != nil {
		return err
	}
	if digest != nil && hex.EncodeToString(digest.Sum(nil)) != e.hash {
		return errors.New("content does not match the planned SHA-256")
	}
	return e.checkFile(file.Stat())
}

type contextReader struct {
	ctx context.Context
	src *os.File
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

// Limit reads to the planned size even if the source grows.
func copyExportFile(
	ctx context.Context,
	dst io.Writer,
	src *os.File,
	size int64,
	buf []byte,
) error {
	reader := io.LimitReader(contextReader{ctx: ctx, src: src}, size)
	n, err := io.CopyBuffer(dst, reader, buf)
	if err != nil {
		return err
	}
	if n != size {
		return io.ErrUnexpectedEOF
	}
	return ctx.Err()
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
