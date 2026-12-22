package bootstrap

import (
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/maven"
	serverpkg "github.com/mclucy/lucy/server"
)

const (
	unixLaunchScript    = "run.sh"
	windowsLaunchScript = "run.bat"
	unixLaunchCommand   = "sh " + unixLaunchScript
	winLaunchCommand    = `.\` + windowsLaunchScript
	userJVMArgsFile     = "user_jvm_args.txt"
	forgeRoot           = "libraries/net/minecraftforge/forge/"
	neoForgeRoot        = "libraries/net/neoforged/neoforge/"
	unixArgsFile        = "unix_args.txt"
	winArgsFile         = "win_args.txt"
)

// JavaArgs excludes the Java executable selected for this workspace.
func (l Launch) JavaArgs() []string {
	if strings.HasSuffix(l.File, "_args.txt") {
		return []string{"@" + userJVMArgsFile, "@" + l.File, "nogui"}
	}
	jar := l.File
	if strings.HasPrefix(jar, "@") || strings.HasPrefix(jar, "-") {
		// A renamed launcher must not be expanded as a Java argument file.
		jar = "." + string(filepath.Separator) + jar
	}
	return []string{"-jar", jar, "nogui"}
}

// Command supplies MCDReforged's start_command for the generated layout.
func (l Launch) Command() string {
	return "java " + strings.Join(l.JavaArgs(), " ")
}

// IsDefaultLaunchCommand recognizes Lucy's unedited MCDR defaults, including
// commands generated for an earlier lock or a different host.
func IsDefaultLaunchCommand(command string) bool {
	switch command {
	case "":
		return false
	case unixLaunchCommand, winLaunchCommand:
		return true
	}
	for _, method := range bootstrapMethods {
		if method.launch.File != "" && command == method.launch.Command() {
			return true
		}
	}
	_, tail, _ := strings.CutLast(command, " @")
	argsFile, _, _ := strings.Cut(tail, " ")
	return forgeArgsPattern.MatchString(argsFile) && command == (Launch{File: argsFile}).Command()
}

// fabricLoaderPath returns the library path the Fabric method installs the
// locked loader to.
func fabricLoaderPath(version string) (string, error) {
	return loaderLibraryPath("net.fabricmc:fabric-loader", "Fabric", version)
}

// quiltLoaderPath returns the library path the Quilt method installs the
// locked loader to.
func quiltLoaderPath(version string) (string, error) {
	return loaderLibraryPath("org.quiltmc:quilt-loader", "Quilt", version)
}

// loaderLibraryPath returns the Maven-layout library path of a pinned loader.
func loaderLibraryPath(coordinate, loader, version string) (string, error) {
	if version == "" || version == "." || version == ".." || strings.ContainsAny(version, "/\\") {
		return "", fmt.Errorf("invalid %s loader version %q", loader, version)
	}
	p, err := maven.Path(coordinate + ":" + version)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(filepath.Join("libraries", p)), nil
}

// loaderClasspath returns the launcher classpath: the loader library followed
// by every pinned library input in lock order.
func loaderClasspath(loaderPath string, placed []string) []string {
	classpath := make([]string, 1, 1+len(placed))
	classpath[0] = loaderPath
	for _, rel := range placed {
		if strings.HasPrefix(rel, "libraries/") {
			classpath = append(classpath, rel)
		}
	}
	return classpath
}

// The path is a single unquoted shell word. Accept only version components,
// never separators, shell operators or additional command-line arguments.
var forgeArgsPattern = regexp.MustCompile(
	`^(?:` + forgeRoot + `\d+\.\d+(?:\.\d+)?(?:-(?:pre|rc)\d+)?-|` + neoForgeRoot + `)` +
		`\d+(?:\.\d+)+(?:[-+_][a-zA-Z0-9]+(?:\.[a-zA-Z0-9]+)*)*/` +
		`(?:` + regexp.QuoteMeta(unixArgsFile) + `|` + regexp.QuoteMeta(winArgsFile) + `)$`,
)

func forgeLaunchArgs(locked document.LockedServer) string {
	if locked.Product != serverpkg.ProductForge && locked.Product != serverpkg.ProductNeoForge {
		return ""
	}
	argsPath := forgeArgsPath
	if runtime.GOOS == "windows" {
		argsPath = forgeWinArgsPath
	}
	file := argsPath(locked.Product, locked.Minecraft.String(), locked.CoreVersion.String())
	if !forgeArgsPattern.MatchString(file) {
		return ""
	}
	return file
}

// forgeArgsPath returns the Unix launch arguments file generated for the
// locked Forge or NeoForge installation.
func forgeArgsPath(product serverpkg.Product, mcVersion, coreVersion string) string {
	return forgeVersionedPath(product, mcVersion, coreVersion, unixArgsFile)
}

// forgeWinArgsPath returns the Windows launch arguments file generated for the
// locked Forge or NeoForge installation.
func forgeWinArgsPath(product serverpkg.Product, mcVersion, coreVersion string) string {
	return forgeVersionedPath(product, mcVersion, coreVersion, winArgsFile)
}

// forgeVersionedPath returns the Maven-layout path of one generated file under
// the locked Forge or NeoForge version directory.
func forgeVersionedPath(product serverpkg.Product, mcVersion, coreVersion, name string) string {
	if product == serverpkg.ProductForge {
		return forgeRoot + mcVersion + "-" + coreVersion + "/" + name
	}
	return neoForgeRoot + coreVersion + "/" + name
}

// forgeRootShimPath returns the server-relative shim a shim-era Forge
// installer writes at the server root and run.sh invokes for its Java check.
// NeoForge and earlier Forge branches write no root shim.
func forgeRootShimPath(locked document.LockedServer) string {
	if locked.Product != serverpkg.ProductForge {
		return ""
	}
	return "forge-" + locked.Minecraft.String() + "-" + locked.CoreVersion.String() + "-shim.jar"
}

// isForgeDiscardInput reports whether a locked Forge input exists only for
// installer processor execution.
func isForgeDiscardInput(cleanPath string) bool {
	return cleanPath == "server-mappings.txt" ||
		cleanPath == "server.jar" ||
		strings.HasPrefix(cleanPath, ".bootstrap-data/")
}
