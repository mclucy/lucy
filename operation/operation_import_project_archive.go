package operation

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/importpack"
	"github.com/mclucy/lucy/workspace"
)

const (
	projectMaxPathBytes     = 1024
	projectMaxMetadataBytes = 2 << 20
)

// projectFrame exposes exactly one checksummed frame. A zstd decoder normally
// accepts concatenation, including unchecked frames and skippable trailers.
type projectFrame struct {
	ctx  context.Context
	src  *bufio.Reader
	left int
	last bool
}

func (f *projectFrame) Read(p []byte) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	if f.left == 0 {
		if f.last {
			if _, err := f.src.Peek(1); err != nil {
				return 0, err
			}
			return 0, errors.New("unexpected data after Lucy project frame")
		}
		// A Zstandard block starts with a little-endian 24-bit header:
		// last bit, two type bits and a 21-bit size. RLE stores one byte.
		b, err := f.src.Peek(3)
		if err != nil {
			return 0, err
		}
		size := int(b[0]>>3) | int(b[1])<<5 | int(b[2])<<13
		if b[0]>>1&3 == 1 {
			size = 1
		}
		f.left = 3 + size
		f.last = b[0]&1 != 0
		if f.last {
			f.left += 4 // Content checksum.
		}
	}
	n, err := f.src.Read(p[:min(len(p), f.left)])
	f.left -= n
	return n, err
}

type projectArchive struct {
	file         *os.File
	decoder      *zstd.Decoder
	stream       io.LimitedReader
	tar          *tar.Reader
	lastSize     int64
	payloadBytes int64
	index        projectIndex
	manifest     []byte
	lock         []byte
	imported     *Imported
	paths        projectPaths
}

// A nil archive is an external pack. Once the magic or .lucy suffix identifies
// a project, no error may hand its contents to external installer detection.
func openProjectArchive(ctx context.Context, filename, source string) (*projectArchive, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	src := bufio.NewReader(file)
	prefix, err := src.Peek(zstd.HeaderMaxSize)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, errors.Join(err, file.Close())
	}
	if !bytes.HasPrefix(prefix, []byte("\x28\xb5\x2f\xfd")) {
		var mismatch error
		if strings.EqualFold(filepath.Ext(source), ".lucy") || strings.EqualFold(filepath.Ext(filename), ".lucy") {
			mismatch = errors.New("invalid .lucy archive: expected a Zstandard project frame")
		}
		return nil, errors.Join(mismatch, file.Close())
	}
	var header zstd.Header
	if err := header.Decode(prefix); err != nil {
		return nil, errors.Join(fmt.Errorf("invalid Lucy project frame: %w", err), file.Close())
	}
	if !header.HasCheckSum {
		return nil, errors.Join(errors.New("Lucy project frame requires a content checksum"), file.Close())
	}
	frame := &projectFrame{ctx: ctx, src: src, left: header.HeaderSize}
	decoder, err := zstd.NewReader(frame, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(32<<20))
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	a := &projectArchive{file: file, decoder: decoder}
	a.stream.R = decoder
	a.tar = tar.NewReader(&a.stream)
	return a, nil
}

func (a *projectArchive) close() error {
	a.decoder.Close()
	return a.file.Close()
}

func (a *projectArchive) next(limit int64) (*tar.Header, error) {
	// Limit header work separately: tar.Next consumes padding and can hide
	// multiple extension headers before returning a single logical entry.
	a.stream.N = 4096
	h, err := a.tar.Next()
	if err != nil {
		return nil, fmt.Errorf("read Lucy project entry: %w", err)
	}
	if h.Typeflag != tar.TypeReg || h.Linkname != "" {
		return nil, fmt.Errorf("Lucy project entry %q is not a regular file", h.Name)
	}
	if h.Format != tar.FormatUSTAR && h.Format != tar.FormatPAX {
		return nil, fmt.Errorf("unsupported tar header for %q", h.Name)
	}
	for key := range h.PAXRecords {
		// PAX records carry paths and sizes that do not fit in USTAR.
		if key != "path" && key != "size" {
			return nil, fmt.Errorf("unsupported tar attribute %q for %q", key, h.Name)
		}
	}
	if len(h.Name) > projectMaxPathBytes || h.Size > limit {
		return nil, fmt.Errorf("Lucy project entry %q exceeds archive limits", h.Name)
	}
	a.stream.N = h.Size
	a.lastSize = h.Size
	return h, nil
}

