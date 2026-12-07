// Package javaruntime decides which Java runtime a server runs on and how
// that runtime misses the requirement of the locked server. Every miss is a
// warning: Lucy never refuses to run a server because of its Java runtime.
package javaruntime

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/java"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/version"
)

// dependencyID is the dependency name that package descriptors use for the
// Java runtime.
const dependencyID = "java"

// newestJava bounds the search for a major version that meets every
// constraint.
const newestJava = 99

// Constraint is one condition on the Java major version.
//
//sumtype:decl
type Constraint interface {
	isConstraint()
	// Accepts reports whether major meets the constraint.
	Accepts(major int) bool
	// Miss describes how major fails the constraint.
	Miss(major int) string
	// Source names who sets the condition.
	Source() string
	// Expression is the condition as its source writes it.
	Expression() string
}

// Advisory is the Java version that Mojang recommends as a minimum.
type Advisory struct {
	From    string `json:"source"`
	Minimum int    `json:"minimum"`
}

// Pin is the exact Java major version the manifest selects.
type Pin struct {
	From  string `json:"source"`
	Major int    `json:"major"`
}

// Incompatible is a package range that rejects the runtime.
type Incompatible struct {
	From    string `json:"source"`
	Range   string `json:"range"`
	dialect version.Dialect
}

// Package is a package range that requires the runtime.
type Package struct {
	From    string `json:"source"`
	Range   string `json:"range"`
	dialect version.Dialect
}

func (Advisory) isConstraint()     {}
func (Pin) isConstraint()          {}
func (Incompatible) isConstraint() {}
func (Package) isConstraint()      {}

func (a Advisory) Source() string     { return a.From }
func (a Advisory) Expression() string { return ">=" + strconv.Itoa(a.Minimum) }
func (a Advisory) Accepts(major int) bool {
	return major >= a.Minimum
}

func (a Advisory) Miss(major int) string {
	return fmt.Sprintf(
		"Java %d is older than the Java version that Mojang recommends for %s (%s)",
		major,
		a.From,
		a.Expression(),
	)
}

func (a Advisory) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Kind    string `json:"kind"`
		Source  string `json:"source"`
		Minimum int    `json:"minimum"`
	}{
		Kind:    "advisory",
		Source:  a.From,
		Minimum: a.Minimum,
	})
}

func (p Pin) Source() string     { return p.From }
func (p Pin) Expression() string { return strconv.Itoa(p.Major) }
func (p Pin) Accepts(major int) bool {
	return major == p.Major
}

func (p Pin) Miss(major int) string {
	return fmt.Sprintf("Java %d is not Java %s, which %s pins", major, p.Expression(), p.From)
}

func (p Pin) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Kind   string `json:"kind"`
		Source string `json:"source"`
		Major  int    `json:"major"`
	}{
		Kind:   "pin",
		Source: p.From,
		Major:  p.Major,
	})
}

func (i Incompatible) Source() string     { return i.From }
func (i Incompatible) Expression() string { return i.Range }
func (i Incompatible) Accepts(major int) bool {
	matched, _ := matchConstraint(i.Range, i.dialect, major)
	return !matched
}

func (i Incompatible) Miss(major int) string {
	return fmt.Sprintf("%s is incompatible with Java %s", i.From, i.Range)
}

func (i Incompatible) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Kind   string `json:"kind"`
		Source string `json:"source"`
		Range  string `json:"range"`
	}{
		Kind:   "incompatible",
		Source: i.From,
		Range:  i.Range,
	})
}

func (p Package) Source() string     { return p.From }
func (p Package) Expression() string { return p.Range }
func (p Package) Accepts(major int) bool {
	matched, _ := matchConstraint(p.Range, p.dialect, major)
	return matched
}

func (p Package) Miss(major int) string {
	return fmt.Sprintf("%s requires Java %s", p.From, p.Range)
}

func (p Package) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Kind   string `json:"kind"`
		Source string `json:"source"`
		Range  string `json:"range"`
	}{
		Kind:   "package",
		Source: p.From,
		Range:  p.Range,
	})
}

