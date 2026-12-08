package resolve

import (
	serverpkg "github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

func fmlLoader(target Target) bool {
	runtime, ok := loaderRuntimes[target.Product]
	return ok && runtime.fml
}

func matchesLoaderCompatibility(
	raw string,
	module string,
	target Target,
	dialect versionpkg.Dialect,
) (bool, error) {
	for _, compatible := range loaderCompatibilityVersions(module, target) {
		matched, err := versionpkg.Match(raw, compatible, dialect)
		if err != nil {
			return false, err
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}

// loaderCompatibilityKey names one entry of a loader's built-in support
// matrix.
type loaderCompatibilityKey struct {
	product   serverpkg.Product
	minecraft versionpkg.Version
	module    string
}

// loaderCompatibilityMatrix mirrors the built-in version support matrices of
// Forge and NeoForge. A loader accepts a dependency when either the selected
// version or one of the module's compatibility versions satisfies the range.
// The entries and their exact Minecraft gates come from the FMLLoader classes
// shipped with the loader:
//
//   - NeoForge FML 1.0.16: 1.19.2 -> javafml 42, minecraft 1.19.1, forge 42.0.9
//   - NeoForge FML 4.0.x:  1.21.1 -> minecraft 1.21, neoforge 21.0.166
//   - NeoForge FML 11.0.16: no entries; 11.0.23 and 12.x cover 1.21.8
//     -> minecraft 1.21.7, neoforge 21.7.26-beta
//   - Forge FML 43.x:      1.19.2 -> javafml 42, minecraft 1.19.1, forge 42.0.9
//   - Forge FML 47.4.x:    1.20.1 -> forge 47.1.79
//   - Forge FML 52.x:      1.21.1 -> javafml 51, minecraft 1.21, forge 51.0.33
//   - Forge FML 54.x and 61.x keep the 1.21.1 gate, so they have no entries
//     on their own Minecraft version.
//
// A compatibility entry can satisfy a dependency even when no selected package
// provides the module, because the loader's matrix substitutes a version for
// modules such as languageloader.javafml.
var loaderCompatibilityMatrix = map[loaderCompatibilityKey][]versionpkg.Version{
	{serverpkg.ProductNeoForge, "1.19.2", "languageloader.javafml"}: {"42"},
	{serverpkg.ProductNeoForge, "1.19.2", "minecraft"}:              {"1.19.1"},
	{serverpkg.ProductNeoForge, "1.19.2", "forge"}:                  {"42.0.9"},
	{serverpkg.ProductNeoForge, "1.21.1", "minecraft"}:              {"1.21"},
	{serverpkg.ProductNeoForge, "1.21.1", "neoforge"}:               {"21.0.166"},
	{serverpkg.ProductNeoForge, "1.21.8", "minecraft"}:              {"1.21.7"},
	{serverpkg.ProductNeoForge, "1.21.8", "neoforge"}:               {"21.7.26-beta"},
	{serverpkg.ProductForge, "1.19.2", "languageloader.javafml"}:    {"42"},
	{serverpkg.ProductForge, "1.19.2", "minecraft"}:                 {"1.19.1"},
	{serverpkg.ProductForge, "1.19.2", "forge"}:                     {"42.0.9"},
	{serverpkg.ProductForge, "1.20.1", "forge"}:                     {"47.1.79"},
	{serverpkg.ProductForge, "1.21.1", "languageloader.javafml"}:    {"51"},
	{serverpkg.ProductForge, "1.21.1", "minecraft"}:                 {"1.21"},
	{serverpkg.ProductForge, "1.21.1", "forge"}:                     {"51.0.33"},
}

func loaderCompatibilityVersions(
	module string,
	target Target,
) []versionpkg.Version {
	return loaderCompatibilityMatrix[loaderCompatibilityKey{
		target.Product,
		target.Minecraft,
		module,
	}]
}
