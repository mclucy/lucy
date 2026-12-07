package info

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

// newInfoProjectEntry projects upstream project metadata. Version is the
// version the user requested.
func newInfoProjectEntry(
	metadata catalog.Metadata,
	ref catalog.Ref,
	requested version.Version,
) infoProjectEntry {
	return infoProjectEntry{
		infoEntryCommon: newInfoEntryCommon(
			infoTitle(metadata.Title, ref.Name.String()),
			infoClean(metadata.Brief, infoTextLine),
			infoProjectRef(ref.Name.String(), ref.Provider, requested),
			infoClean(metadata.License, infoTextLine),
			infoDescription(metadata),
			infoAuthors(metadata.Authors),
			infoLinks(metadata),
		),
		Builds: []infoBuild{},
	}
}

// newInfoArchiveEntry projects one archive descriptor. Upstream metadata is
// merged only when the hash match is attributable to this descriptor.
func newInfoArchiveEntry(
	local artifact.PackageInfo,
	upstreamRef *catalog.VersionedRef,
	match *upstream.Info,
) infoArchiveEntry {
	metadata := local.Metadata
	if match != nil {
		metadata = infoMergeMetadata(metadata, match.Metadata)
	}
	fallbackName := local.Ref.Name.String()
	if upstreamRef != nil {
		fallbackName = infoFirstNonEmpty(
			upstreamRef.Name.String(),
			fallbackName,
		)
	}
	ref := infoProjectRef(
		local.Ref.Name.String(),
		local.Ref.Provider,
		local.Ref.Version,
	)
	var upstreamInfo *infoUpstream
	if upstreamRef != nil {
		ref = infoProjectRef(
			upstreamRef.Name.String(),
			upstreamRef.Provider,
			upstreamRef.Version,
		)
		upstreamInfo = &infoUpstream{
			Ref: infoProjectRef(
				upstreamRef.Name.String(),
				upstreamRef.Provider,
				version.Any,
			),
			Version: infoVersionText(upstreamRef.Version),
		}
	}
	needs, optional, dependencies := infoArtifactDependencies(
		local.Dependencies,
	)
	return infoArchiveEntry{
		infoEntryCommon: newInfoEntryCommon(
			infoTitle(metadata.Title, fallbackName),
			infoClean(metadata.Brief, infoTextLine),
			ref,
			infoClean(metadata.License, infoTextLine),
			infoDescription(metadata),
			infoAuthors(metadata.Authors),
			infoLinks(metadata),
		),
		Identity:     infoArtifactIdentity(local),
		Upstream:     upstreamInfo,
		Needs:        needs,
		Optional:     optional,
		Dependencies: dependencies,
	}
}

func infoArtifactIdentity(local artifact.PackageInfo) infoIdentity {
	ecosystem := ""
	if local.Ref.Ecosystem != catalog.EcosystemUnspecified {
		ecosystem = local.Ref.Ecosystem.String()
	}
	return infoIdentity{
		Name:      infoClean(local.Ref.Name.String(), infoTextLine),
		Version:   infoVersionText(local.Ref.Version),
		Provider:  infoProviderText(local.Ref.Provider),
		Ecosystem: ecosystem,
	}
}

// infoArtifactUpstream reports the hash match worth applying to this
// descriptor. A single-descriptor archive is unambiguous even when the local
// module id differs from the upstream slug. A multi-descriptor archive needs
// the descriptor to name the matched project.
func infoArtifactUpstream(
	local artifact.PackageInfo,
	single bool,
	lookup artifactLookup,
) (*catalog.VersionedRef, *upstream.Info) {
	if lookup.Ref == nil || !lookup.Matched() {
		return nil, nil
	}
	if single {
		return lookup.Ref, lookup.Info
	}
	if infoNormalizedName(local.Ref.Name.String()) ==
		infoNormalizedName(lookup.Ref.Name.String()) {
		return lookup.Ref, lookup.Info
	}
	return nil, nil
}

// infoMergeMetadata lets upstream project content win while the archive fills
// the gaps. The description is one unit: never mix one document's text with
// another document's URL.
func infoMergeMetadata(
	local catalog.Metadata,
	remote catalog.Metadata,
) catalog.Metadata {
	merged := catalog.Metadata{
		Title:   infoFirstNonEmpty(remote.Title, local.Title),
		Brief:   infoFirstNonEmpty(remote.Brief, local.Brief),
		License: infoFirstNonEmpty(remote.License, local.License),
		Authors: infoFirstNonEmptySlice(remote.Authors, local.Authors),
		URLs:    infoFirstNonEmptySlice(remote.URLs, local.URLs),
	}
	if remote.Description != "" || remote.DescriptionURL != "" {
		merged.Description = remote.Description
		merged.DescriptionURL = remote.DescriptionURL
	} else {
		merged.Description = local.Description
		merged.DescriptionURL = local.DescriptionURL
	}
	return merged
}

func infoDescription(metadata catalog.Metadata) string {
	return infoClean(metadata.Description, infoTextProse)
}

func infoTitle(title, fallback string) string {
	if title = infoClean(title, infoTextLine); title != "" {
		return title
	}
	return infoHumanTitle(fallback)
}

