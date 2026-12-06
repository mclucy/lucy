package install

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fileidentity"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/receipt"
	"github.com/mclucy/lucy/workspace/discovery"
)

// AdoptedPackage identifies a package file discovered during initialization.
type AdoptedPackage struct {
	Path           string
	PackageID      string
	ExpectedSHA256 string
	ExpectedMode   uint32
}

// AdoptedRuntimeFile identifies a runtime file discovered during initialization.
type AdoptedRuntimeFile struct {
	Path           string
	Role           discovery.FileRole
	ExpectedSHA256 string
	// ExpectedHashes carries every digest discovery computed for the file, so
	// a later pin match does not read the same bytes for another algorithm.
	ExpectedHashes map[string]string
	ExpectedMode   uint32
}

// AdoptOptions controls explicit initialization adoption.
type AdoptOptions struct {
	Manifest     *document.Manifest
	Lock         *document.Lock
	RuntimeFiles []AdoptedRuntimeFile
	// Image is the runtime image of Lock from Service.RuntimeImage. A nil
	// image limits runtime ownership to the files the lock pins by digest.
	Image    []bootstrap.Output
	Packages []AdoptedPackage
	Logger   *log.Logger
	// PublishLock publishes the resolved lock with the adoption. Callers that
	// reused an existing lock byte-for-byte leave it false.
	PublishLock bool
	// ManifestSnapshot encodes a fresh manifest. ManifestMerge merges into the
	// bytes already on disk; nil replaces them, matching the configured
	// document service (WithoutMerge/WithEncoder).
	ManifestSnapshot func() ([]byte, error)
	ManifestMerge    func([]byte) ([]byte, error)
	// Preconditions pins the document bytes the operation observed right after
	// recovery. Publication fails instead of overwriting a document that
	// changed while the operation resolved. The zero value captures the state
	// at adoption start.
	Preconditions WorkspaceDocuments
}

// AdoptExistingWorkspace claims runtime files that match the image, or files
// pinned by the lock if the image is unavailable. It also claims identified
// packages. It publishes the documents and receipt in one transaction and
// leaves the runtime files unchanged. The warnings name claims that the next
// install must still complete.
//
// The receipt gets a bootstrap fingerprint only when all managed image
// entries are claimed with the image's permissions and all seeds are present.
// A previously accepted receipt baseline cannot change during adoption.
func AdoptExistingWorkspace(root string, opts AdoptOptions) (warnings []error, resultErr error) {
	if opts.Lock == nil {
		return nil, errors.New("cannot adopt workspace without lock")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if opts.Preconditions.documents == nil {
		opts.Preconditions, err = CaptureWorkspaceDocuments(root)
		if err != nil {
			return nil, err
		}
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, files.Close()) }()
	tracked := trackedPaths(opts.Lock)
	memo := fileidentity.NewMemo()
	current, ledger, err := loadAdoptionReceipt(
		files,
		root,
		opts.Preconditions,
		tracked,
		memo,
	)
	if err != nil {
		return nil, err
	}
	if err := adoptRuntime(files, root, opts, tracked, ledger); err != nil {
		return nil, err
	}
	if err := adoptPackages(files, root, opts, tracked, ledger); err != nil {
		return nil, err
	}
	if err := adoptMCDRWrapper(root, opts, tracked, ledger); err != nil {
		return nil, err
	}
	next, err := ledger.build(root, opts.Lock)
	if err != nil {
		return nil, err
	}

	publishReceipt := adoptionReceiptChanged(current, next)
	return ledger.warnings, publishAdoption(root, opts, next, publishReceipt, ledger.images, ledger.seedPaths, memo)
}

// adoptionLedger preserves accepted baselines and accumulates new claims.
type adoptionLedger struct {
	entries              map[string]receipt.Entry
	images               map[string]*workspacewrite.InstallImage
	bootstrapFingerprint string
	// seedPaths names the seed files the fingerprint requires to exist.
	seedPaths []string
	warnings  []error
	memo      *fileidentity.Memo
}

