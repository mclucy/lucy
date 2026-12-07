package upstream

import (
	"context"
	"errors"
	"fmt"

	"github.com/mclucy/lucy/catalog"
)

// ProviderError pairs a provider identity with the failure it reported.
type ProviderError struct {
	// Provider identifies the semantic upstream label for user-facing diagnostics.
	// The failed runtime executor is a Registry or HashLookup implementation.
	Provider catalog.Provider
	Err      error
}

func (e ProviderError) Error() string {
	return fmt.Sprintf("%s: %v", e.Provider.String(), e.Err)
}

func (e ProviderError) Unwrap() error {
	return e.Err
}

// HashLookup identifies artifact content. Implementations answer every
// fingerprint in input order; a single lookup is a batch of one.
type HashLookup interface {
	Provider() catalog.Provider
	ReleasesByHash(
		ctx context.Context,
		artifacts []ArtifactFingerprint,
	) []ArtifactReleaseLookup
	// ServerSideByName reports the dedicated-server label of a project name
	// the artifact descriptor provides. Providers that publish no side labels
	// answer found=false.
	ServerSideByName(
		ctx context.Context,
		name string,
	) (ProjectServerSide, bool, error)
}

// ArtifactReleaseLookup is one provider's batch answer for one fingerprint.
type ArtifactReleaseLookup struct {
	Release Release
	Matched bool
	Err     error
}

// Lookup is the outcome of resolving one artifact fingerprint.
//
//sumtype:decl
type Lookup interface{ isLookup() }

// Resolved names the release the artifact was published as. Errors holds the
// provider attempts that failed before this one identified the artifact.
type Resolved struct {
	Release  Release
	Provider catalog.Provider
	Errors   []ProviderError
}

func (Resolved) isLookup() {}

// Miss reports that no configured provider identified the artifact.
type Miss struct{}

func (Miss) isLookup() {}

// Failed reports the provider attempts that did not identify the artifact.
// When every attempt fails, the artifact has no identification rather than a
// clean miss.
type Failed struct {
	Errors []ProviderError
}

func (Failed) isLookup() {}

// errUnnamedMatch reports a provider that matched an artifact to a project it
// cannot name.
var errUnnamedMatch = errors.New("returned a match that names no project")

// LookupArtifacts resolves fingerprints to published releases in input order.
// It returns one outcome per input, or nil when there are none.
//
// Lookups run in policy order. After each lookup only the fingerprints it did
// not resolve continue to the next one, so a provider is asked about an
// artifact only while no earlier provider has identified it. A lookup failure
// is recorded against just the fingerprints that lookup was asked about, and
// resolution continues with later lookups. A matched release must name its
// project; an unnamed match leaves the fingerprint unresolved for later
// lookups. accept further filters a named release, and a nil accept accepts
// every named match.
func LookupArtifacts(
	ctx context.Context,
	fingerprints []ArtifactFingerprint,
	lookups []HashLookup,
	accept func(Release) bool,
) []Lookup {
	if len(fingerprints) == 0 {
		return nil
	}

	releases := make([]Release, len(fingerprints))
	providers := make([]catalog.Provider, len(fingerprints))
	failures := make([][]ProviderError, len(fingerprints))
	matched := make([]bool, len(fingerprints))
	pending := len(fingerprints)
	positions := make([]int, 0, len(fingerprints))
	pendingArtifacts := make([]ArtifactFingerprint, 0, len(fingerprints))

	for _, lookup := range lookups {
		if pending == 0 {
			break
		}
		artifacts := fingerprints
		if pending != len(fingerprints) {
			positions = positions[:0]
			pendingArtifacts = pendingArtifacts[:0]
			for i := range fingerprints {
				if matched[i] {
					continue
				}
				positions = append(positions, i)
				pendingArtifacts = append(pendingArtifacts, fingerprints[i])
			}
			artifacts = pendingArtifacts
		} else {
			positions = positions[:0]
			for i := range fingerprints {
				positions = append(positions, i)
			}
		}

		answers := lookup.ReleasesByHash(ctx, artifacts)
		provider := lookup.Provider()
		for k, answer := range answers {
			position := positions[k]
			switch {
			case answer.Err != nil:
				failures[position] = append(
					failures[position],
					ProviderError{Provider: provider, Err: answer.Err},
				)
			case answer.Matched:
				// A release that names no project cannot identify the
				// artifact, so a later provider still gets a chance.
				if answer.Release.Ref.Name == "" {
					failures[position] = append(
						failures[position],
						ProviderError{Provider: provider, Err: errUnnamedMatch},
					)
					continue
				}
				if accept != nil && !accept(answer.Release) {
					continue
				}
				releases[position] = answer.Release
				providers[position] = provider
				matched[position] = true
				pending--
			}
		}
	}

	outcomes := make([]Lookup, len(fingerprints))
	for i := range outcomes {
		switch {
		case matched[i]:
			outcomes[i] = Resolved{
				Release:  releases[i],
				Provider: providers[i],
				Errors:   failures[i],
			}
		case len(failures[i]) > 0:
			outcomes[i] = Failed{Errors: failures[i]}
		default:
			outcomes[i] = Miss{}
		}
	}
	return outcomes
}
