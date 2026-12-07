package info

import (
	"encoding/json/v2"
	"time"

	"github.com/mclucy/lucy/internal/union"
)

const (
	infoDocumentSchema = 1

	infoErrorReference     = "info.invalid_reference"
	infoErrorAmbiguous     = "info.ambiguous_reference"
	infoErrorProvider      = "info.provider_failed"
	infoErrorProviderPick  = "info.provider_unavailable"
	infoErrorNotFound      = "info.not_found"
	infoErrorWrite         = "info.write_failed"
	infoErrorArtifactMiss  = "info.artifact_missing"
	infoErrorArtifactRead  = "info.artifact_unreadable"
	infoErrorArtifactEmpty = "info.artifact_empty"
)

// infoDocument describes what `lucy info` found: one upstream project or the
// packages inside one archive. Entries are never folded here; the human
// renderer bounds its own view.
//
//sumtype:decl
type infoDocument interface {
	isInfoDocument()
	entries() []infoEntry
	file() string
	withWarnings([]string) infoDocument
}

type infoProjectDocument struct {
	Schema   int                        `json:"schema"`
	Entries  []infoProjectDocumentEntry `json:"entries"`
	Warnings []string                   `json:"warnings"`
}

type infoArtifactDocument struct {
	Schema   int                        `json:"schema"`
	File     string                     `json:"file"`
	Entries  []infoArchiveDocumentEntry `json:"entries"`
	Warnings []string                   `json:"warnings"`
}

func (infoProjectDocument) isInfoDocument()  {}
func (infoArtifactDocument) isInfoDocument() {}

func (document infoProjectDocument) entries() []infoEntry {
	entries := make([]infoEntry, len(document.Entries))
	for i, entry := range document.Entries {
		entries[i] = entry
	}
	return entries
}

func (document infoArtifactDocument) entries() []infoEntry {
	entries := make([]infoEntry, len(document.Entries))
	for i, entry := range document.Entries {
		entries[i] = entry
	}
	return entries
}

func (infoProjectDocument) file() string           { return "" }
func (document infoArtifactDocument) file() string { return document.File }

func (document infoProjectDocument) withWarnings(warning []string) infoDocument {
	document.Warnings = warning
	return document
}

func (document infoArtifactDocument) withWarnings(warning []string) infoDocument {
	document.Warnings = warning
	return document
}

var infoDocumentVariants = union.NonNullable([]union.Variant[infoDocument]{
	{Kind: "project", Zero: infoProjectDocument{}},
	{Kind: "artifact", Zero: infoArtifactDocument{}},
}...)

// infoEntry describes one package. The variant decides which facts exist, so
// absent facts are not nil fields that every renderer must guard.
//
//sumtype:decl
type infoEntry interface {
	isInfoEntry()
	common() infoEntryCommon
	identityName() string
}

type infoEntryCommon struct {
	Title       string       `json:"title"`
	Summary     string       `json:"summary"`
	Ref         string       `json:"ref"`
	License     string       `json:"license"`
	Description string       `json:"description"`
	Authors     []infoAuthor `json:"authors"`
	Links       []infoLink   `json:"links"`
}

// infoProjectEntry is project metadata from one upstream.
type infoProjectEntry struct {
	infoEntryCommon

	Installed *infoInstalled `json:"installed,omitempty"`
	// Builds preserves every build the source reported, in source order.
	Builds []infoBuild `json:"builds"`
}

// infoArchiveEntry describes one package read from an archive file.
type infoArchiveEntry struct {
	infoEntryCommon

	Identity     infoIdentity     `json:"identity"`
	Upstream     *infoUpstream    `json:"upstream,omitempty"`
	Needs        []infoDependency `json:"needs"`
	Optional     []infoDependency `json:"optional"`
	Dependencies []infoDependency `json:"dependencies"`
}

func (infoProjectEntry) isInfoEntry() {}
func (infoArchiveEntry) isInfoEntry() {}

func (entry infoProjectEntry) common() infoEntryCommon { return entry.infoEntryCommon }
func (entry infoArchiveEntry) common() infoEntryCommon { return entry.infoEntryCommon }

func (infoProjectEntry) identityName() string       { return "" }
func (entry infoArchiveEntry) identityName() string { return entry.Identity.Name }

// infoProjectDocumentEntry is the entry kind a project document reports.
//
//sumtype:decl
type infoProjectDocumentEntry interface {
	infoEntry
	isProjectDocumentEntry()
}

// infoArchiveDocumentEntry is the entry kind an artifact document reports.
//
//sumtype:decl
type infoArchiveDocumentEntry interface {
	infoEntry
	isArchiveDocumentEntry()
}

func (infoProjectEntry) isProjectDocumentEntry() {}

func (infoArchiveEntry) isArchiveDocumentEntry() {}

var infoProjectEntryVariants = union.NonNullable([]union.Variant[infoProjectDocumentEntry]{
	{Kind: "project", Zero: infoProjectEntry{}},
}...)

