package bootstrap

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/document"
)

// OutputZone is the ownership zone of one bootstrap output.
type OutputZone string

const (
	// ZoneManaged outputs belong to Lucy and are verified, pruned, and
	// protected against local modification.
	ZoneManaged OutputZone = "managed"
	// ZoneSeed outputs are created only when missing; later content is
	// user-owned and never clobbered or pruned.
	ZoneSeed OutputZone = "seed"
	// ZoneBootstrapOnly outputs exist only while the method runs and are
	// never committed to the workspace runtime.
	ZoneBootstrapOnly OutputZone = "bootstrap-only"
)

// Valid reports whether z is one of the declared zones.
func (z OutputZone) Valid() bool {
	switch z {
	case ZoneManaged, ZoneSeed, ZoneBootstrapOnly:
		return true
	}
	return false
}

// OutputSpec describes a declared exact output path or bounded directory scope.
type OutputSpec struct {
	// Path is the server-relative exact path (if exact).
	Path string `json:"path,omitempty"`
	// Scope is the server-relative bounded directory prefix (if dynamic).
	Scope string `json:"scope,omitempty"`
	// Zone is the ownership zone of matching files.
	Zone OutputZone `json:"zone"`
}

// Output describes one file in a staged image. Paths are server-relative.
type Output struct {
	// ServerPath is the server-relative path.
	ServerPath string `json:"path"`
	// SHA256 is the hexadecimal SHA-256 digest of the file contents.
	SHA256 string `json:"sha256"`
	// Mode is the file permission bits.
	Mode uint32 `json:"mode"`
	// Zone is the ownership zone.
	Zone OutputZone `json:"zone"`
}

// WorkspacePath returns the workspace-relative path of o below directory. A
// handcrafted lock may omit the directory, which means the workspace root.
func (o Output) WorkspacePath(directory string) string {
	if directory == "" {
		directory = "."
	}
	return filepath.ToSlash(filepath.Join(directory, filepath.FromSlash(o.ServerPath)))
}

// validateContract checks the locked server's bootstrap method, locked inputs, and declared outputs.
// It detects and rejects:
// - Unsupported bootstrap methods.
// - Collisions between locked inputs or with generated outputs, such as a loader library.
// - Overlaps where an exact input or output conflicts with a scope zone.
// - Overlaps between scopes with conflicting zones.
func validateContract(locked document.LockedServer) (map[string]OutputSpec, []OutputSpec, error) {
	contract, err := methodContractFor(locked.Bootstrap)
	if err != nil {
		return nil, nil, err
	}
	generated, scopes, err := contract.outputs(locked)
	if err != nil {
		return nil, nil, err
	}
	for i := range scopes {
		sc := filepath.ToSlash(filepath.Clean(scopes[i].Scope))
		if !strings.HasSuffix(sc, "/") {
			sc += "/"
		}
		scopes[i].Scope = sc
	}

	placed, err := inputPaths(locked)
	if err != nil {
		return nil, nil, err
	}

	exact := make(map[string]OutputSpec, len(generated)+len(placed))
	for i := range generated {
		gen := &generated[i]
		gen.Path = filepath.ToSlash(filepath.Clean(gen.Path))
		exact[gen.Path] = *gen
	}

	inputZone := contract.inputZone
	if inputZone == nil {
		inputZone = func(string) OutputZone { return ZoneManaged }
	}
	for _, clean := range placed {
		zone := inputZone(clean)
		// A Maven input can land on the generated loader library.
		if gen, ok := exact[clean]; ok {
			return nil, nil, fmt.Errorf(
				"collision between locked input and generated bootstrap output claiming %q "+
					"(input zone %s vs generated zone %s)",
				clean, zone, gen.Zone,
			)
		}

		for _, sc := range scopes {
			if strings.HasPrefix(clean, sc.Scope) && zone != sc.Zone {
				return nil, nil, fmt.Errorf(
					"locked input %q (%s) conflicts with bootstrap scope %q (%s)",
					clean, zone, sc.Scope, sc.Zone,
				)
			}
		}

		exact[clean] = OutputSpec{
			Path: clean,
			Zone: zone,
		}
	}

	for _, gen := range generated {
		for _, sc := range scopes {
			if strings.HasPrefix(gen.Path, sc.Scope) && gen.Zone != sc.Zone {
				return nil, nil, fmt.Errorf(
					"generated output %q (%s) conflicts with bootstrap scope %q (%s)",
					gen.Path, gen.Zone, sc.Scope, sc.Zone,
				)
			}
		}
	}

	for i := range scopes {
		for j := i + 1; j < len(scopes); j++ {
			s1 := scopes[i]
			s2 := scopes[j]
			if strings.HasPrefix(s1.Scope, s2.Scope) || strings.HasPrefix(s2.Scope, s1.Scope) {
				if s1.Zone != s2.Zone {
					return nil, nil, fmt.Errorf(
						"conflicting overlapping bootstrap scopes: %q (%s) vs %q (%s)",
						s1.Scope, s1.Zone, s2.Scope, s2.Zone,
					)
				}
			}
		}
	}

	return exact, scopes, nil
}

// OutputSpecs reports the declared output paths and bounded scopes of a locked server.
func OutputSpecs(locked document.LockedServer) []OutputSpec {
	exact, scopes, err := validateContract(locked)
	if err != nil {
		return nil
	}
	specs := make([]OutputSpec, 0, len(exact)+len(scopes))
	for _, spec := range exact {
		specs = append(specs, spec)
	}
	specs = append(specs, scopes...)
	slices.SortFunc(specs, func(a, b OutputSpec) int {
		if a.Path != "" && b.Path != "" {
			return strings.Compare(a.Path, b.Path)
		}
		if a.Path != "" {
			return -1
		}
		if b.Path != "" {
			return 1
		}
		return strings.Compare(a.Scope, b.Scope)
	})
	return specs
}
