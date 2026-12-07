package info

import (
	"cmp"
	"fmt"
	"slices"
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
		infoEntryCommon: infoCommonFromMetadata(
			metadata,
			ref.Name.String(),
			infoProjectRef(ref.Name.String(), ref.Provider, requested),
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
		remote := match.Metadata
		merged := catalog.Metadata{
			Title:   infoFirstNonEmpty(remote.Title, metadata.Title),
			Brief:   infoFirstNonEmpty(remote.Brief, metadata.Brief),
			License: infoFirstNonEmpty(remote.License, metadata.License),
			Authors: infoFirstNonEmptySlice(remote.Authors, metadata.Authors),
			URLs:    infoFirstNonEmptySlice(remote.URLs, metadata.URLs),
		}
		// The description is one unit: never mix one document's text with
		// another document's URL.
		if remote.Description != "" || remote.DescriptionURL != "" {
			merged.Description = remote.Description
			merged.DescriptionURL = remote.DescriptionURL
		} else {
			merged.Description = metadata.Description
			merged.DescriptionURL = metadata.DescriptionURL
		}
		metadata = merged
	}
	fallbackName := local.Ref.Name.String()
	if upstreamRef != nil {
		fallbackName = infoFirstNonEmpty(upstreamRef.Name.String(), fallbackName)
	}
	ref := infoProjectRef(
		local.Ref.Name.String(), local.Ref.Provider, local.Ref.Version)
	var upstreamInfo *infoUpstream
	if upstreamRef != nil {
		ref = infoProjectRef(
			upstreamRef.Name.String(), upstreamRef.Provider,
			upstreamRef.Version)
		upstreamInfo = &infoUpstream{
			Ref: infoProjectRef(
				upstreamRef.Name.String(), upstreamRef.Provider, version.Any),
			Version: infoVersionText(upstreamRef.Version),
		}
	}
	needs, optional, dependencies := infoArtifactDependencies(local.Dependencies)
	return infoArchiveEntry{
		infoEntryCommon: infoCommonFromMetadata(metadata, fallbackName, ref),
		Identity:        infoArtifactIdentity(local),
		Upstream:        upstreamInfo,
		Needs:           needs,
		Optional:        optional,
		Dependencies:    dependencies,
	}
}

// infoCommonFromMetadata projects the fields both entry variants share.
func infoCommonFromMetadata(metadata catalog.Metadata, fallbackName string, ref string) infoEntryCommon {
	return newInfoEntryCommon(
		infoTitle(metadata.Title, fallbackName),
		infoClean(metadata.Brief, infoTextLine),
		ref,
		infoClean(metadata.License, infoTextLine),
		infoClean(metadata.Description, infoTextProse),
		infoAuthors(metadata.Authors),
		infoLinks(metadata),
	)
}

func infoArtifactIdentity(local artifact.PackageInfo) infoIdentity {
	provider := infoProviderText(local.Ref.Provider)
	ecosystem := ""
	if local.Ref.Ecosystem != catalog.EcosystemUnspecified {
		ecosystem = local.Ref.Ecosystem.String()
	}
	return infoIdentity{
		Name:      infoClean(local.Ref.Name.String(), infoTextLine),
		Version:   infoVersionText(local.Ref.Version),
		Provider:  provider,
		Ecosystem: ecosystem,
	}
}

func infoTitle(title, fallback string) string {
	if title = infoClean(title, infoTextLine); title != "" {
		return title
	}
	return infoHumanTitle(fallback)
}

