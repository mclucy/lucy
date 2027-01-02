package resolve

import (
	"testing"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	versionpkg "github.com/mclucy/lucy/version"
)

// A package that lost a bundled module to another package keeps only the
// surviving modules in the lock. Seeding the analysis cache from that list
// would hide the lost module from every later search.
func TestSeedPreviousSkipsPackagesWithSupersededModules(t *testing.T) {
	target := Target{
		Product:     serverpkg.ProductFabric,
		Minecraft:   versionpkg.Version("1.21.1"),
		CoreVersion: versionpkg.Version("0.16.0"),
	}
	bundled := quiltTestModule("shared", "1.0.0", catalog.EcosystemFabric)
	bundled.NestedPath = "META-INF/jars/shared.jar"
	packages := []document.Package{
		quiltTestPackage(
			catalog.EcosystemFabric,
			"host",
			quiltTestModule("host", "1.0.0", catalog.EcosystemFabric),
			bundled,
		),
		quiltTestPackage(
			catalog.EcosystemFabric,
			"standalone",
			quiltTestModule("shared", "1.0.0", catalog.EcosystemFabric),
		),
	}
	for i := range packages {
		packages[i].Hashes = map[string]string{"sha256": packages[i].ProjectID}
	}
	projected, problems, err := EvaluateModules(packages, target)
	if err != nil || len(problems) != 0 {
		t.Fatalf("projecting lock: %v, problems: %v", err, problems)
	}
	if len(packages[0].Modules) != 2 || packages[0].ModuleCoverage != document.ModuleCoverageComplete {
		t.Fatal("projecting the lock discarded the bundled module from the original analysis")
	}
	if projected[0].ModuleCoverage != document.ModuleCoverageFiltered ||
		projected[1].ModuleCoverage != document.ModuleCoverageComplete {
		t.Fatalf(
			"module coverage = host %v, standalone %v; want filtered, complete",
			projected[0].ModuleCoverage,
			projected[1].ModuleCoverage,
		)
	}

	cache := NewAnalysisCache()
	cache.SeedPrevious(projected, target, target)

	for _, p := range projected {
		key := analysisKeyFor(
			upstream.Candidate{Artifact: p.Artifact},
			target.DescriptorLoader(p.Ecosystem),
			target.Minecraft,
		)
		if got, want := cache.has(key, p.Hashes), p.ModuleCoverage == document.ModuleCoverageComplete; got != want {
			t.Errorf("seeded %s = %v, want %v", p.ProjectID, got, want)
		}
	}
}
