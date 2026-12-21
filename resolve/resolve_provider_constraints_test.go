package resolve

import (
	"slices"
	"testing"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	serverpkg "github.com/mclucy/lucy/server"
)

func providerConstraintInEnvironment(
	pkg document.Package,
	environment serverpkg.Environment,
) document.Package {
	pkg.Environment = environment
	return pkg
}

func TestModuleConstraintsScopedByNamespace(t *testing.T) {
	target := quiltTestTarget()
	provider := quiltTestPackage(
		catalog.EcosystemQuilt,
		"shared-id-quilt",
		quiltTestModule("shared_id", "1.0.0", catalog.EcosystemQuilt),
	)
	requiresSharedID := quiltTestDependency(
		"shared_id",
		">=2.0.0",
		catalog.DependencyRequired,
	)
	tests := []struct {
		name         string
		dependent    document.Package
		wantSelected string
	}{
		{
			name: "MCDR plugin requirement is outside the provider namespace",
			dependent: providerConstraintInEnvironment(
				quiltTestPackage(
					catalog.EcosystemMCDR,
					"mcdr-plugin",
					quiltTestModule(
						"mcdr-plugin",
						"1.0.0",
						catalog.EcosystemMCDR,
						requiresSharedID,
					),
				),
				serverpkg.EnvironmentMCDR,
			),
		},
		{
			name: "fabric requirement in the provider namespace still blocks",
			dependent: quiltTestPackage(
				catalog.EcosystemFabric,
				"fabric-user",
				quiltTestModule(
					"fabric-user",
					"1.0.0",
					catalog.EcosystemFabric,
					requiresSharedID,
				),
			),
			wantSelected: "1.0.0",
		},
		{
			name: "quilt requirement in the provider namespace still blocks",
			dependent: quiltTestPackage(
				catalog.EcosystemQuilt,
				"quilt-user",
				quiltTestModule(
					"quilt-user",
					"1.0.0",
					catalog.EcosystemQuilt,
					requiresSharedID,
				),
			),
			wantSelected: "1.0.0",
		},
		{
			name: "fabric requirement in another environment is outside the provider namespace",
			dependent: providerConstraintInEnvironment(
				quiltTestPackage(
					catalog.EcosystemFabric,
					"fabric-user",
					quiltTestModule(
						"fabric-user",
						"1.0.0",
						catalog.EcosystemFabric,
						requiresSharedID,
					),
				),
				serverpkg.EnvironmentMCDR,
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, problems, err := EvaluateModules([]document.Package{provider, tt.dependent}, target)
			if err != nil {
				t.Fatal(err)
			}
			requireQuiltProblems(t, problems, 1)
			problem := problems[0]
			if problem.ProjectID != tt.dependent.ProjectID || problem.Dependency != requiresSharedID.ID {
				t.Fatalf("wrong constraint failure: %+v", problem)
			}
			if problem.Selected != tt.wantSelected {
				t.Fatalf("selected %q for shared_id, want %q", problem.Selected, tt.wantSelected)
			}
			if missing := slices.Contains(problem.Missing, requiresSharedID.ID); missing != (tt.wantSelected == "") {
				t.Fatalf("missing modules = %v, selected %q", problem.Missing, problem.Selected)
			}
		})
	}
}