func infoHumanTitle(name string) string {
	cleaned := infoClean(
		strings.NewReplacer("-", " ", "_", " ").Replace(name),
		infoTextLine,
	)
	if cleaned == "" {
		return ""
	}
	runes := []rune(cleaned)
	runes[0] = []rune(strings.ToUpper(string(runes[0])))[0]
	return string(runes)
}

func infoAuthors(persons []catalog.Person) []infoAuthor {
	authors := make([]infoAuthor, 0, len(persons))
	seen := make(map[string]struct{}, len(persons))
	for _, person := range persons {
		name := infoClean(person.Name, infoTextLine)
		if name == "" {
			continue
		}
		url := infoClean(person.URL, infoTextLine)
		key := name + "\x00" + url
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		authors = append(authors, infoAuthor{
			Name: name,
			Role: infoClean(person.Role, infoTextLine),
			URL:  url,
		})
	}
	return authors
}

// infoLinkSpec is one link kind: its default label, its order among kinds,
// and the variant that carries it.
type infoLinkSpec struct {
	label string
	rank  int
	zero  infoLink
}

var infoLinkSpecs = map[catalog.URLType]infoLinkSpec{
	catalog.URLHome:    {label: "Homepage", rank: 0, zero: infoLinkHomepage{}},
	catalog.URLSource:  {label: "Source", rank: 1, zero: infoLinkSource{}},
	catalog.URLIssues:  {label: "Issues", rank: 2, zero: infoLinkIssues{}},
	catalog.URLWiki:    {label: "Wiki", rank: 3, zero: infoLinkWiki{}},
	catalog.URLFile:    {label: "Download", rank: 4, zero: infoLinkDownload{}},
	catalog.URLForum:   {label: "Forum", rank: 5, zero: infoLinkForum{}},
	catalog.URLSponsor: {label: "Funding", rank: 6, zero: infoLinkFunding{}},
}

var infoLinkOtherSpec = infoLinkSpec{label: "Link", rank: 7, zero: infoLinkOther{}}

func infoLinkSpecOf(urlType catalog.URLType) infoLinkSpec {
	if spec, ok := infoLinkSpecs[urlType]; ok {
		return spec
	}
	return infoLinkOtherSpec
}

func infoLinks(metadata catalog.Metadata) []infoLink {
	type candidate struct {
		rank int
		url  string
		link infoLink
	}
	candidates := make([]candidate, 0, len(metadata.URLs)+1)
	add := func(spec infoLinkSpec, label, raw string) {
		candidates = append(candidates, candidate{
			rank: spec.rank,
			url:  raw,
			link: spec.zero.withBase(infoLinkBase{Label: label, URL: raw}),
		})
	}
	for _, url := range metadata.URLs {
		raw := infoClean(url.URL, infoTextLine)
		if raw == "" {
			continue
		}
		spec := infoLinkSpecOf(url.Type)
		label := infoClean(url.Name, infoTextLine)
		if label == "" {
			label = spec.label
		}
		add(spec, label, raw)
	}
	if strings.TrimSpace(metadata.Description) == "" {
		if raw := infoClean(metadata.DescriptionURL, infoTextLine); raw != "" {
			add(infoLinkOtherSpec, "Full description", raw)
		}
	}
	sort.SliceStable(candidates, func(left, right int) bool {
		return candidates[left].rank < candidates[right].rank
	})

	links := make([]infoLink, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if _, exists := seen[candidate.url]; exists {
			continue
		}
		seen[candidate.url] = struct{}{}
		links = append(links, candidate.link)
	}
	return links
}

func infoArtifactDependencies(
	dependencies []catalog.Dependency,
) ([]infoDependency, []infoDependency, []infoDependency) {
	all := make([]infoDependency, 0, len(dependencies))
	needs := make([]infoDependency, 0, len(dependencies))
	optional := make([]infoDependency, 0, len(dependencies))
	for _, dependency := range dependencies {
		ref := infoDependencyRef(dependency.Ref)
		if ref == "" {
			continue
		}
		base := infoDependencyBase{
			Ref:        ref,
			Constraint: infoConstraintText(dependency.Constraint),
		}
		switch dependency.Role {
		case catalog.DependencyEmbedded:
			all = append(all, infoDependencyBundled{
				infoDependencyBase: base,
				Required:           dependency.Mandatory,
			})
		case catalog.DependencyServerProvided:
			all = append(all, infoDependencyServer{
				infoDependencyBase: base,
				Required:           dependency.Mandatory,
			})
		case catalog.DependencyIncompatible:
			base.Constraint = infoConstraintText(dependency.Constraint.Negate())
			all = append(all, infoDependencyIncompatible{
				infoDependencyBase: base,
				Delivery:           infoDependencyDelivery(dependency.Delivery),
			})
		case catalog.DependencyConflict:
			base.Constraint = infoConstraintText(dependency.Constraint.Negate())
			all = append(all, infoDependencyConflict{
				infoDependencyBase: base,
				Delivery:           infoDependencyDelivery(dependency.Delivery),
			})
		case catalog.DependencyRequired:
			projected := infoDependencyRequired{base}
			all = append(all, projected)
			needs = append(needs, projected)
		case catalog.DependencyUnknown, catalog.DependencyOptional,
			catalog.DependencyRecommended, catalog.DependencySuggested,
			catalog.DependencyPython:
			if dependency.Mandatory {
				projected := infoDependencyRequired{base}
				all = append(all, projected)
				needs = append(needs, projected)
				continue
			}
			projected := infoDependencyOptional{base}
			all = append(all, projected)
			optional = append(optional, projected)
		}
	}
	return needs, optional, all
}

