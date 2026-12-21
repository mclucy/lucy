package resolve_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/resolve"
	serverpkg "github.com/mclucy/lucy/server"
)

func TestMetadataConflict(t *testing.T) {
	f := newCatalogueFixture(t)
	demo := stubVersionEntry("demo", 0, "2.0.0", "release", true)
	target := stubVersionEntry("target", 0, "1.0.0", "release", true)
	demo.Dependencies = []stubDependency{{
		ProjectID: target.ProjectID, ReleaseID: target.ID, DependencyType: "incompatible",
	}}
	target.Dependencies = []stubDependency{{
		ProjectID: demo.ProjectID, ReleaseID: demo.ID, DependencyType: "conflict",
	}}
	roots := map[string]document.Requirement{}
	for _, build := range []stubVersion{demo, target} {
		roots["modrinth:"+build.ProjectID] = document.Requirement{Selector: "any"}
		f.addVersions(t, build.ProjectID, []stubVersion{build})
		f.addArchive(t, build.Files[0].ID, fabricArchive(t, fabricModuleSpec{
			ID: build.ProjectID, Version: build.VersionNumber,
		}, nil))
	}
	pkgs, warnings, err := resolve.Packages(resolve.PackagesRequest{
		Context: t.Context(),
		Manifest: &document.Manifest{Server: document.ManifestServer{
			Packages: map[catalog.Ecosystem]map[string]document.Requirement{catalog.EcosystemFabric: roots},
		}},
		Target:       fuzzTarget,
		Candidates:   f.candidates,
		Materialize:  f.materialize,
		Dependencies: resolve.DependenciesRequired,
	})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("compatible descriptors rejected by catalogue conflicts: %v; warnings: %v", err, warnings)
	}
	if len(pkgs) != 2 || pkgs[0].FileID != demo.Files[0].ID || pkgs[1].FileID != target.Files[0].ID {
		t.Fatalf("expected both declared releases, got %+v", pkgs)
	}
}

func TestDependencyAcrossLoadedEcosystems(t *testing.T) {
	for _, tc := range []struct {
		name           string
		provides       []string
		wantFabricFile bool
	}{
		{name: "distinct modules require both builds", wantFabricFile: true},
		{name: "loaded build covers dependency", provides: []string{"fabric_api"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCatalogueFixture(t)
			consumer := stubVersionEntry("consumer", 0, "1", "release", true)
			consumer.Dependencies = []stubDependency{
				{ProjectID: "other", DependencyType: "required"},
				{ProjectID: "shared", DependencyType: "required"},
			}
			other := stubVersionEntry("other", 0, "1", "release", true)
			f.addVersions(t, "other", []stubVersion{other})
			f.addArchive(t, other.Files[0].ID, fabricArchive(t, fabricModuleSpec{ID: "unrelated", Version: "1"}, nil))
			fabric := stubVersionEntry("shared", 0, "1", "release", true)
			quilt := stubVersionEntry("shared", 1, "2", "release", true)
			quilt.Loaders = []string{"quilt"}
			f.addVersions(t, "consumer", []stubVersion{consumer})
			f.addVersions(t, "shared", []stubVersion{fabric, quilt})
			f.addArchive(t, consumer.Files[0].ID, fabricArchive(t, fabricModuleSpec{
				ID: "consumer", Version: "1", Depends: []string{"fabric_api"},
			}, nil))
			f.addArchive(t, fabric.Files[0].ID, fabricArchive(t, fabricModuleSpec{ID: "fabric_api", Version: "1"}, nil))
			f.addArchive(t, quilt.Files[0].ID, fabricArchive(t, fabricModuleSpec{
				ID: "quilt_api", Version: "2", Provides: tc.provides,
			}, nil))
			target := fuzzTarget
			target.Product = serverpkg.ProductQuilt
			pkgs, warnings, err := resolve.Packages(resolve.PackagesRequest{
				Context: t.Context(),
				Manifest: &document.Manifest{Server: document.ManifestServer{
					Packages: map[catalog.Ecosystem]map[string]document.Requirement{
						catalog.EcosystemFabric: {"modrinth:consumer": {Selector: "any"}},
						catalog.EcosystemQuilt:  {"modrinth:shared": {Selector: "any"}},
					},
				}},
				Target:       target,
				Candidates:   f.candidates,
				Materialize:  f.materialize,
				Dependencies: resolve.DependenciesRequired,
			})
			if err != nil || len(warnings) != 0 {
				t.Fatalf("resolving across ecosystems: %v; warnings: %v", err, warnings)
			}
			got := slices.ContainsFunc(pkgs, func(p document.Package) bool { return p.FileID == fabric.Files[0].ID })
			if got != tc.wantFabricFile {
				t.Fatalf("selected Fabric dependency build = %t, want %t", got, tc.wantFabricFile)
			}
			providerID, moduleID := quilt.Files[0].ID, "quilt_api"
			if tc.wantFabricFile {
				providerID, moduleID = fabric.Files[0].ID, "fabric_api"
			}
			for _, pkg := range pkgs {
				if pkg.ProjectID == "other" {
					t.Fatal("selected a hinted project whose descriptor does not provide fabric_api")
				}
				if pkg.ProjectID == "consumer" {
					dep := pkg.Modules[0].Dependencies[0]
					if dep.Provider != catalog.ProviderModrinth || dep.ProjectID != "shared" || dep.ModuleID != moduleID {
						t.Fatalf("fabric_api resolved to %+v, want shared's %s", dep, moduleID)
					}
				}
				if (pkg.Demand() == document.DependencyRequired) != (pkg.FileID == providerID) {
					t.Fatalf("wrong demand for %s: %v, expected provider %s", pkg.FileID, pkg.Demand(), providerID)
				}
			}
		})
	}
}

