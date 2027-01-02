package resolve

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	serverpkg "github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

func quiltTestModule(
	id string,
	version string,
	ecosystem catalog.Ecosystem,
	dependencies ...catalog.DescriptorDependency,
) catalog.DescriptorModule {
	return catalog.DescriptorModule{
		ID:             id,
		Version:        versionpkg.Version(version),
		Ecosystem:      ecosystem,
		VersionDialect: versionpkg.DialectFabric,
		Dependencies:   dependencies,
	}
}

func quiltTestPackage(
	ecosystem catalog.Ecosystem,
	projectID string,
	modules ...catalog.DescriptorModule,
) document.Package {
	return document.Package{
		Environment: serverpkg.EnvironmentServer,
		Ecosystem:   ecosystem,
		Artifact: catalog.Artifact{
			Provider:  catalog.ProviderModrinth,
			ProjectID: projectID,
			Filename:  projectID + ".jar",
			Modules:   modules,
		},
	}
}

func quiltTestTarget(coreModules ...catalog.DescriptorModule) Target {
	return Target{
		Product:     serverpkg.ProductQuilt,
		Minecraft:   versionpkg.Version("1.21.1"),
		CoreVersion: versionpkg.Version("0.27.0"),
		CoreModules: coreModules,
	}
}

func quiltTestDependency(
	id string,
	constraint string,
	kind catalog.DependencyRole,
) catalog.DescriptorDependency {
	return catalog.DescriptorDependency{
		ID:         id,
		Constraint: constraint,
		Role:       kind,
	}
}

func requireQuiltProblems(
	t *testing.T,
	problems []ModuleProblem,
	want int,
) {
	t.Helper()
	if len(problems) != want {
		t.Fatalf("problems = %+v, want %d", problems, want)
	}
}

func quiltTestModuleByID(
	t *testing.T,
	modules []catalog.DescriptorModule,
	id string,
) catalog.DescriptorModule {
	t.Helper()
	for _, module := range modules {
		if module.ID == id {
			return module
		}
	}
	t.Fatalf("module %q not found in %+v", id, modules)
	return catalog.DescriptorModule{}
}

func quiltCrossPackages() []document.Package {
	return []document.Package{
		quiltTestPackage(
			catalog.EcosystemQuilt,
			"quilt-project",
			quiltTestModule(
				"quilt-core",
				"1.0.0",
				catalog.EcosystemQuilt,
				quiltTestDependency(
					"fabric-lib",
					"",
					catalog.DependencyRequired,
				),
			),
		),
		quiltTestPackage(
			catalog.EcosystemFabric,
			"fabric-project",
			quiltTestModule(
				"fabric-lib",
				"1.0.0",
				catalog.EcosystemFabric,
			),
			quiltTestModule(
				"fabric-user",
				"1.0.0",
				catalog.EcosystemFabric,
				quiltTestDependency(
					"quilt-core",
					"",
					catalog.DependencyRequired,
				),
			),
		),
	}
}

// TestEvaluateModulesQuiltSharesModuleNamespace covers model-level Fabric and
// Quilt module dependency resolution in both directions under a Quilt target.
func TestEvaluateModulesQuiltSharesModuleNamespace(t *testing.T) {
	t.Run("quilt target resolves both directions", func(t *testing.T) {
		packages := quiltCrossPackages()
		projected, problems, err := EvaluateModules(packages, quiltTestTarget())
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, problems, 0)
		if dep := packages[0].Modules[0].Dependencies[0]; dep.ModuleID != "" || dep.ProjectID != "" {
			t.Fatalf("input descriptor was rebound: %+v", dep)
		}

		quiltCore := quiltTestModuleByID(
			t,
			projected[0].Modules,
			"quilt-core",
		)
		fabricDep := quiltCore.Dependencies[0]
		if fabricDep.ModuleID != "fabric-lib" ||
			fabricDep.ProjectID != "fabric-project" ||
			fabricDep.Provider != catalog.ProviderModrinth {
			t.Fatalf("quilt dependency binding = %+v", fabricDep)
		}

		fabricUser := quiltTestModuleByID(
			t,
			projected[1].Modules,
			"fabric-user",
		)
		quiltDep := fabricUser.Dependencies[0]
		if quiltDep.ModuleID != "quilt-core" ||
			quiltDep.ProjectID != "quilt-project" ||
			quiltDep.Provider != catalog.ProviderModrinth {
			t.Fatalf("fabric dependency binding = %+v", quiltDep)
		}
	})

	t.Run("fabric target keeps the namespaces apart", func(t *testing.T) {
		packages := quiltCrossPackages()
		target := Target{
			Product:     serverpkg.ProductFabric,
			Minecraft:   versionpkg.Version("1.21.1"),
			CoreVersion: versionpkg.Version("0.16.0"),
		}
		_, problems, err := EvaluateModules(packages, target)
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, problems, 2)
		if problems[0].RequiredBy != "quilt-core" ||
			problems[0].Dependency != "fabric-lib" {
			t.Fatalf("first problem = %+v", problems[0])
		}
		if problems[1].RequiredBy != "fabric-user" ||
			problems[1].Dependency != "quilt-core" {
			t.Fatalf("second problem = %+v", problems[1])
		}
	})
}