// infoDependencyDelivery reports where a negative dependency is satisfied when
// the relationship alone would call it separate.
func infoDependencyDelivery(role catalog.DependencyRole) string {
	switch role {
	case catalog.DependencyEmbedded:
		return infoDependencyDeliveryBundled
	case catalog.DependencyServerProvided:
		return infoDependencyDeliveryServer
	case catalog.DependencyUnknown, catalog.DependencyRequired,
		catalog.DependencyOptional, catalog.DependencyRecommended,
		catalog.DependencySuggested, catalog.DependencyConflict,
		catalog.DependencyIncompatible, catalog.DependencyPython:
	}
	return ""
}

// infoConstraintText renders a descriptor constraint as an actionable string.
// An unconstrained dependency keeps an empty constraint rather than claiming
// the literal selector "any".
func infoConstraintText(expr version.Expr) string {
	if len(expr) == 0 {
		return ""
	}

	alternatives := make([]string, 0, len(expr))
	for _, conjunction := range expr {
		terms := make([]string, 0, len(conjunction))
		for _, term := range conjunction {
			if term.Operator == version.OpNever {
				terms = append(terms, "never")
				continue
			}
			value, ok := term.Value.(fmt.Stringer)
			if !ok || value.String() == "" {
				continue
			}
			terms = append(terms, term.Operator.ToSign()+value.String())
		}
		if len(terms) > 0 {
			alternatives = append(alternatives, strings.Join(terms, " and "))
		}
	}
	return infoClean(strings.Join(alternatives, " or "), infoTextLine)
}

func infoDependencyRef(ref catalog.VersionedRef) string {
	name := infoClean(ref.Name.String(), infoTextLine)
	if name == "" {
		return ""
	}
	if infoProviderUsable(ref.Provider) {
		return ref.Provider.String() + ":" + name
	}
	return name
}

func infoProjectRef(
	name string,
	provider catalog.Provider,
	projectVersion version.Version,
) string {
	name = infoClean(name, infoTextLine)
	if name == "" {
		return ""
	}
	ref := name
	if infoProviderUsable(provider) {
		ref = provider.String() + ":" + name
	}
	if requested := infoProjectVersionText(projectVersion); requested != "" {
		ref += "@" + requested
	}
	return ref
}

// infoProjectVersionText reports the version a user requested as typed. A
// selector such as stable or beta names the request even when it infers a
// concrete build; an unversioned reference stays unversioned.
func infoProjectVersionText(value version.Version) string {
	if value == "" || value == version.Any || value.IsInvalid() {
		return ""
	}
	return infoClean(value.String(), infoTextLine)
}

// infoVersionText reports a concrete version. Selectors and invalid sentinels
// are not facts about a package and stay out of the document.
func infoVersionText(value version.Version) string {
	if value == "" || value.CanInfer() || value.IsInvalid() {
		return ""
	}
	return infoClean(value.String(), infoTextLine)
}

func infoProviderUsable(provider catalog.Provider) bool {
	return provider != catalog.ProviderUnspecified &&
		provider != catalog.ProviderUnknown
}

func infoProviderText(provider catalog.Provider) string {
	if !infoProviderUsable(provider) {
		return ""
	}
	return provider.String()
}

func infoNormalizedName(name string) string {
	return input.ToProjectName(name).String()
}

func infoFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func infoFirstNonEmptySlice[T any](slices ...[]T) []T {
	for _, slice := range slices {
		if len(slice) > 0 {
			return slice
		}
	}
	return nil
}

// infoTextLayout selects how much whitespace a sanitized value keeps.
type infoTextLayout uint8

const (
	// infoTextLine keeps one line and collapses whitespace runs.
	infoTextLine infoTextLayout = iota
	// infoTextProse keeps line structure.
	infoTextProse
	// infoTextPath keeps one line and its internal spacing.
	infoTextPath
)

// infoClean removes terminal controls from upstream text.
func infoClean(value string, layout infoTextLayout) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	value = ansi.Strip(value)
	var clean strings.Builder
	clean.Grow(len(value))
	for _, character := range value {
		if character == '\n' || character == '\t' {
			if layout != infoTextProse {
				clean.WriteByte(' ')
			} else if character == '\n' {
				clean.WriteRune(character)
			} else {
				clean.WriteString("    ")
			}
			continue
		}
		if character < 0x20 || (character >= 0x7f && character <= 0x9f) {
			continue
		}
		clean.WriteRune(character)
	}
	if layout == infoTextLine {
		return strings.Join(strings.Fields(clean.String()), " ")
	}
	return strings.TrimSpace(clean.String())
}
