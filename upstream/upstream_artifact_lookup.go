package upstream

import (
	"context"
	"errors"
	"fmt"

	"github.com/mclucy/lucy/catalog"
)

// ProviderError pairs a provider identity with the failure it reported.
type ProviderError struct {
	// Provider is the semantic upstream label shown to the user. The failed
	// runtime executor is a Registry or HashLookup implementation.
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
	// ServerSideByName reports the dedicated-server label of a project the
	// artifact descriptor names. Providers without side labels answer false.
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

// Failed reports the provider attempts that failed. When every attempt fails,
// the artifact has no identification rather than a clean miss.
type Failed struct {
	Errors []ProviderError
}

func (Failed) isLookup() {}

// errUnnamedMatch reports a provider that matched an artifact to a project it
// cannot name.
var errUnnamedMatch = errors.New("returned a match that names no project")

// LookupArtifacts resolves fingerprints to published releases in input order.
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

	type resolution struct {
		release  Release
		provider catalog.Provider
		failures []ProviderError
		matched  bool
	}
	resolutions := make([]resolution, len(fingerprints))
	pending := make([]int, len(fingerprints))
	for i := range pending {
		pending[i] = i
	}
	artifacts := make([]ArtifactFingerprint, len(pending))

	for _, lookup := range lookups {
		if len(pending) == 0 {
			break
		}
		for k, i := range pending {
			artifacts[k] = fingerprints[i]
		}
		answers := lookup.ReleasesByHash(ctx, artifacts[:len(pending)])
		provider := lookup.Provider()
		unresolved := pending[:0]
		for k, position := range pending {
			var answer ArtifactReleaseLookup
			if k < len(answers) {
				answer = answers[k]
			}
			state := &resolutions[position]
			switch {
			case answer.Err != nil:
				state.failures = append(
					state.failures,
					ProviderError{Provider: provider, Err: answer.Err},
				)
				unresolved = append(unresolved, position)
			case answer.Matched:
				// A release that names no project cannot identify the
				// artifact, so a later provider still gets a chance.
				if answer.Release.Ref.Name == "" {
					state.failures = append(
						state.failures,
						ProviderError{Provider: provider, Err: errUnnamedMatch},
					)
					unresolved = append(unresolved, position)
					continue
				}
				if accept != nil && !accept(answer.Release) {
					unresolved = append(unresolved, position)
					continue
				}
				state.release = answer.Release
				state.provider = provider
				state.matched = true
			default:
				unresolved = append(unresolved, position)
			}
		}
		pending = unresolved
	}

	outcomes := make([]Lookup, len(fingerprints))
	for i, resolution := range resolutions {
		switch {
		case resolution.matched:
			outcomes[i] = Resolved{
				Release:  resolution.release,
				Provider: resolution.provider,
				Errors:   resolution.failures,
			}
		case len(resolution.failures) > 0:
			outcomes[i] = Failed{Errors: resolution.failures}
		default:
			outcomes[i] = Miss{}
		}
	}
	return outcomes
}
