package artifact

import (
	"archive/zip"
	"strconv"
	"strings"
)

const (
	neoforgeModsTomlPath       = "META-INF/neoforge.mods.toml"
	legacyNeoforgeModsTomlPath = "META-INF/mods.toml"
)

// readNeoforgeDescriptor selects the descriptor path of this FML line. FML 3
// (Minecraft 1.20.6) probes neoforge.mods.toml; earlier lines probe the shared
// mods.toml. Without a server version, report whichever descriptor the jar
// carries.
func readNeoforgeDescriptor(
	zipRdr *zip.Reader,
	minecraft string,
	inputs *descriptorInputs,
) (*decodedModsToml, error) {
	if minecraft == "" {
		descriptor, err := readModsToml(zipRdr, neoforgeModsTomlPath, inputs)
		if err != nil || descriptor != nil {
			return descriptor, err
		}
		return readModsToml(zipRdr, legacyNeoforgeModsTomlPath, inputs)
	}
	if neoforgeReadsNeoDescriptor(minecraft) {
		return readModsToml(zipRdr, neoforgeModsTomlPath, inputs)
	}
	return readModsToml(zipRdr, legacyNeoforgeModsTomlPath, inputs)
}

// neoforgeReadsNeoDescriptor reports whether the FML line for minecraft probes
// META-INF/neoforge.mods.toml. FML 3 starts with Minecraft 1.20.6.
func neoforgeReadsNeoDescriptor(minecraft string) bool {
	major, minor, patch, ok := minecraftVersion(minecraft)
	if !ok {
		return true
	}
	return major > 1 ||
		major == 1 && (minor > 20 || minor == 20 && patch >= 6)
}

func minecraftVersion(raw string) (major, minor, patch int, ok bool) {
	parts := strings.Split(raw, ".")
	if len(parts) < 2 {
		return 0, 0, 0, false
	}
	numbers := make([]int, 3)
	for i := 0; i < len(numbers) && i < len(parts); i++ {
		value, err := strconv.Atoi(parts[i])
		if err != nil {
			return 0, 0, 0, false
		}
		numbers[i] = value
	}
	return numbers[0], numbers[1], numbers[2], true
}