func (a *projectArchive) metadata(name string, limit int64) ([]byte, error) {
	h, err := a.next(min(limit, projectMaxMetadataBytes))
	if err != nil {
		return nil, err
	}
	if h.Name != name || h.Size == 0 {
		return nil, fmt.Errorf("expected a nonempty %s in the Lucy project", name)
	}
	data := make([]byte, h.Size)
	if _, err := io.ReadFull(a.tar, data); err != nil {
		return nil, fmt.Errorf("read project %s: %w", name, err)
	}
	return data, nil
}

func (a *projectArchive) readIndex() error {
	data, err := a.metadata("index.json", projectMaxMetadataBytes)
	if err != nil {
		return err
	}
	i := &a.index
	i.Packages, i.Tracked = -1, -1
	if err := json.Unmarshal(data, i, json.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("decode project index: %w", err)
	}
	if i.Format != "lucy" || i.Worlds == nil {
		return errors.New("invalid Lucy project index")
	}
	if i.Entries < 2 || i.Bytes <= 0 {
		return errors.New("invalid entry or byte count in Lucy project index")
	}
	if i.Tracked < 0 || i.Tracked > i.Entries-2 || len(i.Worlds) > i.Entries-2 {
		return errors.New("invalid file counts in Lucy project index")
	}
	seen := make(map[string]bool, len(i.Worlds))
	for _, name := range i.Worlds {
		if err := validateProjectPath(name); err != nil {
			return err
		}
		key := strings.ToLower(name)
		if seen[key] {
			return fmt.Errorf("duplicate world %q in Lucy project index", name)
		}
		seen[key] = true
	}
	return nil
}

// tar.Reader accepts a missing end marker. Require the writer's exact zero
// padding and two end blocks, then read through the Zstandard checksum to EOF.
func (a *projectArchive) finish() error {
	want := (-a.lastSize & 511) + 1024
	tail, err := io.ReadAll(io.LimitReader(a.decoder, want+1))
	if err != nil {
		return fmt.Errorf("verify Lucy project checksum: %w", err)
	}
	if int64(len(tail)) != want || len(bytes.Trim(tail, "\x00")) != 0 {
		return errors.New("truncated Lucy project or unexpected trailing data")
	}
	return nil
}

func printableProjectText(values ...string) bool {
	for _, value := range values {
		if !utf8.ValidString(value) || strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return false
		}
	}
	return true
}

func validateProjectPath(name string) error {
	clean, err := input.TrackedPath(name)
	if err != nil {
		return err
	}
	if clean != name || len(name) > projectMaxPathBytes || strings.Count(name, "/") >= 64 {
		return fmt.Errorf("invalid Lucy project path %q", name)
	}
	if !printableProjectText(name) {
		return fmt.Errorf("invalid characters in Lucy project path %q", name)
	}
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		switch part {
		case ".hg", ".svn", ".ssh", document.ManifestFilename, document.LockFilename:
			return fmt.Errorf("reserved Lucy project path %q", name)
		}
		if strings.HasSuffix(part, ".lock") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return fmt.Errorf("unsafe Lucy project path %q", name)
		}
	}
	return nil
}

// A key is true for a file, false for an implicit parent directory. Collisions
// must fail even when the machine reading the archive is case-sensitive.
type projectPaths map[string]bool

