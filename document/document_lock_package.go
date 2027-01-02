package document

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"iter"
	"path/filepath"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/union"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"go.yaml.in/yaml/v4"
)

// RequirementBinding retains a declared reference's immutable project identity,
// including when the requirement is disabled.
type RequirementBinding struct {
	Reference   string `yaml:"reference" json:"reference"`
	Requirement `yaml:"requirement" json:"requirement"`
}

// requirementBindingYAML keeps the embedded requirement from promoting its
// YAML hooks to RequirementBinding, which would drop Reference.
type requirementBindingYAML struct {
	Reference   string      `yaml:"reference"`
	Requirement Requirement `yaml:"requirement"`
}

func (b RequirementBinding) MarshalYAML() (any, error) {
	return requirementBindingYAML{Reference: b.Reference, Requirement: b.Requirement}, nil
}

func (b *RequirementBinding) UnmarshalYAML(n *yaml.Node) error {
	if err := checkYAMLFields(n, "reference", "requirement"); err != nil {
		return err
	}
	var wire requirementBindingYAML
	if err := n.Decode(&wire); err != nil {
		return err
	}
	*b = RequirementBinding{Reference: wire.Reference, Requirement: wire.Requirement}
	return nil
}

// Package records an artifact pin and its requirement bindings, not installed state.
type Package struct {
	Environment      server.Environment `yaml:"environment" json:"environment"`
	Ecosystem        catalog.Ecosystem  `yaml:"ecosystem" json:"ecosystem"`
	catalog.Artifact `yaml:",inline"`
	Binding          Binding `yaml:"binding,omitempty" json:"binding,omitzero"`
	// Dependencies retains the release's declared project relationships, so a
	// candidate restored from the lock keeps its demands and incompatibilities.
	Dependencies []upstream.ProjectDependency `yaml:"dependencies,omitempty" json:"dependencies,omitempty"`
	// Knowledge records which release claims the provider could not verify.
	Knowledge upstream.Knowledge `yaml:"knowledge,omitempty" json:"knowledge,omitzero"`
	// Channel records the selected release's stability channel, which the
	// artifact does not carry. A candidate restored from the lock must satisfy
	// the same selector checks as the catalogue candidate it replaces.
	Channel upstream.ReleaseChannel `yaml:"channel,omitempty" json:"channel,omitempty"`
	// ModuleCoverage records whether finalization dropped modules that another
	// selected module answers.
	ModuleCoverage ModuleCoverage `yaml:"module_coverage,omitempty" json:"module_coverage,omitempty"`
}

type ModuleCoverage string

const (
	ModuleCoverageComplete ModuleCoverage = ""
	ModuleCoverageFiltered ModuleCoverage = "filtered"
)

//sumtype:decl
type PackageBinding interface{ isPackageBinding() }

type (
	Ambient struct{}
	Direct  struct {
		Requirements []RequirementBinding `yaml:"requirements" json:"requirements"`
	}
)

type Dependency struct {
	Requirements []RequirementBinding `yaml:"requirements,omitempty" json:"requirements,omitempty"`
	Of           []catalog.Ref        `yaml:"of" json:"of"`
	Demand       DependencyDemand     `yaml:"demand" json:"demand"`
}

type DependencyDemand string

const (
	DependencyDormant  DependencyDemand = "dormant"
	DependencyRequired DependencyDemand = "required"
)

func (Ambient) isPackageBinding()    {}
func (Direct) isPackageBinding()     {}
func (Dependency) isPackageBinding() {}

var packageBindings = union.New(
	union.Variant[PackageBinding]{Kind: "ambient", Zero: Ambient{}},
	union.Variant[PackageBinding]{Kind: "direct", Zero: Direct{}},
	union.Variant[PackageBinding]{Kind: "dependency", Zero: Dependency{}},
)

// Binding encodes package selection. Its zero value represents an ambient pin.
type Binding struct{ selection PackageBinding }

func BindPackage(requirements []RequirementBinding, of []catalog.Ref, demand DependencyDemand) Binding {
	switch {
	case len(of) != 0:
		return Binding{Dependency{Requirements: requirements, Of: of, Demand: demand}}
	case len(requirements) != 0:
		return Binding{Direct{Requirements: requirements}}
	default:
		return Binding{}
	}
}

func (b Binding) Selection() PackageBinding {
	if b.selection == nil {
		return Ambient{}
	}
	return b.selection
}

func (b Binding) IsZero() bool {
	_, ambient := b.Selection().(Ambient)
	return ambient
}

func (b Binding) MarshalJSONTo(enc *jsontext.Encoder) error {
	return packageBindings.Marshal(enc, b.Selection())
}

func (b *Binding) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var selection PackageBinding
	if err := packageBindings.Unmarshal(dec, &selection); err != nil {
		return err
	}
	switch bound := selection.(type) {
	case Ambient:
	case Direct:
		if len(bound.Requirements) == 0 {
			return fmt.Errorf("invalid %q package binding", "direct")
		}
	case Dependency:
		if len(bound.Of) == 0 ||
			(bound.Demand != DependencyDormant && bound.Demand != DependencyRequired) {
			return fmt.Errorf("invalid %q package binding", "dependency")
		}
	}
	b.selection = selection
	return nil
}