func TestEvaluateModulesQuiltOptionalPresence(t *testing.T) {
	tests := []struct {
		name       string
		libVersion string
		want       int
	}{
		{name: "absent optional is not required", libVersion: "", want: 0},
		{
			name:       "present mismatched optional fails",
			libVersion: "1.0.0",
			want:       1,
		},
		{
			name:       "present matching optional passes",
			libVersion: "2.1.0",
			want:       0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			optional := quiltTestDependency(
				"lib",
				">=2.0.0",
				catalog.DependencyOptional,
			)
			packages := []document.Package{
				quiltTestPackage(
					catalog.EcosystemQuilt,
					"consumer-project",
					quiltTestModule(
						"consumer",
						"1.0.0",
						catalog.EcosystemQuilt,
						optional,
					),
				),
			}
			if tt.libVersion != "" {
				packages = append(packages, quiltTestPackage(
					catalog.EcosystemQuilt,
					"lib-project",
					quiltTestModule(
						"lib",
						tt.libVersion,
						catalog.EcosystemQuilt,
					),
				))
			}

			packages, problems, err := EvaluateModules(packages, quiltTestTarget())
			if err != nil {
				t.Fatalf("EvaluateModules() error = %v", err)
			}
			requireQuiltProblems(t, problems, tt.want)
			if tt.want == 1 {
				if problems[0].Dependency != "lib" ||
					problems[0].Selected != "1.0.0" ||
					!strings.Contains(problems[0].Message, "optionally") {
					t.Fatalf("problem = %+v", problems[0])
				}
			}
			if tt.want == 0 && tt.libVersion != "" {
				consumer := quiltTestModuleByID(
					t,
					packages[0].Modules,
					"consumer",
				)
				if consumer.Dependencies[0].ModuleID != "lib" {
					t.Fatalf(
						"dependency binding = %+v",
						consumer.Dependencies[0],
					)
				}
			}
		})
	}
}

func TestEvaluateModulesQuiltAnyOf(t *testing.T) {
	consumerDependency := func() catalog.DescriptorDependency {
		dependency := quiltTestDependency(
			"alt-a",
			">=2.0.0",
			catalog.DependencyRequired,
		)
		dependency.AnyOf = []catalog.DescriptorDependency{
			quiltTestDependency(
				"alt-b",
				">=1.0.0",
				catalog.DependencyRequired,
			),
		}
		return dependency
	}
	tests := []struct {
		name        string
		altAVersion string
		altBVersion string
		want        int
		wantModule  string
	}{
		{
			name:        "alternative matches",
			altBVersion: "1.5.0",
			want:        0,
			wantModule:  "alt-b",
		},
		{
			name:        "primary matches",
			altAVersion: "2.1.0",
			want:        0,
			wantModule:  "alt-a",
		},
		{
			name:        "present alternative wins over mismatched primary",
			altAVersion: "1.0.0",
			altBVersion: "1.5.0",
			want:        0,
			wantModule:  "alt-b",
		},
		{
			name:        "no alternative matches",
			altAVersion: "1.0.0",
			want:        1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			packages := []document.Package{
				quiltTestPackage(
					catalog.EcosystemQuilt,
					"consumer-project",
					quiltTestModule(
						"consumer",
						"1.0.0",
						catalog.EcosystemQuilt,
						consumerDependency(),
					),
				),
			}
			for _, fixture := range []struct {
				id      string
				version string
			}{
				{id: "alt-a", version: tt.altAVersion},
				{id: "alt-b", version: tt.altBVersion},
			} {
				if fixture.version == "" {
					continue
				}
				packages = append(packages, quiltTestPackage(
					catalog.EcosystemQuilt,
					fixture.id+"-project",
					quiltTestModule(
						fixture.id,
						fixture.version,
						catalog.EcosystemQuilt,
					),
				))
			}

			packages, problems, err := EvaluateModules(packages, quiltTestTarget())
			if err != nil {
				t.Fatalf("EvaluateModules() error = %v", err)
			}
			requireQuiltProblems(t, problems, tt.want)
			if tt.want == 1 {
				if !strings.Contains(problems[0].Message, "one of") ||
					!slices.Equal(problems[0].Missing, []string{"alt-b"}) {
					t.Fatalf("problem = %+v", problems[0])
				}
				return
			}
			consumer := quiltTestModuleByID(
				t,
				packages[0].Modules,
				"consumer",
			)
			if got := consumer.Dependencies[0].ModuleID; got != tt.wantModule {
				t.Fatalf(
					"dependency module = %q, want %q",
					got,
					tt.wantModule,
				)
			}
		})
	}
}

