package workspace

import (
	"cmp"
	"slices"
)

// PackageIndex collects identities while keeping distinct installed paths.
// Adoption needs every conflicting file, not one representative by identity.
type PackageIndex struct {
	packages []DiscoveredPackage
}

func NewPackageIndex() *PackageIndex {
	return &PackageIndex{}
}

// Add keeps the first observation of a package at a path. An observation with
// a path replaces a pathless one for the same identity.
func (idx *PackageIndex) Add(pkg DiscoveredPackage) {
	key := pkg.ID.StringQualified()
	found := false
	pathless := -1
	for index := range idx.packages {
		existing := &idx.packages[index]
		if existing.ID.StringQualified() != key {
			continue
		}
		found = true
		if pkg.Path == "" || existing.Path == pkg.Path {
			return
		}
		if existing.Path == "" && pathless < 0 {
			pathless = index
		}
	}
	switch {
	case pkg.Path == "" && found:
		return
	case pkg.Path != "" && pathless >= 0:
		idx.packages[pathless] = pkg
	default:
		idx.packages = append(idx.packages, pkg)
	}
}

// Merge bulk-adds a slice of packages into the index. Each package is subject
// to the same dedupe policy as Add.
func (idx *PackageIndex) Merge(pkgs []DiscoveredPackage) {
	for _, pkg := range pkgs {
		idx.Add(pkg)
	}
}

// Packages returns the index in identity and path order.
func (idx *PackageIndex) Packages() []DiscoveredPackage {
	slices.SortFunc(idx.packages, func(left, right DiscoveredPackage) int {
		if result := cmp.Compare(
			left.ID.Ecosystem.String(),
			right.ID.Ecosystem.String(),
		); result != 0 {
			return result
		}
		if result := cmp.Compare(
			left.ID.Name.String(),
			right.ID.Name.String(),
		); result != 0 {
			return result
		}
		if result := cmp.Compare(
			left.ID.Version.String(),
			right.ID.Version.String(),
		); result != 0 {
			return result
		}
		if result := cmp.Compare(left.ID.Provider, right.ID.Provider); result != 0 {
			return result
		}
		return cmp.Compare(left.Path, right.Path)
	})
	return slices.Clone(idx.packages)
}
