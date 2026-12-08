package depgraph

import (
	"fmt"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	serverpkg "github.com/mclucy/lucy/server"
)

// Load builds the package graph from the workspace lock. A missing or
// unreadable lock is an error: the graph has no live-observation fallback.
func Load(workDir string) (*Graph, error) {
	lock, err := LoadLock(workDir)
	if err != nil {
		return nil, err
	}
	return Build(lock), nil
}

// LoadLock reads the workspace lock. A missing or unreadable lock is an error.
func LoadLock(workDir string) (*document.Lock, error) {
	lock, err := document.LockFile(workDir).Read()
	if err != nil {
		return nil, fmt.Errorf(
			"read %s: %w; run `lucy install` or `lucy init` first",
			document.LockFilename,
			err,
		)
	}
	return lock, nil
}

// EcosystemFromLock reports the ecosystem that scopes the server runtime.
// Server packages come first; the bootstrap inputs name the loader when the
// runtime has no packages of its own. It returns EcosystemUnspecified when
// the evidence disagrees.
func EcosystemFromLock(lock *document.Lock) catalog.Ecosystem {
	var found catalog.Ecosystem
	for _, pkg := range lock.Packages {
		if pkg.Environment != serverpkg.EnvironmentServer ||
			pkg.Ecosystem == catalog.EcosystemUnspecified {
			continue
		}
		if found != catalog.EcosystemUnspecified && found != pkg.Ecosystem {
			return catalog.EcosystemUnspecified
		}
		found = pkg.Ecosystem
	}
	if found != catalog.EcosystemUnspecified {
		return found
	}
	for _, input := range lock.Server.Inputs {
		for _, module := range input.Modules {
			if module.Ecosystem == catalog.EcosystemUnspecified {
				continue
			}
			if found != catalog.EcosystemUnspecified && found != module.Ecosystem {
				return catalog.EcosystemUnspecified
			}
			found = module.Ecosystem
		}
	}
	return found
}