func TestEvaluateModulesQuiltAnyOfUnless(t *testing.T) {
	packages := func(indium bool) []document.Package {
		unless := []catalog.DescriptorDependency{
			quiltTestDependency(
				"indium",
				"",
				catalog.DependencyRequired,
			),
		}
		dependency := quiltTestDependency(
			"alt-a",
			"",
			catalog.DependencyRequired,
		)
		dependency.Unless = unless
		dependency.AnyOf = []catalog.DescriptorDependency{
			quiltTestDependency(
				"alt-b",
				"",
				catalog.DependencyRequired,
			),
		}
		out := []document.Package{
			quiltTestPackage(
				catalog.EcosystemQuilt,
				"consumer-project",
				quiltTestModule(
					"consumer",
					"1.0.0",
					catalog.EcosystemQuilt,
					dependency,
				),
			),
		}
		if indium {
			out = append(out, quiltTestPackage(
				catalog.EcosystemQuilt,
				"indium-project",
				quiltTestModule(
					"indium",
					"1.0.0",
					catalog.EcosystemQuilt,
				),
			))
		}
		return out
	}

	_, with, err := EvaluateModules(packages(true), quiltTestTarget())
	if err != nil {
		t.Fatalf("EvaluateModules() error = %v", err)
	}
	requireQuiltProblems(t, with, 0)

	_, without, err := EvaluateModules(packages(false), quiltTestTarget())
	if err != nil {
		t.Fatalf("EvaluateModules() error = %v", err)
	}
	requireQuiltProblems(t, without, 1)
	if !slices.Equal(without[0].Missing, []string{"alt-a", "alt-b"}) {
		t.Fatalf("missing alternatives = %v", without[0].Missing)
	}
}

func TestEvaluateModulesQuiltAnyOfMixedOptional(t *testing.T) {
	consumerDependency := func() catalog.DescriptorDependency {
		dependency := quiltTestDependency(
			"alt-a",
			">=2.0.0",
			catalog.DependencyOptional,
		)
		dependency.AnyOf = []catalog.DescriptorDependency{
			quiltTestDependency(
				"alt-b",
				"",
				catalog.DependencyRequired,
			),
		}
		return dependency
	}
	tests := []struct {
		name        string
		altAVersion string
		altBVersion string
		want        int
		wantModule  string
	}{
		{
			name: "absent optional alternative satisfies the group",
			want: 0,
		},
		{
			name:        "present mismatched optional alternative does not satisfy",
			altAVersion: "1.0.0",
			want:        1,
		},
		{
			name:        "required alternative can still match",
			altAVersion: "1.0.0",
			altBVersion: "1.0.0",
			want:        0,
			wantModule:  "alt-b",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			packages := []document.Package{
				quiltTestPackage(
					catalog.EcosystemQuilt,
					"consumer-project",
					quiltTestModule(
						"consumer",
						"1.0.0",
						catalog.EcosystemQuilt,
						consumerDependency(),
					),
				),
			}
			for _, fixture := range []struct {
				id      string
				version string
			}{
				{id: "alt-a", version: tt.altAVersion},
				{id: "alt-b", version: tt.altBVersion},
			} {
				if fixture.version == "" {
					continue
				}
				packages = append(packages, quiltTestPackage(
					catalog.EcosystemQuilt,
					fixture.id+"-project",
					quiltTestModule(
						fixture.id,
						fixture.version,
						catalog.EcosystemQuilt,
					),
				))
			}

			packages, problems, err := EvaluateModules(packages, quiltTestTarget())
			if err != nil {
				t.Fatalf("EvaluateModules() error = %v", err)
			}
			requireQuiltProblems(t, problems, tt.want)
			if tt.want == 1 {
				if problems[0].Dependency != "alt-a" ||
					problems[0].Selected != "1.0.0" {
					t.Fatalf("problem = %+v", problems[0])
				}
				return
			}
			consumer := quiltTestModuleByID(
				t,
				packages[0].Modules,
				"consumer",
			)
			if got := consumer.Dependencies[0].ModuleID; got != tt.wantModule {
				t.Fatalf(
					"dependency module = %q, want %q",
					got,
					tt.wantModule,
				)
			}
		})
	}
}

