package bisect

import (
	"context"
	"errors"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/depgraph"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/workspace/identify"
)

// selectCandidates returns the manifest requirements a session may toggle,
// ordered so a package always follows the packages it depends on. doc is the
// recovered snapshot the session records as its original; dependency loading
// may take long enough that start must revalidate the file before publishing.
func selectCandidates(
	ctx context.Context,
	lookup identify.HashLookup,
	workDir string,
	doc *document.Manifest,
) ([]Mod, error) {
	_, _ = ctx, lookup
	lock, err := depgraph.LoadLock(workDir)
	if err != nil {
		return nil, err
	}
	fingerprint, err := doc.Fingerprint()
	if err != nil {
		return nil, err
	}
	if lock.ManifestFingerprint != fingerprint {
		return nil, errors.New(
			"lock does not describe the current manifest; run `lucy install` before `lucy bisect start`",
		)
	}
	graph := depgraph.Build(lock)

	var mods []Mod
	seen := make(map[string]bool)
	for _, root := range graph.OrderedArtifacts() {
		for _, reference := range root.Requirements {
			if !requirementEnabled(
				doc,
				root.Environment,
				root.Ecosystem,
				reference,
			) {
				continue
			}
			mod := Mod{
				Environment: root.Environment,
				Ecosystem:   root.Ecosystem,
				Reference:   reference,
				Version:     root.Version,
			}
			key := string(mod.Environment) + "|" +
				string(mod.Ecosystem) + "|" + mod.Reference
			if seen[key] {
				continue
			}
			seen[key] = true
			mods = append(mods, mod)
		}
	}
	return mods, nil
}

// requirementEnabled reports whether the manifest still enables the given
// requirement entry.
func requirementEnabled(
	doc *document.Manifest,
	environment server.Environment,
	ecosystem catalog.Ecosystem,
	reference string,
) bool {
	var packages map[string]document.Requirement
	switch environment {
	case server.EnvironmentServer:
		if doc.Server.Packages == nil {
			return false
		}
		packages = doc.Server.Packages[ecosystem]
	case server.EnvironmentMCDR:
		if doc.MCDR == nil {
			return false
		}
		packages = doc.MCDR.Packages
	default:
		return false
	}
	requirement, ok := packages[reference]
	return ok && (requirement.State == document.RequirementEnabled)
}
