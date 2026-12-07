package javaruntime

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/toolchain"
	"github.com/mclucy/lucy/java"
	"github.com/mclucy/lucy/log"
)

// Runtime is one installed Java runtime.
type Runtime struct {
	Home         string            `json:"home"`
	Executable   string            `json:"executable"`
	Version      string            `json:"version"`
	Major        int               `json:"major"`
	Distribution java.Distribution `json:"distribution,omitempty"`
	Implementor  string            `json:"implementor,omitempty"`
}

// Build names the build of r for people, for example "Eclipse Temurin" or
// "Homebrew".
func (r Runtime) Build() string {
	if r.Distribution != java.DistributionAny {
		return r.Distribution.Title()
	}
	if r.Implementor != "" {
		return r.Implementor
	}
	return "unbranded"
}

// Target is the Java major version and distribution that meet a requirement.
type Target struct {
	Major        int               `json:"major"`
	Distribution java.Distribution `json:"distribution,omitempty"`
}

// Check reports the Java runtime that a server runs on and how the runtime
// misses the requirement of the server.
//
//sumtype:decl
type Check interface {
	isCheck()
	// Satisfied reports whether a usable runtime meets the requirement.
	Satisfied() bool
	// Executable returns the java executable of the selected runtime, or "".
	Executable() string
	// Selected returns the selected runtime, or false when none is usable.
	Selected() (Runtime, bool)
	// Problems lists each way the selection misses the requirement.
	Problems() []string
	// Target returns the major version and distribution that meet the
	// requirement.
	Target() Target
}

// Configured is the selection that machine configuration makes. Runtime is
// the zero Runtime when the configured home is not usable.
type Configured struct {
	Home       string   `json:"home"`
	ConfigPath string   `json:"config_path"`
	Runtime    Runtime  `json:"runtime,omitzero"`
	Misses     []string `json:"problems,omitempty"`
	Goal       Target   `json:"target"`
}

// Installed is the closest installed runtime to the requirement.
type Installed struct {
	Runtime Runtime  `json:"runtime"`
	Misses  []string `json:"problems,omitempty"`
	Goal    Target   `json:"target"`
}

// Unavailable reports that no usable runtime is installed.
type Unavailable struct {
	Misses []string `json:"problems,omitempty"`
	Goal   Target   `json:"target"`
}

func (Configured) isCheck()  {}
func (Installed) isCheck()   {}
func (Unavailable) isCheck() {}

func (c Configured) Satisfied() bool {
	return c.Runtime.Executable != "" && len(c.Misses) == 0
}
func (c Configured) Executable() string { return c.Runtime.Executable }
func (c Configured) Selected() (Runtime, bool) {
	return c.Runtime, c.Runtime.Executable != ""
}
func (c Configured) Problems() []string { return c.Misses }
func (c Configured) Target() Target     { return c.Goal }

func (c Installed) Satisfied() bool           { return len(c.Misses) == 0 }
func (c Installed) Executable() string        { return c.Runtime.Executable }
func (c Installed) Selected() (Runtime, bool) { return c.Runtime, true }
func (c Installed) Problems() []string        { return c.Misses }
func (c Installed) Target() Target            { return c.Goal }

func (Unavailable) Satisfied() bool           { return false }
func (Unavailable) Executable() string        { return "" }
func (Unavailable) Selected() (Runtime, bool) { return Runtime{}, false }
func (u Unavailable) Problems() []string      { return u.Misses }
func (u Unavailable) Target() Target          { return u.Goal }

func (c Configured) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Kind       string   `json:"kind"`
		Home       string   `json:"home"`
		ConfigPath string   `json:"config_path"`
		Runtime    Runtime  `json:"runtime,omitzero"`
		Problems   []string `json:"problems,omitempty"`
		Target     Target   `json:"target"`
	}{
		Kind:       "configured",
		Home:       c.Home,
		ConfigPath: c.ConfigPath,
		Runtime:    c.Runtime,
		Problems:   c.Misses,
		Target:     c.Goal,
	})
}

func (c Installed) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Kind     string   `json:"kind"`
		Runtime  Runtime  `json:"runtime"`
		Problems []string `json:"problems,omitempty"`
		Target   Target   `json:"target"`
	}{
		Kind:     "installed",
		Runtime:  c.Runtime,
		Problems: c.Misses,
		Target:   c.Goal,
	})
}

func (u Unavailable) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Kind     string   `json:"kind"`
		Problems []string `json:"problems,omitempty"`
		Target   Target   `json:"target"`
	}{
		Kind:     "unavailable",
		Problems: u.Misses,
		Target:   u.Goal,
	})
}

// Config names the Java home that machine configuration selects.
type Config struct {
	Home       string
	ConfigPath string
}

