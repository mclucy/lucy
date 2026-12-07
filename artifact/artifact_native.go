package artifact

import (
	"archive/zip"
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/fsutil"
)

// ReadModules keeps each descriptor identity and nested container location
// intact. Without a server version it reads the descriptor an inventory read
// reports; callers that select for a server use ReadModulesFor.
func ReadModules(ctx context.Context, filename string, loader catalog.Ecosystem) ([]catalog.DescriptorModule, error) {
	return ReadModulesFor(ctx, filename, loader, "")
}

// ReadModulesFor keeps each descriptor identity and nested container location
// intact, selecting version-dependent descriptors for minecraft.
func ReadModulesFor(
	ctx context.Context,
	filename string,
	loader catalog.Ecosystem,
	minecraft string,
) ([]catalog.DescriptorModule, error) {
	modules, err := readModulesFor(ctx, filename, loader, minecraft, nil)
	if err != nil {
		return nil, err
	}
	return normalizeModules(modules), nil
}

// descriptorSideResult distinguishes an unknown side from a descriptor that
// permits the server to load the artifact.
func descriptorSideResult(modules []catalog.DescriptorModule) (clientOnly, known bool) {
	if len(modules) == 0 {
		return false, false
	}
	for _, module := range modules {
		// Forge and NeoForge descriptors carry no mod-level side, and a Fabric
		// or Quilt parent without an environment stays server-side.
		if !module.ClientSideOnly {
			return false, true
		}
	}
	return true, true
}

func readModulesFor(
	ctx context.Context,
	filename string,
	loader catalog.Ecosystem,
	minecraft string,
	inputs *descriptorInputs,
) ([]catalog.DescriptorModule, error) {
	if strings.EqualFold(filepath.Ext(filename), ".py") {
		return inspectPython(ctx, filename)
	}
	z, err := zip.OpenReader(filename)
	if err != nil {
		// Content-addressed storage names an object by its digest, not the
		// artifact's filename. An MCDR plugin source is not an archive, so
		// fall back to its static metadata when the extension is absent.
		if loader == catalog.EcosystemMCDR {
			if modules, pythonErr := inspectPython(ctx, filename); pythonErr == nil {
				return modules, nil
			}
		}
		return nil, err
	}
	defer z.Close()
	return inspectArchive(&z.Reader, loader, "", 0, minecraft, inputs)
}

// normalizeModules makes descriptor order independent of map iteration. The
// lock and plan hashes depend on this order.
func normalizeModules(modules []catalog.DescriptorModule) []catalog.DescriptorModule {
	modules = applyClientOnlyIdentities(modules)
	for i := range modules {
		slices.Sort(modules[i].Provides)
		slices.Sort(modules[i].ClientOnly)
		normalizeDescriptorDependencies(modules[i].Dependencies)
	}
	slices.SortFunc(modules, func(a, b catalog.DescriptorModule) int {
		return cmp.Or(
			cmp.Compare(a.NestedPath, b.NestedPath),
			cmp.Compare(a.DescriptorPath, b.DescriptorPath),
			cmp.Compare(a.ID, b.ID),
			cmp.Compare(a.Version, b.Version),
			cmp.Compare(a.Ecosystem, b.Ecosystem),
		)
	})
	return modules
}

// applyClientOnlyIdentities drops client-only declarations from the server
// inventory and records their identities on the modules that remain. A loader
// excludes those candidates from a dedicated server, so a requirement whose
// only candidate is client-only is filtered rather than reported missing.
func applyClientOnlyIdentities(
	modules []catalog.DescriptorModule,
) []catalog.DescriptorModule {
	var kept []catalog.DescriptorModule
	var clientOnly []string
	for _, module := range modules {
		if !module.ClientSideOnly {
			kept = append(kept, module)
			continue
		}
		clientOnly = append(clientOnly, descriptorModuleNames(module)...)
	}
	if len(clientOnly) == 0 {
		return modules
	}
	if len(kept) == 0 {
		return nil
	}
	for i := range kept {
		kept[i].ClientOnly = mergeModuleNames(kept[i].ClientOnly, clientOnly)
	}
	return kept
}

func descriptorModuleNames(module catalog.DescriptorModule) []string {
	names := make([]string, 0, len(module.Provides)+2)
	if module.ID != "" {
		names = append(names, module.ID)
	}
	names = append(names, module.Provides...)
	if module.Group != "" && module.ID != "" {
		names = append(names, module.Group+":"+module.ID)
	}
	return names
}