func TestEvaluateModulesAdvisoryKindsAreNotEnforced(t *testing.T) {
	tests := []struct {
		name    string
		kind    catalog.DependencyRole
		version string
	}{
		{
			name:    "conflict",
			kind:    catalog.DependencyConflict,
			version: "1.0.0",
		},
		{
			name:    "suggested",
			kind:    catalog.DependencySuggested,
			version: "1.0.0",
		},
		{
			name:    "recommended",
			kind:    catalog.DependencyRecommended,
			version: "1.0.0",
		},
		{
			name:    "conflict without a provider",
			kind:    catalog.DependencyConflict,
			version: "",
		},
		{
			name:    "suggested without a provider",
			kind:    catalog.DependencySuggested,
			version: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			packages := []document.Package{
				quiltTestPackage(
					catalog.EcosystemFabric,
					"c2me-project",
					quiltTestModule(
						"c2me",
						"1.0.0",
						catalog.EcosystemFabric,
						quiltTestDependency(
							"advisory",
							">=2.0.0",
							tt.kind,
						),
					),
				),
			}
			if tt.version != "" {
				packages = append(packages, quiltTestPackage(
					catalog.EcosystemFabric,
					"advisory-project",
					quiltTestModule(
						"advisory",
						tt.version,
						catalog.EcosystemFabric,
					),
				))
			}
			_, problems, err := EvaluateModules(packages, quiltTestTarget())
			if err != nil {
				t.Fatalf("EvaluateModules() error = %v", err)
			}
			requireQuiltProblems(t, problems, 0)
		})
	}

	t.Run("required stays enforced", func(t *testing.T) {
		packages := []document.Package{
			quiltTestPackage(
				catalog.EcosystemFabric,
				"c2me-project",
				quiltTestModule(
					"c2me",
					"1.0.0",
					catalog.EcosystemFabric,
					quiltTestDependency(
						"missing",
						"",
						catalog.DependencyRequired,
					),
				),
			),
		}
		_, problems, err := EvaluateModules(packages, quiltTestTarget())
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, problems, 1)
	})
}

// quiltQSLRootDescriptor is the relevant portion of the real Quilted Fabric
// API 7.1.2+0.87.0-1.20.1 descriptor: the root unconditionally requires
// quilt_client_command, which only exists as a client-only nested jar.
const quiltQSLRootDescriptor = `{
  "schema_version": 1,
  "quilt_loader": {
    "group": "org.quiltmc",
    "id": "quilted_fabric_api",
    "version": "7.1.2+0.87.0-1.20.1",
    "metadata": {
      "name": "Quilted Fabric API",
      "license": "Apache-2.0"
    },
    "depends": [
      {"id": "quilt_loader", "versions": ">=0.19.2"},
      {"id": "java", "versions": ">=17"},
      {
        "id": "minecraft",
        "versions": {"all": [">=1.20-", "<1.20.2-"]}
      },
      "quilt_client_command",
      {"id": "quilt_client_only_dependency", "environment": "client"},
      "quilted_fabric_api_base"
    ],
    "provides": [{"id": "fabric-api", "version": "0.87.0"}],
    "jars": [
      "META-INF/jars/client_command-6.1.1+1.20.1.jar",
      "META-INF/jars/fabric-api-base-7.1.2+0.87.0-1.20.1.jar"
    ]
  }
}`

// quiltQSLClientCommandDescriptor is the real client-only nested descriptor
// shipped inside Quilted Fabric API. Its environment keeps it off a server,
// while the root descriptor still depends on its id.
const quiltQSLClientCommandDescriptor = `{
  "schema_version": 1,
  "quilt_loader": {
    "group": "org.quiltmc.qsl.management",
    "id": "quilt_client_command",
    "version": "6.1.1+1.20.1",
    "metadata": {
      "name": "Quilt Client Command API",
      "description": "Quilt APIs for creating and managing client-side commands.",
      "license": "Apache-2.0"
    },
    "intermediate_mappings": "net.fabricmc:intermediary",
    "load_type": "if_possible",
    "depends": [
      {"id": "quilt_loader", "versions": ">=0.19.2"},
      {
        "id": "minecraft",
        "versions": {"any": ["=1.20.1", "=1.20"]}
      },
      {"id": "quilt_base", "versions": ">=6.1.1+1.20.1"}
    ]
  },
  "mixin": "quilt_client_command.mixins.json",
  "minecraft": {"environment": "client"}
}`

const quiltQSLBaseDescriptor = `{
  "schema_version": 1,
  "quilt_loader": {
    "group": "org.quiltmc",
    "id": "quilted_fabric_api_base",
    "version": "7.1.2+0.87.0-1.20.1",
    "metadata": {"name": "Quilted Fabric API Base", "license": "Apache-2.0"}
  }
}`

func quiltTestZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := entry.Write(entries[name]); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buffer.Bytes()
}

