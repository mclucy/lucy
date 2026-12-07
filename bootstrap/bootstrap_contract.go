package bootstrap

import (
	"fmt"
	"path/filepath"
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

// validateContract resolves the declared outputs of a locked server and rejects
// a locked input that collides with a generated output or with a scope of
// another zone.
func validateContract(locked document.LockedServer) (map[string]OutputSpec, []OutputSpec, error) {
	contract, err := methodContractFor(locked.Bootstrap)
	if err != nil {
		return nil, nil, err
	}
	generated, scopes, err := contract.outputs(locked)
	if err != nil {
		return nil, nil, err
	}
	placed, err := inputPaths(locked)
	if err != nil {
		return nil, nil, err
	}

	exact := make(map[string]OutputSpec, len(generated)+len(placed))
	for _, gen := range generated {
		gen.Path = filepath.ToSlash(filepath.Clean(gen.Path))
		exact[gen.Path] = gen
	}

	inputZone := contract.inputZone
	if inputZone == nil {
		inputZone = managedInput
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
		exact[clean] = OutputSpec{Path: clean, Zone: zone}
	}
	return exact, scopes, nil
}

// resolveOutputs returns the declared exact outputs, the optional exact outputs,
// and the scopes of a locked server.
func resolveOutputs(locked document.LockedServer) (
	exact, optional map[string]OutputSpec,
	scopes []OutputSpec,
	err error,
) {
	exact, scopes, err = validateContract(locked)
	if err != nil {
		return nil, nil, nil, err
	}
	contract, err := methodContractFor(locked.Bootstrap)
	if err != nil {
		return nil, nil, nil, err
	}
	if contract.optional != nil {
		optional = contract.optional(locked)
	}
	return exact, optional, scopes, nil
}