func infoHumanTitle(name string) string {
	cleaned := infoClean(strings.NewReplacer("-", " ", "_", " ").Replace(name), infoTextLine)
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

func infoLinks(metadata catalog.Metadata) []infoLink {
	type candidate struct {
		rank int
		link infoLink
	}
	candidates := make([]candidate, 0, len(metadata.URLs)+1)
	add := func(spec infoLinkSpec, label, raw string) {
		candidates = append(candidates, candidate{
			rank: spec.rank,
			link: spec.zero.withBase(infoLinkBase{Label: label, URL: raw}),
		})
	}
	for _, url := range metadata.URLs {
		raw := infoClean(url.URL, infoTextLine)
		if raw == "" {
			continue
		}
		spec, ok := infoLinkSpecs[url.Type]
		if !ok {
			spec = infoLinkOtherSpec
		}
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
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		return cmp.Compare(a.rank, b.rank)
	})

	links := make([]infoLink, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		raw := candidate.link.base().URL
		if _, exists := seen[raw]; exists {
			continue
		}
		seen[raw] = struct{}{}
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
			Ref: ref, Constraint: infoConstraintText(dependency.Constraint),
		}
		var projected infoDependency
		delivery := infoDependencyDelivery(dependency.Delivery)
		switch dependency.Role {
		case catalog.DependencyEmbedded:
			kind := infoDependencyBundledKind
			if !dependency.Mandatory {
				kind = infoDependencyBundledOptionalKind
			}
			projected = infoDependencyBundled{
				infoDependencyBase: base.withKind(kind),
				Required:           dependency.Mandatory,
			}
		case catalog.DependencyServerProvided:
			kind := infoDependencyServerKind
			if !dependency.Mandatory {
				kind = infoDependencyServerOptionalKind
			}
			projected = infoDependencyServer{
				infoDependencyBase: base.withKind(kind),
				Required:           dependency.Mandatory,
			}
		case catalog.DependencyIncompatible:
			base.Constraint = infoConstraintText(dependency.Constraint.Negate())
			projected = infoDependencyIncompatible{
				infoDependencyBase: base.withKind(
					infoDependencyNegativeKind(delivery, "incompatible"),
				),
				Delivery: delivery,
			}
		case catalog.DependencyConflict:
			base.Constraint = infoConstraintText(dependency.Constraint.Negate())
			projected = infoDependencyConflict{
				infoDependencyBase: base.withKind(
					infoDependencyNegativeKind(delivery, "conflict"),
				),
				Delivery: delivery,
			}
		case catalog.DependencyRequired:
			projected = infoDependencyRequired{base.withKind(infoDependencyRequiredKind)}
			needs = append(needs, projected)
		case catalog.DependencyUnknown, catalog.DependencyOptional,
			catalog.DependencyRecommended, catalog.DependencySuggested,
			catalog.DependencyPython:
			if dependency.Mandatory {
				projected = infoDependencyRequired{
					base.withKind(infoDependencyRequiredKind),
				}
				needs = append(needs, projected)
				break
			}
			projected = infoDependencyOptional{base.withKind(infoDependencyOptionalKind)}
			optional = append(optional, projected)
		default:
			projected = infoDependencyOptional{base.withKind(infoDependencyOptionalKind)}
			optional = append(optional, projected)
		}
		all = append(all, projected)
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
	if provider := infoProviderText(ref.Provider); provider != "" {
		return provider + ":" + name
	}
	return name
}

func infoProjectRef(name string, provider catalog.Provider, projectVersion version.Version) string {
	name = infoClean(name, infoTextLine)
	if name == "" {
		return ""
	}
	ref := name
	if provider := infoProviderText(provider); provider != "" {
		ref = provider + ":" + name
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

// infoProviderText removes terminal controls from a provider that is shown.
func infoProviderText(provider catalog.Provider) string {
	if !infoProviderUsable(provider) {
		return ""
	}
	return infoClean(provider.String(), infoTextLine)
}

func infoNormalizedName(name string) string {
	return input.ToProjectName(name).String()
}

func infoProviderLabel(provider catalog.Provider) string {
	if !infoProviderUsable(provider) {
		return "the provider"
	}
	return provider.Title()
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
		switch {
		case character == '\n' && layout == infoTextProse:
			clean.WriteRune(character)
		case character == '\t' && layout == infoTextProse:
			clean.WriteString("    ")
		case character == '\n' || character == '\t':
			clean.WriteByte(' ')
		case character < 0x20 || (character >= 0x7f && character <= 0x9f):
		default:
			clean.WriteRune(character)
		}
	}
	if layout == infoTextLine {
		return strings.Join(strings.Fields(clean.String()), " ")
	}
	return strings.TrimSpace(clean.String())
}