func quiltQSLFixture(t *testing.T) string {
	t.Helper()
	clientCommand := quiltTestZip(t, map[string][]byte{
		"quilt.mod.json": []byte(quiltQSLClientCommandDescriptor),
	})
	base := quiltTestZip(t, map[string][]byte{
		"quilt.mod.json": []byte(quiltQSLBaseDescriptor),
	})
	archive := quiltTestZip(t, map[string][]byte{
		"quilt.mod.json": []byte(quiltQSLRootDescriptor),
		"META-INF/jars/client_command-6.1.1+1.20.1.jar":         clientCommand,
		"META-INF/jars/fabric-api-base-7.1.2+0.87.0-1.20.1.jar": base,
	})
	path := filepath.Join(t.TempDir(), "quilted-fabric-api.jar")
	if err := os.WriteFile(path, archive, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func quiltModuleByID(
	t *testing.T,
	modules []catalog.DescriptorModule,
	id string,
) catalog.DescriptorModule {
	t.Helper()
	for _, module := range modules {
		if module.ID == id {
			return module
		}
	}
	t.Fatalf("module %q not found in %+v", id, modules)
	return catalog.DescriptorModule{}
}

// TestQuiltClientOnlyNestedDependencyCoverage reproduces the real Quilted
// Fabric API layout: a root descriptor depends on a module that only exists as
// a client-only nested jar. The server inventory drops that module, but its
// identity must keep the requirement from being reported missing.
func TestQuiltClientOnlyNestedDependencyCoverage(t *testing.T) {
	path := quiltQSLFixture(t)
	modules, err := artifact.ReadModules(
		context.Background(),
		path,
		catalog.EcosystemQuilt,
	)
	if err != nil {
		t.Fatalf("ReadModules() error = %v", err)
	}
	if slices.ContainsFunc(modules, func(m catalog.DescriptorModule) bool {
		return m.ID == "quilt_client_command"
	}) {
		t.Fatalf("client-only module survived into the server inventory: %+v", modules)
	}
	root := quiltModuleByID(t, modules, "quilted_fabric_api")
	if !slices.Contains(root.ClientOnlyVersions["quilt_client_command"], "6.1.1+1.20.1") {
		t.Fatalf("root client-only versions = %v", root.ClientOnlyVersions)
	}
	quiltModuleByID(t, modules, "quilted_fabric_api_base")

	target := quiltTestTarget()
	target.Minecraft = versionpkg.Version("1.20.1")
	_, problems, err := EvaluateModules(
		[]document.Package{
			quiltTestPackage(
				catalog.EcosystemQuilt,
				"quilted-fabric-api",
				modules...,
			),
		},
		target,
	)
	if err != nil {
		t.Fatalf("EvaluateModules() error = %v", err)
	}
	requireQuiltProblems(t, problems, 0)

	// Without the client-only identity the same graph reports the requirement,
	// which proves the waiver is driven by the real descriptor data.
	stripped := slices.Clone(modules)
	for i := range stripped {
		stripped[i].ClientOnlyVersions = nil
	}
	_, problems, err = EvaluateModules(
		[]document.Package{
			quiltTestPackage(
				catalog.EcosystemQuilt,
				"quilted-fabric-api",
				stripped...,
			),
		},
		target,
	)
	if err != nil {
		t.Fatalf("EvaluateModules() error = %v", err)
	}
	requireQuiltProblems(t, problems, 1)
	if problems[0].Dependency != "quilt_client_command" {
		t.Fatalf("problem = %+v", problems[0])
	}
}

func quiltProviderFixture() (document.Package, document.Package) {
	qfapi := quiltTestPackage(
		catalog.EcosystemQuilt,
		"qsl",
		quiltTestModule(
			"quilted_fabric_api",
			"7.1.2+0.87.0-1.20.1",
			catalog.EcosystemQuilt,
		),
	)
	qfapi.Modules[0].Provides = []string{"fabric-api", "fabric"}
	qfapi.Modules[0].ProvidedVersions = map[string]versionpkg.Version{
		"fabric-api": "0.87.0",
		"fabric":     "0.87.0",
	}
	qfapi.Binding = document.BindPackage([]document.RequirementBinding{{
		Reference:   "modrinth:qsl",
		Requirement: document.Requirement{Selector: versionpkg.Any},
	}}, nil, document.DependencyDormant)

	fabricAPI := quiltTestPackage(
		catalog.EcosystemFabric,
		"fabric-api",
		quiltTestModule(
			"fabric-api",
			"0.83.0+1.20.1",
			catalog.EcosystemFabric,
		),
	)
	fabricAPI.Modules[0].Provides = []string{"fabric"}
	fabricAPI.Binding = document.BindPackage(nil, []catalog.Ref{{
		Provider: catalog.ProviderModrinth,
		Name:     catalog.Name("friends-and-foes"),
	}}, document.DependencyRequired)
	return qfapi, fabricAPI
}

func quiltBreakConsumer(constraint string) document.Package {
	return quiltTestPackage(
		catalog.EcosystemFabric,
		"voicechat",
		quiltTestModule(
			"voicechat",
			"1.0.0",
			catalog.EcosystemFabric,
			quiltTestDependency(
				"fabric-api",
				constraint,
				catalog.DependencyIncompatible,
			),
		),
	)
}

func TestEvaluateModulesQuiltProviderConstraints(t *testing.T) {
	qfapi, _ := quiltProviderFixture()

	older := qfapi
	older.Modules = []catalog.DescriptorModule{qfapi.Modules[0]}
	older.Modules[0].ProvidedVersions = map[string]versionpkg.Version{
		"fabric-api": "0.80.0",
		"fabric":     "0.80.0",
	}
	newerConsumer := quiltTestPackage(
		catalog.EcosystemFabric,
		"consumer",
		quiltTestModule(
			"fabric-users",
			"1.0.0",
			catalog.EcosystemFabric,
			quiltTestDependency(
				"fabric-api",
				">=0.85.0",
				catalog.DependencyRequired,
			),
		),
	)

	for _, tc := range []struct {
		name     string
		provider document.Package
		consumer document.Package
		want     int
	}{
		{"provided version matches", qfapi, newerConsumer, 0},
		{"provided version fails a selected constraint", older, newerConsumer, 1},
		{"break outside range", qfapi, quiltBreakConsumer("<0.83.0+1.20.1"), 0},
		{"matching break", qfapi, quiltBreakConsumer("<0.90.0"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problems, err := EvaluateModules([]document.Package{tc.provider, tc.consumer}, quiltTestTarget())
			if err != nil {
				t.Fatal(err)
			}
			requireQuiltProblems(t, problems, tc.want)
			if tc.want != 0 && len(problems[0].Missing) != 0 {
				t.Fatalf("present provider reported missing: %+v", problems[0])
			}
		})
	}
}

// A selected Quilt provider can satisfy a Fabric requirement without adding
// a second package. Selecting both native providers is still an error.
func TestProvidedDependencyReplacesStandaloneModule(t *testing.T) {
	qfapi, standalone := quiltProviderFixture()
	fabricUser := quiltTestPackage(
		catalog.EcosystemFabric,
		"friends-and-foes",
		quiltTestModule(
			"friends_and_foes",
			"fabric-mc1.20.1-3.0.9",
			catalog.EcosystemFabric,
			quiltTestDependency(
				"fabric-api",
				">=0.83.0",
				catalog.DependencyRequired,
			),
		),
	)
	fabricUser.Binding = document.BindPackage([]document.RequirementBinding{{
		Reference:   "modrinth:friends-and-foes",
		Requirement: document.Requirement{Selector: versionpkg.Any},
	}}, nil, document.DependencyDormant)

	both := []document.Package{qfapi, standalone, fabricUser}
	if _, _, err := EvaluateModules(both, quiltTestTarget()); err == nil {
		t.Fatalf("graph with both providers did not report the duplicate native module")
	}

	packages, problems, err := EvaluateModules([]document.Package{fabricUser, qfapi}, quiltTestTarget())
	if err != nil {
		t.Fatalf("EvaluateModules() error = %v", err)
	}
	requireQuiltProblems(t, problems, 0)
	want := catalog.Ref{Provider: fabricUser.Provider, Name: catalog.Name(fabricUser.ProjectID)}
	if !slices.Equal(packages[1].Dependents(), []catalog.Ref{want}) || packages[1].Demand() != document.DependencyRequired {
		t.Fatalf("provider binding = %+v", packages[1].Binding)
	}

	user := quiltTestModuleByID(t, packages[0].Modules, "friends_and_foes")
	dependency := user.Dependencies[0]
	if dependency.ModuleID != "quilted_fabric_api" ||
		dependency.ProjectID != "qsl" {
		t.Fatalf("fabric-api dependency binding = %+v", dependency)
	}
}

func TestEvaluateModulesQuiltBreakAllOf(t *testing.T) {
	breakDependency := func() catalog.DescriptorDependency {
		dependency := quiltTestDependency(
			"old-a",
			"<2.0.0",
			catalog.DependencyIncompatible,
		)
		dependency.AllOf = []catalog.DescriptorDependency{
			quiltTestDependency(
				"old-b",
				"<2.0.0",
				catalog.DependencyIncompatible,
			),
		}
		return dependency
	}
	tests := []struct {
		name         string
		oldAVersion  string
		oldBVersion  string
		want         int
		wantSelected string
	}{
		{
			name:        "one conjunct is not a conflict",
			oldAVersion: "1.0.0",
			want:        0,
		},
		{
			name:         "all conjuncts match",
			oldAVersion:  "1.0.0",
			oldBVersion:  "1.0.0",
			want:         1,
			wantSelected: "1.0.0",
		},
		{
			name:        "primary outside its range is not a conflict",
			oldAVersion: "3.0.0",
			oldBVersion: "1.0.0",
			want:        0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			packages := []document.Package{
				quiltTestPackage(
					catalog.EcosystemQuilt,
					"consumer-project",
					quiltTestModule(
						"consumer",
						"1.0.0",
						catalog.EcosystemQuilt,
						breakDependency(),
					),
				),
			}
			for _, fixture := range []struct {
				id      string
				version string
			}{
				{id: "old-a", version: tt.oldAVersion},
				{id: "old-b", version: tt.oldBVersion},
			} {
				if fixture.version == "" {
					continue
				}
				packages = append(packages, quiltTestPackage(
					catalog.EcosystemQuilt,
					fixture.id+"-project",
					quiltTestModule(
						fixture.id,
						fixture.version,
						catalog.EcosystemQuilt,
					),
				))
			}

			_, problems, err := EvaluateModules(packages, quiltTestTarget())
			if err != nil {
				t.Fatalf("EvaluateModules() error = %v", err)
			}
			requireQuiltProblems(t, problems, tt.want)
			if tt.want == 1 {
				if problems[0].Dependency != "old-a" ||
					problems[0].Selected != tt.wantSelected {
					t.Fatalf("problem = %+v", problems[0])
				}
			}
		})
	}
}

func TestEvaluateModulesQuiltUnless(t *testing.T) {
	t.Run("unless suppresses a break", func(t *testing.T) {
		packages := func(indium bool) []document.Package {
			dependency := quiltTestDependency(
				"sodium",
				"<2.0.0",
				catalog.DependencyIncompatible,
			)
			dependency.Unless = []catalog.DescriptorDependency{
				quiltTestDependency(
					"indium",
					"",
					catalog.DependencyRequired,
				),
			}
			out := []document.Package{
				quiltTestPackage(
					catalog.EcosystemQuilt,
					"consumer-project",
					quiltTestModule(
						"consumer",
						"1.0.0",
						catalog.EcosystemQuilt,
						dependency,
					),
				),
				quiltTestPackage(
					catalog.EcosystemQuilt,
					"sodium-project",
					quiltTestModule(
						"sodium",
						"1.0.0",
						catalog.EcosystemQuilt,
					),
				),
			}
			if indium {
				out = append(out, quiltTestPackage(
					catalog.EcosystemQuilt,
					"indium-project",
					quiltTestModule(
						"indium",
						"1.0.0",
						catalog.EcosystemQuilt,
					),
				))
			}
			return out
		}

		_, without, err := EvaluateModules(packages(false), quiltTestTarget())
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, without, 1)

		_, with, err := EvaluateModules(packages(true), quiltTestTarget())
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, with, 0)
	})

	t.Run("versioned unless does not suppress a requirement", func(t *testing.T) {
		dependency := quiltTestDependency(
			"ghost",
			"",
			catalog.DependencyRequired,
		)
		dependency.Unless = []catalog.DescriptorDependency{
			quiltTestDependency(
				"indium",
				">=2.0.0",
				catalog.DependencyRequired,
			),
		}
		packages := []document.Package{
			quiltTestPackage(
				catalog.EcosystemQuilt,
				"consumer-project",
				quiltTestModule(
					"consumer",
					"1.0.0",
					catalog.EcosystemQuilt,
					dependency,
				),
			),
			quiltTestPackage(
				catalog.EcosystemQuilt,
				"indium-project",
				quiltTestModule(
					"indium",
					"1.0.0",
					catalog.EcosystemQuilt,
				),
			),
		}
		_, problems, err := EvaluateModules(packages, quiltTestTarget())
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, problems, 1)
		if problems[0].Dependency != "ghost" {
			t.Fatalf("problem = %+v", problems[0])
		}
	})
}