var infoArchiveEntryVariants = union.NonNullable([]union.Variant[infoArchiveDocumentEntry]{
	{Kind: "artifact", Zero: infoArchiveEntry{}},
}...)

// infoBuild mirrors one published project version as reported upstream.
// Empty metadata means the source did not report it.
type infoBuild struct {
	Version      string    `json:"version"`
	GameVersions []string  `json:"game_versions"`
	Loaders      []string  `json:"loaders"`
	Channel      string    `json:"channel"`
	Published    time.Time `json:"published,omitzero"`
}

type infoInstalled struct {
	Ref     string `json:"ref"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

// infoDependency is one dependency edge. The variant carries how the
// dependency reaches the package.
//
//sumtype:decl
type infoDependency interface {
	isInfoDependency()
	base() infoDependencyBase
	placement() infoDependencyPlacement
	labels() []string
}

// infoDependencyBase holds the shared facts and the variant's presentation.
// The presentation fields are unexported, so the wire shape stays ref and
// constraint for every variant.
type infoDependencyBase struct {
	Ref        string `json:"ref"`
	Constraint string `json:"constraint,omitempty"`

	place      infoDependencyPlacement
	kindLabels []string
}

func (base infoDependencyBase) base() infoDependencyBase { return base }

func (base infoDependencyBase) withKind(kind infoDependencyKind) infoDependencyBase {
	base.place = kind.place
	base.kindLabels = kind.kindLabels
	return base
}

func (base infoDependencyBase) placement() infoDependencyPlacement {
	return base.place
}

func (base infoDependencyBase) labels() []string { return base.kindLabels }

// infoDependencyPlacement groups dependencies for the human view.
type infoDependencyPlacement uint8

const (
	infoDependencyRequiredPlacement infoDependencyPlacement = iota
	infoDependencyOptionalPlacement
	infoDependencyBundledPlacement
	infoDependencyServerPlacement
	infoDependencyConflictPlacement
)

type (
	infoDependencyRequired struct{ infoDependencyBase }
	infoDependencyOptional struct{ infoDependencyBase }
	infoDependencyBundled  struct {
		infoDependencyBase
		Required bool `json:"required"`
	}
	infoDependencyServer struct {
		infoDependencyBase
		Required bool `json:"required"`
	}
	infoDependencyConflict struct {
		infoDependencyBase
		// Delivery keeps the placement that satisfies a conflicting
		// dependency when the relationship alone would call it separate.
		Delivery string `json:"delivery,omitempty"`
	}
	infoDependencyIncompatible struct {
		infoDependencyBase
		Delivery string `json:"delivery,omitempty"`
	}
)

const (
	infoDependencyDeliveryBundled = "bundled"
	infoDependencyDeliveryServer  = "server"
)

func (infoDependencyRequired) isInfoDependency()     {}
func (infoDependencyOptional) isInfoDependency()     {}
func (infoDependencyBundled) isInfoDependency()      {}
func (infoDependencyServer) isInfoDependency()       {}
func (infoDependencyConflict) isInfoDependency()     {}
func (infoDependencyIncompatible) isInfoDependency() {}

// infoDependencyKind is the presentation of one dependency variant.
type infoDependencyKind struct {
	place      infoDependencyPlacement
	kindLabels []string
}

var (
	infoDependencyRequiredKind = infoDependencyKind{
		place:      infoDependencyRequiredPlacement,
		kindLabels: []string{"separate"},
	}
	infoDependencyOptionalKind = infoDependencyKind{
		place:      infoDependencyOptionalPlacement,
		kindLabels: []string{"separate", "optional"},
	}
	infoDependencyBundledKind = infoDependencyKind{
		place:      infoDependencyBundledPlacement,
		kindLabels: []string{"bundled"},
	}
	infoDependencyBundledOptionalKind = infoDependencyKind{
		place:      infoDependencyBundledPlacement,
		kindLabels: []string{"bundled", "optional"},
	}
	infoDependencyServerKind = infoDependencyKind{
		place:      infoDependencyServerPlacement,
		kindLabels: []string{"server"},
	}
	infoDependencyServerOptionalKind = infoDependencyKind{
		place:      infoDependencyServerPlacement,
		kindLabels: []string{"server", "optional"},
	}
)

// infoDependencyNegativeKind reports a negative relationship together with the
// placement that satisfies it, when the descriptor records one.
func infoDependencyNegativeKind(
	delivery string,
	relationship string,
) infoDependencyKind {
	switch delivery {
	case infoDependencyDeliveryBundled:
		return infoDependencyKind{
			place:      infoDependencyBundledPlacement,
			kindLabels: []string{"bundled", relationship},
		}
	case infoDependencyDeliveryServer:
		return infoDependencyKind{
			place:      infoDependencyServerPlacement,
			kindLabels: []string{"server", relationship},
		}
	}
	return infoDependencyKind{
		place:      infoDependencyConflictPlacement,
		kindLabels: []string{"separate", relationship},
	}
}

var infoDependencyVariants = union.NonNullable([]union.Variant[infoDependency]{
	{Kind: "required", Zero: infoDependencyRequired{}},
	{Kind: "optional", Zero: infoDependencyOptional{}},
	{Kind: "bundled", Zero: infoDependencyBundled{}},
	{Kind: "server", Zero: infoDependencyServer{}},
	{Kind: "conflict", Zero: infoDependencyConflict{}},
	{Kind: "incompatible", Zero: infoDependencyIncompatible{}},
}...)

// infoLink is one project URL. The variant is its kind.
//
//sumtype:decl
type infoLink interface {
	isInfoLink()
	base() infoLinkBase
	withBase(infoLinkBase) infoLink
}

type infoLinkBase struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

func (base infoLinkBase) base() infoLinkBase { return base }

type (
	infoLinkHomepage struct{ infoLinkBase }
	infoLinkSource   struct{ infoLinkBase }
	infoLinkIssues   struct{ infoLinkBase }
	infoLinkWiki     struct{ infoLinkBase }
	infoLinkDownload struct{ infoLinkBase }
	infoLinkForum    struct{ infoLinkBase }
	infoLinkFunding  struct{ infoLinkBase }
	infoLinkOther    struct{ infoLinkBase }
)

func (infoLinkHomepage) isInfoLink() {}
func (infoLinkSource) isInfoLink()   {}
func (infoLinkIssues) isInfoLink()   {}
func (infoLinkWiki) isInfoLink()     {}
func (infoLinkDownload) isInfoLink() {}
func (infoLinkForum) isInfoLink()    {}
func (infoLinkFunding) isInfoLink()  {}
func (infoLinkOther) isInfoLink()    {}

func (infoLinkHomepage) withBase(b infoLinkBase) infoLink { return infoLinkHomepage{b} }
func (infoLinkSource) withBase(b infoLinkBase) infoLink   { return infoLinkSource{b} }
func (infoLinkIssues) withBase(b infoLinkBase) infoLink   { return infoLinkIssues{b} }
func (infoLinkWiki) withBase(b infoLinkBase) infoLink     { return infoLinkWiki{b} }
func (infoLinkDownload) withBase(b infoLinkBase) infoLink { return infoLinkDownload{b} }
func (infoLinkForum) withBase(b infoLinkBase) infoLink    { return infoLinkForum{b} }
func (infoLinkFunding) withBase(b infoLinkBase) infoLink  { return infoLinkFunding{b} }
func (infoLinkOther) withBase(b infoLinkBase) infoLink    { return infoLinkOther{b} }

var infoLinkVariants = union.NonNullable([]union.Variant[infoLink]{
	{Kind: "homepage", Zero: infoLinkHomepage{}},
	{Kind: "source", Zero: infoLinkSource{}},
	{Kind: "issues", Zero: infoLinkIssues{}},
	{Kind: "wiki", Zero: infoLinkWiki{}},
	{Kind: "download", Zero: infoLinkDownload{}},
	{Kind: "forum", Zero: infoLinkForum{}},
	{Kind: "funding", Zero: infoLinkFunding{}},
	{Kind: "other", Zero: infoLinkOther{}},
}...)

type infoAuthor struct {
	Name string `json:"name"`
	Role string `json:"role,omitempty"`
	URL  string `json:"url,omitempty"`
}

type infoIdentity struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Provider  string `json:"provider"`
	Ecosystem string `json:"ecosystem"`
}

type infoUpstream struct {
	Ref     string `json:"ref"`
	Version string `json:"version"`
}

func newInfoProjectDocument(entries []infoProjectDocumentEntry) infoDocument {
	return infoProjectDocument{
		Schema: infoDocumentSchema, Entries: infoSlice(entries), Warnings: []string{},
	}
}

func newInfoArtifactDocument(
	file string,
	entries []infoArchiveDocumentEntry,
) infoDocument {
	return infoArtifactDocument{
		Schema: infoDocumentSchema, File: file,
		Entries: infoSlice(entries), Warnings: []string{},
	}
}

func newInfoEntryCommon(
	title string,
	summary string,
	ref string,
	license string,
	description string,
	authors []infoAuthor,
	links []infoLink,
) infoEntryCommon {
	return infoEntryCommon{
		Title:       title,
		Summary:     summary,
		Ref:         ref,
		License:     license,
		Description: description,
		Authors:     infoSlice(authors),
		Links:       infoSlice(links),
	}
}

func infoSlice[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

var infoMarshalers = json.JoinMarshalers(
	infoDocumentVariants.Marshalers(),
	infoProjectEntryVariants.Marshalers(),
	infoArchiveEntryVariants.Marshalers(),
	infoDependencyVariants.Marshalers(),
	infoLinkVariants.Marshalers(),
)

// ResultUnions returns the discriminated unions a schema consumer needs.
func ResultUnions() []union.Definition {
	return []union.Definition{
		infoDocumentVariants,
		infoProjectEntryVariants,
		infoArchiveEntryVariants,
		infoDependencyVariants,
		infoLinkVariants,
	}
}