func newAdoptionLedger(memo *fileidentity.Memo) *adoptionLedger {
	return &adoptionLedger{
		entries: make(map[string]receipt.Entry),
		images:  make(map[string]*workspacewrite.InstallImage),
		memo:    memo,
	}
}

// loadAdoptionReceipt decodes the receipt captured at adoption start and
// preserves its accepted baselines, without reading the document a second
// time.
func loadAdoptionReceipt(
	files *os.Root,
	root string,
	documents WorkspaceDocuments,
	tracked map[string]bool,
	memo *fileidentity.Memo,
) (*receipt.Receipt, *adoptionLedger, error) {
	captured, ok := documents.documents[receipt.Filename]
	if !ok {
		return nil, nil, fmt.Errorf(
			"adoption preconditions do not pin %s",
			receipt.Filename,
		)
	}
	ledger := newAdoptionLedger(memo)
	if captured.image == nil {
		return nil, ledger, nil
	}
	current, err := receipt.Decode(bytes.NewReader(captured.raw))
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range current.Entries {
		cleanPath := cleanWorkspacePath(entry.Path)
		if !workspacePathSafe(root, cleanPath) {
			return nil, nil, fmt.Errorf(
				"unsafe existing receipt path %q",
				entry.Path,
			)
		}
		if tracked[strings.ToLower(cleanPath)] {
			return nil, nil, fmt.Errorf(
				"tracked file %s collides with previously managed output in receipt",
				cleanPath,
			)
		}
		image, err := verifyExistingBaseline(files, cleanPath, entry, memo)
		if err != nil {
			return nil, nil, err
		}
		ledger.images[cleanPath] = image
		ledger.entries[cleanPath] = entry
	}
	return current, ledger, nil
}

// claim records ownership without replacing an accepted baseline.
func (l *adoptionLedger) claim(
	path string,
	origin string,
	packageID string,
	observed *workspacewrite.InstallImage,
) error {
	if observed.Mode == 0 {
		return fmt.Errorf(
			"cannot adopt %s with mode 0000: the receipt cannot record it as an observed mode",
			path,
		)
	}

	if prior, exists := l.entries[path]; exists {
		if prior.Origin != origin || prior.Package != packageID {
			return fmt.Errorf(
				"path %s has conflicting ownership: %s/%s vs %s/%s",
				path, prior.Origin, prior.Package, origin, packageID,
			)
		}
		return nil
	}

	l.entries[path] = receipt.Entry{
		Path:    path,
		SHA256:  observed.SHA256,
		Mode:    observed.Mode,
		Origin:  origin,
		Package: packageID,
	}
	l.images[path] = observed
	return nil
}

// build finalizes the receipt: package fingerprint, sorted entries, alias
// rejection, and schema validation.
func (l *adoptionLedger) build(root string, lock *document.Lock) (receipt.Receipt, error) {
	var packageFingerprint string
	if packageSetObserved(root, lock, l.entries, l.memo) {
		fingerprint, err := receipt.PackageFingerprint(lock)
		if err != nil {
			return receipt.Receipt{}, err
		}
		packageFingerprint = fingerprint
	}

	names := make([]string, 0, len(l.entries))
	for path := range l.entries {
		names = append(names, path)
	}
	slices.Sort(names)
	if err := rejectCommitPathAliases(root, "adoption", names); err != nil {
		return receipt.Receipt{}, fmt.Errorf(
			"conflicting path aliases in adopted files: %w",
			err,
		)
	}

	next := receipt.New()
	next.BootstrapFingerprint = l.bootstrapFingerprint
	next.SeedPaths = slices.Clone(l.seedPaths)
	next.PackageFingerprint = packageFingerprint
	next.Entries = make([]receipt.Entry, 0, len(names))
	for _, name := range names {
		next.Entries = append(next.Entries, l.entries[name])
	}
	if err := next.Validate(); err != nil {
		return receipt.Receipt{}, fmt.Errorf("validate adopted receipt: %w", err)
	}
	return next, nil
}