func TestEvaluateModulesQuiltProvidedAliasVersion(t *testing.T) {
	tests := []struct {
		name       string
		provided   map[string]versionpkg.Version
		want       int
		wantModule string
	}{
		{
			name: "provided alias carries its own version",
			provided: map[string]versionpkg.Version{
				"legacy-api": "2.0.0",
			},
			want:       0,
			wantModule: "big-mod",
		},
		{
			name: "alias version is not the provider version",
			provided: map[string]versionpkg.Version{
				"legacy-api": "1.5.0",
			},
			want: 1,
		},
		{
			name:     "unversioned alias exposes the provider version",
			provided: nil,
			want:     1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := quiltTestModule(
				"big-mod",
				"1.0.0",
				catalog.EcosystemQuilt,
			)
			provider.Provides = []string{"legacy-api"}
			provider.ProvidedVersions = tt.provided
			packages := []document.Package{
				quiltTestPackage(
					catalog.EcosystemQuilt,
					"consumer-project",
					quiltTestModule(
						"consumer",
						"1.0.0",
						catalog.EcosystemQuilt,
						quiltTestDependency(
							"legacy-api",
							">=2.0.0",
							catalog.DependencyRequired,
						),
					),
				),
				quiltTestPackage(
					catalog.EcosystemQuilt,
					"provider-project",
					provider,
				),
			}
			packages, problems, err := EvaluateModules(packages, quiltTestTarget())
			if err != nil {
				t.Fatalf("EvaluateModules() error = %v", err)
			}
			requireQuiltProblems(t, problems, tt.want)
			if tt.want == 1 {
				wantSelected := "1.0.0"
				if tt.provided != nil {
					wantSelected = "1.5.0"
				}
				if problems[0].Dependency != "legacy-api" ||
					problems[0].Selected != wantSelected {
					t.Fatalf("problem = %+v", problems[0])
				}
				return
			}
			consumer := quiltTestModuleByID(
				t,
				packages[0].Modules,
				"consumer",
			)
			binding := consumer.Dependencies[0]
			if binding.ModuleID != tt.wantModule ||
				binding.ProjectID != "provider-project" {
				t.Fatalf("dependency binding = %+v", binding)
			}
		})
	}
}