func mergeModuleNames(existing, added []string) []string {
	merged := slices.Concat(existing, added)
	slices.Sort(merged)
	return slices.Compact(merged)
}

func normalizeDescriptorDependencies(deps []catalog.DescriptorDependency) {
	slices.SortFunc(deps, compareDescriptorDependency)
	for i := range deps {
		normalizeDescriptorDependencies(deps[i].AnyOf)
		normalizeDescriptorDependencies(deps[i].AllOf)
		normalizeDescriptorDependencies(deps[i].Unless)
	}
}

func compareDescriptorDependency(a, b catalog.DescriptorDependency) int {
	return cmp.Or(
		cmp.Compare(a.Role, b.Role),
		cmp.Compare(a.ID, b.ID),
		cmp.Compare(a.Constraint, b.Constraint),
		cmp.Compare(a.Ordering, b.Ordering),
		cmp.Compare(a.Phase, b.Phase),
		cmp.Compare(a.Load, b.Load),
		compareBool(a.JoinClasspath, b.JoinClasspath),
		cmp.Compare(a.Provider, b.Provider),
		cmp.Compare(a.ProjectID, b.ProjectID),
		cmp.Compare(a.ModuleID, b.ModuleID),
	)
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

// inspectArchive reads one archive with the descriptor precedence of loader
// and decodes every nested archive the descriptor bundles.
func inspectArchive(
	z *zip.Reader,
	loader catalog.Ecosystem,
	member string,
	depth int,
	minecraft string,
	inputs *descriptorInputs,
) ([]catalog.DescriptorModule, error) {
	if depth > 16 {
		return nil, fmt.Errorf("nested archive depth exceeds 16")
	}
	decoded, err := decodeArchiveDescriptor(z, loader, member, minecraft, inputs)
	if err != nil {
		return nil, err
	}
	if decoded == nil {
		return nil, nil
	}
	modules := decoded.catalogModules()
	if decoded.SkipNested {
		return modules, nil
	}
	err = nestedArchives(
		z,
		decoded.Nested,
		fsutil.MaxNestedZipEntryBytes,
		func(jar string, nested *zip.Reader, err error) error {
			if err != nil {
				return err
			}
			if nested == nil {
				return fmt.Errorf("missing nested JAR %s", jar)
			}
			path := jar
			if member != "" {
				path = member + "/" + path
			}
			nestedModules, err := inspectArchive(nested, loader, path, depth+1, minecraft, nil)
			if err != nil {
				return err
			}
			modules = append(modules, nestedModules...)
			return nil
		},
	)
	if err != nil {
		return nil, err
	}
	return modules, nil
}

// decodeArchiveDescriptor reads the first descriptor ecosystem in the loader's
// precedence order that the archive carries.
func decodeArchiveDescriptor(
	z *zip.Reader,
	loader catalog.Ecosystem,
	member string,
	minecraft string,
	inputs *descriptorInputs,
) (*decodedDescriptor, error) {
	decoded, err := readDescriptors(z, loader, descriptorRead{
		member:    member,
		minecraft: minecraft,
		view:      moduleDescriptors,
		inputs:    inputs,
	})
	if err != nil || len(decoded) == 0 {
		return nil, err
	}
	return decoded[0], nil
}

func inspectPython(
	ctx context.Context,
	path string,
) ([]catalog.DescriptorModule, error) {
	code := `import ast,json,sys
m=ast.parse(open(sys.argv[1],encoding="utf-8").read())
for n in m.body:
 if isinstance(n,ast.Assign) and any(isinstance(t,ast.Name) and t.id=="PLUGIN_METADATA" for t in n.targets):
  print(json.dumps(ast.literal_eval(n.value)));break
else: raise ValueError("missing static PLUGIN_METADATA")`
	data, err := exec.CommandContext(ctx, "python3", "-c", code, path).Output()
	if err != nil {
		return nil, fmt.Errorf("inspect Python plugin metadata: %w", err)
	}
	descriptor, err := parseMCDRPluginFile(data)
	if err != nil {
		return nil, err
	}
	decoded, err := mcdrDecodedDescriptor(nil, descriptor, "", moduleDescriptors)
	if err != nil {
		return nil, err
	}
	return decoded.catalogModules(), nil
}

func ModuleProvides(m catalog.DescriptorModule, id string) bool {
	if m.Ecosystem == catalog.EcosystemBukkit {
		return strings.EqualFold(m.ID, id) ||
			slices.ContainsFunc(m.Provides, func(p string) bool {
				return strings.EqualFold(p, id)
			})
	}
	return m.ID == id || slices.Contains(m.Provides, id)
}