// Select honors a configured Java home without fallback. Otherwise it picks the
// installed runtime that misses the fewest constraints, preferring the oldest
// major version that meets the Mojang advisory.
func Select(
	ctx context.Context,
	configured Config,
	req Requirement,
	logger *log.Logger,
	additionalHomes ...string,
) (Check, error) {
	goal := Target{Major: req.Target(), Distribution: req.Distribution}
	if configured.Home != "" {
		installation, err := toolchain.ProbeJava(ctx, configured.Home)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return Configured{
				Home:       configured.Home,
				ConfigPath: configured.ConfigPath,
				Misses: []string{fmt.Sprintf(
					"%s selects %s, which is not a usable Java runtime: %v",
					configured.ConfigPath,
					configured.Home,
					err,
				)},
				Goal: goal,
			}, nil
		}
		runtime := runtimeOf(installation)
		logger.Debug(
			"java selected",
			"home", runtime.Home,
			"major", runtime.Major,
			"reason", "configuration selects it",
		)
		return Configured{
			Home:       configured.Home,
			ConfigPath: configured.ConfigPath,
			Runtime:    runtime,
			Misses:     append(conflicts(req), req.Misses(runtime)...),
			Goal:       goal,
		}, nil
	}
	runtimes, err := Discover(ctx, logger, additionalHomes...)
	if err != nil {
		return nil, err
	}
	if len(runtimes) == 0 {
		return Unavailable{
			Misses: []string{"no Java runtime is installed"},
			Goal:   goal,
		}, nil
	}
	runtime := Choose(req, runtimes)
	logger.Debug(
		"java selected",
		"home", runtime.Home,
		"major", runtime.Major,
		"problems", len(req.Misses(runtime)),
		"reason", "closest installed runtime to the requirement",
	)
	return Installed{
		Runtime: runtime,
		Misses:  append(conflicts(req), req.Misses(runtime)...),
		Goal:    goal,
	}, nil
}

// HomesUnder lists the Java homes under a managed runtime directory. Each
// child directory that holds a runtime counts, including the macOS bundle
// layout. Pass the result to Discover or Select as additional homes.
func HomesUnder(root string) []string {
	return toolchain.JavaHomesUnder(root)
}

// Discover includes explicitly supplied homes in ordinary machine discovery.
func Discover(ctx context.Context, logger *log.Logger, additionalHomes ...string) ([]Runtime, error) {
	inventory, err := toolchain.DiscoverJava(ctx, additionalHomes...)
	if err != nil {
		return nil, err
	}
	for _, problem := range inventory.Problems {
		logger.Debug("java candidate unusable", "reason", problem)
	}
	runtimes := make([]Runtime, 0, len(inventory.Java))
	for _, installation := range inventory.Java {
		runtimes = append(runtimes, runtimeOf(installation))
	}
	return runtimes, nil
}

// Choose returns the runtime that misses the fewest parts of req. Among
// equal runtimes it prefers one that meets the Mojang advisory, then the
// oldest major version, then the newest update. runtimes must not be empty.
func Choose(req Requirement, runtimes []Runtime) Runtime {
	ranked := slices.Clone(runtimes)
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := &ranked[i], &ranked[j]
		return cmp.Or(
			cmp.Compare(len(req.Misses(*a)), len(req.Misses(*b))),
			compareBool(a.Major < req.Advisory, b.Major < req.Advisory),
			cmp.Compare(a.Major, b.Major),
			compareVersions(b.Version, a.Version),
			cmp.Compare(a.Home, b.Home),
		) < 0
	})
	return ranked[0]
}

// conflicts reports a requirement that no Java version meets.
func conflicts(req Requirement) []string {
	if _, ok := req.Lowest(); ok {
		return nil
	}
	sources := make([]string, len(req.Constraints))
	for i, c := range req.Constraints {
		sources[i] = c.Source() + " (" + c.Expression() + ")"
	}
	return []string{"no Java version meets every requirement: " + strings.Join(sources, ", ")}
}

// Misses describes each way runtime misses r. An empty result means runtime
// meets r.
func (r Requirement) Misses(runtime Runtime) []string {
	var found []string
	for _, c := range r.Unmet(runtime.Major) {
		found = append(found, c.Miss(runtime.Major))
	}
	if !r.Distribution.Accepts(runtime.Distribution) {
		found = append(found, fmt.Sprintf(
			"the Java runtime at %s is a %s build, not %s, which %s pins",
			runtime.Home,
			runtime.Build(),
			r.Distribution.Title(),
			document.ManifestFilename,
		))
	}
	return found
}

func runtimeOf(installation toolchain.JavaInstallation) Runtime {
	return Runtime{
		Home:         installation.Home,
		Executable:   installation.Java,
		Version:      installation.Version,
		Major:        installation.Major,
		Distribution: installation.Distribution,
		Implementor:  installation.Implementor,
	}
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// compareVersions orders Java version strings such as "21.0.5" and "21.0.13"
// by their numeric parts.
func compareVersions(a, b string) int {
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	}
	left, right := split(a), split(b)
	for i := range min(len(left), len(right)) {
		l, _ := strconv.Atoi(left[i])
		r, _ := strconv.Atoi(right[i])
		if c := cmp.Compare(l, r); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(left), len(right))
}