func TestEvaluateModulesQuiltRuntimeModules(t *testing.T) {
	t.Run("quilt loader satisfies a Quilt module", func(t *testing.T) {
		packages := []document.Package{
			quiltTestPackage(
				catalog.EcosystemQuilt,
				"consumer-project",
				quiltTestModule(
					"consumer",
					"1.0.0",
					catalog.EcosystemQuilt,
					quiltTestDependency(
						"quilt_loader",
						">=0.20.0",
						catalog.DependencyRequired,
					),
				),
			),
		}
		_, problems, err := EvaluateModules(packages, quiltTestTarget())
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, problems, 0)
	})

	t.Run("fabricloader is unresolved without a descriptor", func(t *testing.T) {
		target := quiltTestTarget()
		if provided, ok := runtimeModules(target)["fabricloader"]; ok {
			t.Fatalf(
				"runtime fabricated fabricloader %+v from the loader version",
				provided,
			)
		}

		packages := []document.Package{
			quiltTestPackage(
				catalog.EcosystemFabric,
				"fabric-project",
				quiltTestModule(
					"fabric-user",
					"1.0.0",
					catalog.EcosystemFabric,
					quiltTestDependency(
						"fabricloader",
						">=0.19.0 <0.20.0",
						catalog.DependencyRequired,
					),
				),
			),
		}
		_, problems, err := EvaluateModules(packages, target)
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, problems, 1)
		if problems[0].Selected != "" ||
			problems[0].Server ||
			!strings.Contains(problems[0].Message, "no package provides it") {
			t.Fatalf("problem = %+v", problems[0])
		}
	})

	t.Run("loader descriptor provides the fabricloader version", func(t *testing.T) {
		target := quiltTestTarget(catalog.DescriptorModule{
			ID:             "quilt_loader",
			Version:        versionpkg.Version("0.27.0"),
			Ecosystem:      catalog.EcosystemQuilt,
			VersionDialect: versionpkg.DialectFabric,
			Provides:       []string{"fabricloader"},
			ProvidedVersions: map[string]versionpkg.Version{
				"fabricloader": "0.19.5",
			},
		})
		runtime := runtimeModules(target)
		provided, ok := runtime["fabricloader"]
		if !ok || provided.Version != "0.19.5" {
			t.Fatalf("runtime fabricloader = %+v, present = %v", provided, ok)
		}
		if loader := runtime["quilt_loader"]; loader.Version != "0.27.0" {
			t.Fatalf("runtime quilt_loader = %+v", loader)
		}

		packages := []document.Package{
			quiltTestPackage(
				catalog.EcosystemFabric,
				"fabric-project",
				quiltTestModule(
					"fabric-user",
					"1.0.0",
					catalog.EcosystemFabric,
					quiltTestDependency(
						"fabricloader",
						">=0.19.0 <0.20.0",
						catalog.DependencyRequired,
					),
				),
			),
		}
		_, problems, err := EvaluateModules(packages, target)
		if err != nil {
			t.Fatalf("EvaluateModules() error = %v", err)
		}
		requireQuiltProblems(t, problems, 0)
	})
}