func matchConstraint(expression string, dialect version.Dialect, major int) (bool, error) {
	return version.Match(expression, version.Version(strconv.Itoa(major)), dialect)
}

// Requirement is the Java runtime that a locked server asks for.
type Requirement struct {
	// Advisory is the major version that Mojang recommends.
	Advisory int `json:"advisory"`
	// Version is the major version that the manifest pins; zero follows the
	// constraints.
	Version int `json:"version,omitempty"`
	// Distribution is the distribution that the manifest pins; empty accepts
	// every build.
	Distribution java.Distribution `json:"distribution,omitempty"`
	Constraints  []Constraint      `json:"constraints"`
}

// RequirementOf combines the Java inputs that lock records: the Mojang
// advisory, the manifest pin, and the Java requirements of the enabled
// packages.
func RequirementOf(lock *document.Lock, logger *log.Logger) Requirement {
	settings := lock.Server.Java
	r := Requirement{
		Advisory:     settings.Advisory,
		Version:      settings.Selection.Major(),
		Distribution: settings.Selection.Distribution(),
	}
	advisory := settings.Advisory
	add := func(c Constraint) {
		key := constraintKey(c)
		if slices.ContainsFunc(r.Constraints, func(known Constraint) bool {
			return constraintKey(known) == key
		}) {
			return
		}
		r.Constraints = append(r.Constraints, c)
	}
	add(Advisory{
		From:    "Minecraft " + lock.Server.Minecraft.String(),
		Minimum: advisory,
	})
	if pinned := r.Version; pinned != 0 {
		add(Pin{
			From:  document.ManifestFilename,
			Major: pinned,
		})
	}
	for i := range lock.Packages {
		p := &lock.Packages[i]
		if !p.Enabled() {
			continue
		}
		for _, m := range p.Modules {
			for _, dep := range m.Dependencies {
				if c, ok := packageConstraint(m, dep, advisory, logger); ok {
					add(c)
				}
			}
		}
	}
	return r
}

func constraintKey(c Constraint) string {
	return fmt.Sprintf("%T\x00%s\x00%s", c, c.Source(), c.Expression())
}

func packageConstraint(
	m catalog.DescriptorModule,
	dep catalog.DescriptorDependency,
	advisory int,
	logger *log.Logger,
) (Constraint, bool) {
	if dep.ID != dependencyID || dep.Constraint == "" {
		return nil, false
	}
	from := m.ID + " " + m.Version.String()
	var c Constraint
	switch dep.Role {
	case catalog.DependencyRequired:
		c = Package{From: from, Range: dep.Constraint, dialect: m.VersionDialect}
	case catalog.DependencyIncompatible:
		c = Incompatible{From: from, Range: dep.Constraint, dialect: m.VersionDialect}
	case catalog.DependencyUnknown, catalog.DependencyOptional,
		catalog.DependencyRecommended, catalog.DependencySuggested,
		catalog.DependencyConflict, catalog.DependencyEmbedded,
		catalog.DependencyServerProvided, catalog.DependencyPython:
		return nil, false
	default:
		return nil, false
	}
	if _, err := matchConstraint(dep.Constraint, m.VersionDialect, advisory); err != nil {
		logger.Debug(
			"java requirement ignored",
			"module", m.ID,
			"constraint", dep.Constraint,
			"reason", err,
		)
		return nil, false
	}
	return c, true
}

// Unmet returns the constraints that Java major fails.
func (r Requirement) Unmet(major int) []Constraint {
	var unmet []Constraint
	for _, c := range r.Constraints {
		if !c.Accepts(major) {
			unmet = append(unmet, c)
		}
	}
	return unmet
}

// Lowest returns the oldest major version that meets every constraint, and
// false when no version does.
func (r Requirement) Lowest() (int, bool) {
	for major := document.MinimumJava; major <= newestJava; major++ {
		if len(r.Unmet(major)) == 0 {
			return major, true
		}
	}
	return 0, false
}

// Target returns the major version to install: the pin, else the oldest
// version that meets every constraint, else the advisory.
func (r Requirement) Target() int {
	if r.Version != 0 {
		return r.Version
	}
	if lowest, ok := r.Lowest(); ok {
		return lowest
	}
	return r.Advisory
}