type bindingYAML struct {
	Kind         string               `yaml:"kind"`
	Requirements []RequirementBinding `yaml:"requirements,omitempty"`
	Of           []catalog.Ref        `yaml:"of,omitempty"`
	Demand       DependencyDemand     `yaml:"demand,omitempty"`
}

func (b Binding) MarshalYAML() (any, error) {
	switch bound := b.Selection().(type) {
	case Ambient:
		return bindingYAML{Kind: "ambient"}, nil
	case Direct:
		return bindingYAML{Kind: "direct", Requirements: bound.Requirements}, nil
	case Dependency:
		return bindingYAML{Kind: "dependency", Requirements: bound.Requirements, Of: bound.Of, Demand: bound.Demand}, nil
	}
	return nil, fmt.Errorf("invalid package binding %T", b.selection)
}

func (b *Binding) UnmarshalYAML(n *yaml.Node) error {
	if err := checkYAMLFields(n, "kind", "requirements", "of", "demand"); err != nil {
		return err
	}
	var wire bindingYAML
	if err := n.Decode(&wire); err != nil {
		return err
	}
	switch wire.Kind {
	case "ambient":
		if len(wire.Requirements) == 0 && len(wire.Of) == 0 && wire.Demand == "" {
			*b = Binding{}
			return nil
		}
	case "direct":
		if len(wire.Requirements) != 0 && len(wire.Of) == 0 && wire.Demand == "" {
			*b = BindPackage(wire.Requirements, nil, DependencyDormant)
			return nil
		}
	case "dependency":
		if len(wire.Of) != 0 && (wire.Demand == DependencyDormant || wire.Demand == DependencyRequired) {
			*b = BindPackage(wire.Requirements, wire.Of, wire.Demand)
			return nil
		}
	}
	return fmt.Errorf("invalid %q package binding", wire.Kind)
}

func (p Package) Requirements() []RequirementBinding {
	switch bound := p.Binding.Selection().(type) {
	case Direct:
		return bound.Requirements
	case Dependency:
		return bound.Requirements
	case Ambient:
	}
	return nil
}

// ProjectReferences yields the provider ID and the literal requirements bound
// to this pin. An unspecified ecosystem includes both server and wrapper pins.
func (p *Package) ProjectReferences(ecosystem catalog.Ecosystem) iter.Seq[catalog.Ref] {
	return func(yield func(catalog.Ref) bool) {
		if ecosystem != catalog.EcosystemUnspecified &&
			(p.Ecosystem != ecosystem || (p.Environment == server.EnvironmentMCDR) != (ecosystem == catalog.EcosystemMCDR)) {
			return
		}
		if !p.Provider.IsPackageRegistry() {
			return
		}
		if p.ProjectID != "" && !yield(catalog.Ref{Provider: p.Provider, Name: catalog.Name(p.ProjectID)}) {
			return
		}
		for _, binding := range p.Requirements() {
			provider, name, err := ParseReference(binding.Reference)
			if err != nil || provider != p.Provider || name == p.ProjectID {
				continue
			}
			if !yield(catalog.Ref{Provider: provider, Name: catalog.Name(name)}) {
				return
			}
		}
	}
}

// SameProject compares provider IDs within one environment and ecosystem.
func (p *Package) SameProject(other *Package) bool {
	return p.Environment == other.Environment && p.Ecosystem == other.Ecosystem &&
		p.Provider == other.Provider && p.ProjectID == other.ProjectID
}

func (p Package) dependency() (Dependency, bool) {
	bound, ok := p.Binding.Selection().(Dependency)
	return bound, ok
}

func (p Package) Dependents() []catalog.Ref {
	bound, _ := p.dependency()
	return bound.Of
}

func (p Package) Demand() DependencyDemand {
	bound, ok := p.dependency()
	if !ok {
		return DependencyDormant
	}
	return bound.Demand
}

// Enabled reports whether the package is selected for installation.
func (p Package) Enabled() bool {
	return p.Binding.IsZero() || p.Demand() == DependencyRequired || p.Root()
}

// Root reports whether an enabled declaration selects this package directly.
func (p Package) Root() bool {
	return slices.ContainsFunc(p.Requirements(), func(r RequirementBinding) bool {
		return r.State == RequirementEnabled
	})
}

func (p *Package) CloneBinding() {
	p.Binding = BindPackage(slices.Clone(p.Requirements()), slices.Clone(p.Dependents()), p.Demand())
}

// PackageDirectory derives placement even for disabled or absent packages.
// MCDR packages require a wrapper runtime in the lock.
func (l *Lock) PackageDirectory(pkg *Package) (string, error) {
	directory := l.Server.Directory
	folder := cmp.Or(pkg.Ecosystem.PackageDirectory(), "mods")
	if pkg.Environment == server.EnvironmentMCDR {
		if l.MCDR == nil {
			return "", fmt.Errorf("MCDR package has no wrapper runtime")
		}
		directory, folder = l.MCDR.Directory, "plugins"
	}
	return filepath.Join(directory, folder), nil
}

// PackageDestination identifies a planned path, not filesystem existence or
// ownership. Nested filenames remain relative to the package directory.
func (l *Lock) PackageDestination(pkg *Package) (string, error) {
	directory, err := l.PackageDirectory(pkg)
	if err != nil {
		return "", err
	}
	return filepath.Join(directory, pkg.Filename), nil
}
