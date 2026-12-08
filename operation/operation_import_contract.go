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

// ImportOptions describes one external server source and its target workspace.
// Directory must be an absolute path that is absent or empty.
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

// Imported reports an imported tree adopted as a workspace.
type Imported struct {
	ImportFacts
	Minecraft       string             `json:"minecraft"`
	Product         string             `json:"product"`
	CoreVersion     string             `json:"core_version"`
	ManagedPackages int                `json:"managed_packages"`
	Manifest        *document.Manifest `json:"-"`
	Lock            *document.Lock     `json:"-"`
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

// Import materializes source and publishes the workspace at Directory. A
// source that declares a loader or ships an installer in its tree gets that
// installer run in the stage. When a runtime is detected the imported tree is
// initialized; otherwise the tree is extracted as-is and a warning asks the
// operator to run `lucy init` once the modpack is set up.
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
