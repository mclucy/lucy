package install

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	documentpkg "github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/version"
)

const mcdrPyPIURL = "https://pypi.org/pypi/mcdreforged/json"

// resolveMCDRVersion picks the MCDReforged version recorded in the lock. A
// floating selector keeps the locked version; otherwise the latest stable
// release comes from PyPI metadata, without touching the local Python.
func (s *Service) resolveMCDRVersion(
	ctx context.Context,
	request version.Version,
	previous *documentpkg.Lock,
	offline bool,
) (version.Version, error) {
	if !isFloating(request) {
		return request, nil
	}
	if previous != nil && previous.MCDR != nil {
		return previous.MCDR.Version, nil
	}
	if offline {
		return "", fmt.Errorf(
			"MCDReforged version %q needs network metadata; run online or pin mcdr.version",
			request,
		)
	}
	return s.latestMCDRVersion(ctx)
}

func (s *Service) latestMCDRVersion(ctx context.Context) (version.Version, error) {
	var document struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := s.source.Metadata(ctx, mcdrPyPIURL, &document); err != nil {
		return "", fmt.Errorf("look up MCDReforged releases: %w", err)
	}
	raw := strings.TrimSpace(document.Info.Version)
	if raw == "" {
		return "", fmt.Errorf("MCDReforged releases carry no version")
	}
	engine, err := version.NewEngine(version.DialectMCDR)
	if err != nil {
		return "", err
	}
	if _, err := engine.ParseVersion(version.Version(raw)); err != nil {
		return "", fmt.Errorf("MCDReforged release version %q is not usable: %w", raw, err)
	}
	return version.Version(raw), nil
}

// mcdrPythonRequirements returns the Python distribution requirements of
// the enabled plugins selected by the lock.
func mcdrPythonRequirements(d *documentpkg.Lock) []string {
	if d == nil || d.MCDR == nil {
		return nil
	}
	var requirements []string
	for _, p := range d.Packages {
		if !p.Enabled() {
			continue
		}
		for _, m := range p.Modules {
			for _, dependency := range m.Dependencies {
				if dependency.Role != catalog.DependencyPython {
					continue
				}
				id := strings.TrimSpace(dependency.ID)
				if id == "" || strings.EqualFold(id, "mcdreforged") {
					continue
				}
				requirements = append(requirements, id)
			}
		}
	}
	slices.Sort(requirements)
	return slices.Compact(requirements)
}