func TestMetadataOnlyDependenciesDoNotSelectPackages(t *testing.T) {
	f := newCatalogueFixture(t)
	consumer := stubVersionEntry("consumer", 0, "1", "release", true)
	roots := map[string]document.Requirement{}
	// Every listed project also has a Fabric build, except the final missing
	// project. None supplies a module the consumer descriptor requires.
	for i := range 14 {
		project := fmt.Sprintf("shared%02d", i)
		roots["modrinth:"+project] = document.Requirement{Selector: "any"}
		consumer.Dependencies = append(consumer.Dependencies, stubDependency{ProjectID: project, DependencyType: "required"})
		fabric := stubVersionEntry(project, 0, "1", "release", true)
		quilt := stubVersionEntry(project, 1, "2", "release", true)
		quilt.Loaders = []string{"quilt"}
		f.addVersions(t, project, []stubVersion{fabric, quilt})
		for _, build := range []stubVersion{fabric, quilt} {
			f.addArchive(t, build.Files[0].ID, fabricArchive(t, fabricModuleSpec{ID: project, Version: build.VersionNumber}, nil))
		}
	}
	consumer.Dependencies = append(consumer.Dependencies, stubDependency{ProjectID: "missing", DependencyType: "required"})
	f.addVersions(t, "consumer", []stubVersion{consumer})
	f.addArchive(t, consumer.Files[0].ID, fabricArchive(t, fabricModuleSpec{ID: "consumer", Version: "1"}, nil))
	target := fuzzTarget
	target.Product = serverpkg.ProductQuilt
	pkgs, warnings, err := resolve.Packages(resolve.PackagesRequest{
		Context: t.Context(),
		Manifest: &document.Manifest{Server: document.ManifestServer{
			Packages: map[catalog.Ecosystem]map[string]document.Requirement{
				catalog.EcosystemFabric: {"modrinth:consumer": {Selector: "any"}},
				catalog.EcosystemQuilt:  roots,
			},
		}},
		Target:       target,
		Candidates:   f.candidates,
		Materialize:  f.materialize,
		Dependencies: resolve.DependenciesRequired,
	})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("catalogue-only references affected resolution: %v; warnings: %v", err, warnings)
	}
	if len(pkgs) != len(roots)+1 {
		t.Fatalf("expected only the consumer and its declared Quilt peers, got %+v", pkgs)
	}
	for _, pkg := range pkgs {
		if pkg.FileID != consumer.Files[0].ID && pkg.Ecosystem != catalog.EcosystemQuilt {
			t.Fatalf("unexpected transitive selection %s", pkg.FileID)
		}
		if pkg.Demand() != document.DependencyDormant || len(pkg.Dependents()) != 0 {
			t.Fatalf("catalogue-only demand on %s: %v, %v", pkg.FileID, pkg.Demand(), pkg.Dependents())
		}
	}
}
