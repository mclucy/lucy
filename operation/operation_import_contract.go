package operation

import (
	"context"
	"encoding/json/jsontext"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/union"
	"github.com/mclucy/lucy/workspace/discovery"
)

// ImportOptions describes one server source and its target workspace.
// Publication requires an absolute Directory that is absent or empty.
type ImportOptions struct {
	// Source is the archive to import. Local.Path must be absolute; a value
	// from ParseImportSource is unresolved, so join it with the caller's
	// working directory first.
	Source        ImportSource
	Directory     string
	Name          string
	MCDRVersion   string
	SHA256        string
	Expectation   *discovery.Expectation
	PromptRuntime func(discovery.Result) (*discovery.Installation, error)
	Trace         *install.Trace
	// BeforeInstall runs just before installing a Lucy project's locked
	// artifacts. Returning an error stops the import. DryRun and NoInstall skip it.
	BeforeInstall func(ImportCore) error
	// DryRun reads only a Lucy project's index, manifest and lock. It does
	// not check payload contents, install artifacts or publish a workspace.
	DryRun bool
	// NoInstall restores a Lucy project without installing locked artifacts.
	NoInstall bool
	// AllowPartial permits missing package downloads during locked installation.
	// It applies only to Lucy projects and cannot be combined with NoInstall.
	AllowPartial bool
}

// ImportFacts are the workspace facts both import outcomes report.
type ImportFacts struct {
	Workspace     string           `json:"workspace"`
	Source        string           `json:"source"`
	Format        string           `json:"format"`
	Name          string           `json:"name"`
	ServerFiles   int              `json:"server_files"`
	SkippedClient int              `json:"skipped_client"`
	Overrides     int              `json:"overrides"`
	Skipped       []string         `json:"skipped,omitempty"`
	Unmanaged     []string         `json:"unmanaged,omitempty"`
	Review        []string         `json:"review,omitempty"`
	Warnings      []string         `json:"warnings,omitempty"`
	Discovery     discovery.Result `json:"-"`
}

// ImportResult is the sealed union of import outcomes. The variant records
// whether the imported tree became a workspace.
//
//sumtype:decl
type ImportResult interface {
	isImportResult()
	// warningsList names the warning list both variants report.
	warningsList() *[]string
}

// Extracted reports a tree published as-is because it declares no runtime.
type Extracted struct {
	ImportFacts
}

// ImportCore identifies the locked server artifact and whether installing
// the project can run code from its artifacts.
type ImportCore struct {
	Filename     string `json:"filename"`
	URL          string `json:"url"`
	ExecutesCode bool   `json:"executes_code"`
}

// Imported reports an adopted workspace or a preview of a Lucy project.
type Imported struct {
	ImportFacts
	Minecraft       string                   `json:"minecraft"`
	Product         string                   `json:"product"`
	CoreVersion     string                   `json:"core_version"`
	Core            *ImportCore              `json:"core,omitempty"`
	ManagedPackages int                      `json:"managed_packages"`
	DryRun          bool                     `json:"dry_run,omitzero"`
	NoInstall       bool                     `json:"no_install,omitzero"`
	Missing         []install.MissingPackage `json:"missing,omitempty"`
	Worlds          []string                 `json:"worlds,omitempty"`
	Manifest        *document.Manifest       `json:"-"`
	Lock            *document.Lock           `json:"-"`
}

func (*Extracted) isImportResult() {}

func (*Imported) isImportResult() {}

func (r *Extracted) warningsList() *[]string { return &r.Warnings }

func (r *Imported) warningsList() *[]string { return &r.Warnings }

var importResultVariants = union.New([]union.Variant[ImportResult]{
	{Kind: "extracted", Zero: (*Extracted)(nil)},
	{Kind: "imported", Zero: (*Imported)(nil)},
}...)

// ResultUnions lists the union tables used in operation results.
func ResultUnions() []union.Definition {
	return []union.Definition{importResultVariants}
}

func (r *Extracted) MarshalJSONTo(enc *jsontext.Encoder) error {
	type wire Extracted
	return union.MarshalVariant(enc, "extracted", (*wire)(r))
}

func (r *Imported) MarshalJSONTo(enc *jsontext.Encoder) error {
	type wire Imported
	return union.MarshalVariant(enc, "imported", (*wire)(r))
}

// Import restores a Lucy project from its lock, or adopts an external server
// archive. Only external archives use runtime discovery and installer detection.
// An external tree without a runtime is extracted as-is for later initialization.
func (s *Service) Import(
	ctx context.Context,
	opts ImportOptions,
	network *cache.Client,
) (ImportResult, error) {
	source, err := importSourceValue(opts.Source)
	if err != nil {
		return nil, err
	}
	opts.Source = source
	return s.importSource(ctx, opts, network)
}