func (p projectPaths) add(name string) error {
	key := strings.ToLower(name)
	if _, exists := p[key]; exists {
		return fmt.Errorf("duplicate or conflicting Lucy project path %q", name)
	}
	for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
		if file, exists := p[dir]; exists {
			if file {
				return fmt.Errorf("Lucy project path %q traverses file %q", name, dir)
			}
			break
		}
		p[dir] = false
	}
	p[key] = true
	return nil
}

func (a *projectArchive) extract(ctx context.Context, stage string) (names []string, resultErr error) {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	for _, doc := range []struct {
		name string
		data []byte
	}{
		{document.ManifestFilename, a.manifest},
		{document.LockFilename, a.lock},
	} {
		if err := root.WriteFile(doc.name, doc.data, 0o644); err != nil {
			return nil, err
		}
		if err := root.Chmod(doc.name, 0o644); err != nil {
			return nil, err
		}
	}
	tracked := make(map[string]string, len(a.imported.Lock.Files))
	for _, file := range a.imported.Lock.Files {
		tracked[file.Path] = file.Hash()
	}
	var store *cas.Store
	if len(tracked) > 0 {
		store, err = cas.New(filepath.Join(stage, ".lucy"))
		if err != nil {
			return nil, err
		}
		defer func() { resultErr = errors.Join(resultErr, store.Close()) }()
	}
	// Keep actual paths for the post-install ownership check. The declared
	// entry count is untrusted and must not determine the allocation.
	names = []string{document.ManifestFilename, document.LockFilename}
	remaining := a.payloadBytes
	for range a.index.Entries - 2 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := a.next(remaining)
		if err != nil {
			return nil, err
		}
		kind, name, _ := strings.Cut(h.Name, "/")
		var hash string
		switch kind {
		case "files":
			var ok bool
			hash, ok = tracked[name]
			if !ok {
				return nil, fmt.Errorf("undeclared or repeated tracked file %q", name)
			}
			delete(tracked, name)
		case "data":
			if err := a.addPayload(name); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unexpected Lucy project entry %q", h.Name)
		}
		mode := importpack.FileMode(h.Mode&0o111 != 0)
		if err := a.writePayload(root, store, name, hash, mode); err != nil {
			return nil, fmt.Errorf("restore %q: %w", name, err)
		}
		names = append(names, name)
		remaining -= h.Size
	}
	if len(tracked) != 0 || remaining != 0 {
		return nil, errors.New("Lucy project payload does not match the index and tracked files")
	}
	if err := a.finish(); err != nil {
		return nil, err
	}
	if len(a.index.Worlds) == 0 {
		return names, nil
	}
	server, err := root.OpenRoot(a.imported.Lock.Server.Directory)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, server.Close()) }()
	container, err := workspace.StrictWorldContainer(server)
	if err != nil {
		if !printableProjectText(err.Error()) {
			return nil, errors.New("invalid world container in Lucy project")
		}
		return nil, err
	}
	for _, world := range a.index.Worlds {
		marker := path.Join(container, world, "level.dat")
		if info, err := server.Lstat(marker); err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("missing level.dat for Lucy project world %q", world)
		}
	}
	return names, nil
}

func (a *projectArchive) writePayload(
	root *os.Root,
	store *cas.Store,
	name string,
	hash string,
	mode os.FileMode,
) (resultErr error) {
	if err := importpack.EnsureDir(root, path.Dir(name)); err != nil {
		return err
	}
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, out.Close()) }()
	if hash == "" {
		_, err = io.Copy(out, a.tar)
	} else {
		digest, parseErr := cas.ParseDigest(hash)
		if parseErr != nil {
			return parseErr
		}
		// Both copies come from the same bytes. A failed digest check discards
		// the private stage instead of letting installation fetch a recovery URL.
		_, err = store.Put(io.TeeReader(a.tar, out), &digest)
	}
	if err != nil {
		return err
	}
	return out.Chmod(mode)
}
