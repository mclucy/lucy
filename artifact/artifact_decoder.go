package artifact

import (
	"cmp"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/version"
)

// A package read adds the fields ReadInfo needs to the resolver's module.
type decodedModule struct {
	Module catalog.DescriptorModule
	// Version overrides the version ReadInfo reports. Empty keeps the module's.
	Version      version.Version
	Metadata     catalog.Metadata
	Dependencies []catalog.Dependency
	// Skip keeps the module in the resolver inventory while ReadInfo omits it.
	Skip bool
}

// decodedDescriptor is one descriptor file together with the archive entries
// that carry further descriptors.
type decodedDescriptor struct {
	Modules []decodedModule
	Nested  []string
	// SkipNested marks a descriptor the loader excludes from the server, which
	// stops its bundled archives from being read.
	SkipNested bool
}

func (d decodedDescriptor) catalogModules() []catalog.DescriptorModule {
	modules := make([]catalog.DescriptorModule, len(d.Modules))
	for i := range d.Modules {
		modules[i] = d.Modules[i].Module
	}
	return modules
}

// packageInfo projects the reader view into a discovered package.
func (view *decodedModule) packageInfo(filePath string) PackageInfo {
	return PackageInfo{
		Ref: catalog.VersionedRef{
			Ref: catalog.Ref{
				Name:     catalog.Name(view.Module.ID),
				Provider: catalog.ProviderUnknown,
			},
			Ecosystem: view.Module.Ecosystem,
			Version:   cmp.Or(view.Version, view.Module.Version),
		},
		FilePath:     filePath,
		Dependencies: view.Dependencies,
		Metadata:     view.Metadata,
	}
}

// Server identities take precedence over aliases provided by nested archives.
func packageDependenciesFromModule(
	module *catalog.DescriptorModule,
	embedded map[string]struct{},
	serverIDs ...string,
) ([]catalog.Dependency, error) {
	dependencies := make([]catalog.Dependency, 0, len(module.Dependencies))
	for _, dependency := range module.Dependencies {
		if dependency.Role == catalog.DependencyPython {
			continue
		}
		constraint, err := dependencyExpr(dependency, module.VersionDialect)
		if err != nil {
			return nil, err
		}
		role := dependency.Role
		mandatory := role == catalog.DependencyRequired
		delivery := catalog.DependencyUnknown
		if slices.Contains(serverIDs, dependency.ID) {
			delivery = catalog.DependencyServerProvided
		} else if _, ok := embedded[dependency.ID]; ok {
			delivery = catalog.DependencyEmbedded
		}
		if role == catalog.DependencyIncompatible || role == catalog.DependencyConflict {
			constraint = constraint.Negate()
		} else {
			role = cmp.Or(delivery, role)
		}
		dependencies = append(dependencies, catalog.Dependency{
			Ref: catalog.VersionedRef{
				Ref: catalog.Ref{
					Name:     catalog.Name(dependency.ID),
					Provider: catalog.ProviderUnknown,
				},
				Ecosystem: module.Ecosystem,
			},
			Constraint: constraint,
			Role:       role,
			Delivery:   delivery,
			Mandatory:  mandatory,
		})
	}
	return dependencies, nil
}

// packageInfosFromDecoded projects the reader view of every module, except
// those the loader keeps out of the package listing.
func packageInfosFromDecoded(
	filePath string,
	decoded *decodedDescriptor,
) []PackageInfo {
	if decoded == nil {
		return nil
	}
	infos := make([]PackageInfo, 0, len(decoded.Modules))
	for i := range decoded.Modules {
		view := &decoded.Modules[i]
		if view.Skip {
			continue
		}
		infos = append(infos, view.packageInfo(filePath))
	}
	return infos
}

// persons keeps the declared author names, in order.
func persons(names []string) []catalog.Person {
	people := make([]catalog.Person, len(names))
	for i, name := range names {
		people[i] = catalog.Person{Name: name}
	}
	return people
}

// trimmedPersons keeps the names that identify a person. A descriptor that
// separates authors by commas leaves surrounding whitespace.
func trimmedPersons(names []string) []catalog.Person {
	people := make([]catalog.Person, 0, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			people = append(people, catalog.Person{Name: name})
		}
	}
	return people
}

// contactURLs maps a descriptor contact table onto the three link types Lucy
// reports.
func contactURLs(contact map[string]string) []catalog.URL {
	specs := [...]struct {
		key, name string
		kind      catalog.URLType
	}{
		{"homepage", "Homepage", catalog.URLHome},
		{"sources", "Source", catalog.URLSource},
		{"issues", "Issues", catalog.URLIssues},
	}
	urls := make([]catalog.URL, 0, len(specs))
	for _, spec := range specs {
		if url := contact[spec.key]; url != "" {
			urls = append(urls, catalog.URL{Name: spec.name, Type: spec.kind, URL: url})
		}
	}
	return urls
}

// clientSideOnly reports a descriptor that applies only to the physical client.
func clientSideOnly(side string) bool {
	return strings.EqualFold(strings.TrimSpace(side), "client")
}

// dependencyExpr flattens a descriptor dependency node into the expression the
// reader reports. Any-of alternatives are disjunctive and all-of nodes are
// conjunctive.
func dependencyExpr(
	dependency catalog.DescriptorDependency,
	dialect version.Dialect,
) (version.Expr, error) {
	expr, err := version.ParseConstraint(dependency.Constraint, dialect)
	if err != nil {
		return nil, err
	}
	for _, condition := range dependency.AllOf {
		conjunct, err := dependencyExpr(condition, dialect)
		if err != nil {
			return nil, err
		}
		expr = conjunctionExpr(expr, conjunct)
	}
	for _, alternative := range dependency.AnyOf {
		disjunct, err := dependencyExpr(alternative, dialect)
		if err != nil {
			return nil, err
		}
		if len(disjunct) == 0 {
			return nil, nil
		}
		expr = append(expr, disjunct...)
	}
	return expr, nil
}

// conjunctionExpr multiplies two disjunctive normal form expressions. An empty
// expression imposes no constraint.
func conjunctionExpr(left, right version.Expr) version.Expr {
	if len(left) == 0 {
		return right
	}
	if len(right) == 0 {
		return left
	}
	result := make(version.Expr, 0, len(left)*len(right))
	for _, leftClause := range left {
		for _, rightClause := range right {
			result = append(result, slices.Concat(leftClause, rightClause))
		}
	}
	return result
}
