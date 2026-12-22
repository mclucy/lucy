package bootstrap

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/maven"
	"github.com/mclucy/lucy/internal/shell"
	"github.com/mclucy/lucy/linkmode"
	serverpkg "github.com/mclucy/lucy/server"
)

// Launch describes how a prepared server tree starts.
type Launch struct {
	// Command runs the server from its directory.
	Command string
	// Handler is the MCDReforged log handler that parses the server stream.
	Handler string
}

// prepareRequest carries one bootstrap method execution.
type prepareRequest struct {
	ctx       context.Context
	root      string
	locked    document.LockedServer
	corePath  string
	installer *zip.Reader
	link      linkmode.Mode
	java      string
	output    io.Writer
	progress  Progress
}

// methodContract is the closed behavior of one bootstrap method. A loader
// method derives its core path and one exact output from its loader
// coordinate; every other method keeps a fixed core path.
type methodContract struct {
	launch    Launch
	launchJar func(document.LockedServer) string
	core      string
	loader    string
	label     string
	exact     []OutputSpec
	scopes    []OutputSpec
	optional  func(document.LockedServer) map[string]OutputSpec
	// inputZone classifies one placed input; nil means managed.
	inputZone func(serverRelativePath string) OutputZone
	// installer lists the arguments of the native installer entry point. It
	// is nil when the method runs no installer tool.
	installer []string
}

// core: path of the core artifact, empty when the method keeps no copy.
func (c methodContract) corePath(locked document.LockedServer) (string, error) {
	if c.loader != "" {
		return loaderLibraryPath(c.loader, c.label, locked.CoreVersion.String())
	}
	return c.core, nil
}

// outputs reports the exact outputs and bounded scopes of a locked server.
func (c methodContract) outputs(locked document.LockedServer) ([]OutputSpec, []OutputSpec, error) {
	exact := slices.Clone(c.exact)
	if c.loader != "" {
		loaderPath, err := c.corePath(locked)
		if err != nil {
			return nil, nil, fmt.Errorf("resolving %s loader path: %w", c.label, err)
		}
		exact = append(exact, OutputSpec{Path: loaderPath, Zone: ZoneManaged})
	}
	if c.launchJar != nil {
		jar := c.launchJar(locked)
		if err := document.SafeRelativePath(jar); err != nil {
			return nil, nil, err
		}
		exact = append(exact, managed(jar))
	}
	return exact, c.scopes, nil
}

func (c methodContract) prepare(request prepareRequest) error {
	switch request.locked.Bootstrap {
	case serverpkg.BootstrapMethodVanilla:
		return placeArtifact(
			request.corePath,
			filepath.Join(request.root, "server.jar"),
			request.link,
		)
	case serverpkg.BootstrapMethodPaperclip:
		return preparePaperclip(
			request.ctx,
			request.root,
			request.corePath,
			request.link,
			request.java,
			request.output,
		)
	case serverpkg.BootstrapMethodFabric:
		return prepareFabric(request.root, request.locked, request.corePath, request.link)
	case serverpkg.BootstrapMethodQuilt:
		return prepareQuilt(request.root, request.locked, request.corePath, request.link)
	case serverpkg.BootstrapMethodForgeLegacy:
		// All files come from locked inputs. Check the entry point before
		// committing a tree that has no generated launch scripts.
		_, err := jarMain(filepath.Join(request.root, forgeUniversalJar))
		return err
	case serverpkg.BootstrapMethodForge, serverpkg.BootstrapMethodForgeJar:
		return prepareForgeInstaller(
			request.ctx,
			request.root,
			request.locked,
			request.corePath,
			request.installer,
			request.java,
			request.output,
			request.progress,
		)
	}
	return fmt.Errorf("unsupported bootstrap method %s", request.locked.Bootstrap)
}

func managedInput(string) OutputZone { return ZoneManaged }

func managed(path string) OutputSpec { return OutputSpec{Path: path, Zone: ZoneManaged} }

func managedScope(scope string) OutputSpec { return OutputSpec{Scope: scope, Zone: ZoneManaged} }

// bootstrapMethods is the single descriptor table of bootstrap behavior.
var bootstrapMethods = map[serverpkg.BootstrapMethod]methodContract{
	serverpkg.BootstrapMethodVanilla: {
		launch: Launch{Command: "java -jar server.jar nogui", Handler: "vanilla_handler"},
		core:   "server.jar",
		exact:  []OutputSpec{managed("server.jar")},
	},
	serverpkg.BootstrapMethodPaperclip: {
		launch: Launch{Command: "java -jar server.jar nogui", Handler: "bukkit_handler"},
		core:   "server.jar",
		exact:  []OutputSpec{managed("server.jar")},
		scopes: []OutputSpec{managedScope("versions/"), managedScope("libraries/"), managedScope("cache/")},
	},
	serverpkg.BootstrapMethodFabric: {
		launch: Launch{Command: "sh run.sh", Handler: "vanilla_handler"},
		loader: "net.fabricmc:fabric-loader",
		label:  "Fabric",
		exact: []OutputSpec{
			managed("run.sh"),
			managed("run.bat"),
			managed("fabric-server-launch.jar"),
			managed("fabric-server-launcher.properties"),
		},
		scopes: []OutputSpec{managedScope("libraries/")},
	},
	serverpkg.BootstrapMethodQuilt: {
		launch: Launch{Command: "java -jar quilt-server-launch.jar nogui", Handler: "vanilla_handler"},
		loader: "org.quiltmc:quilt-loader",
		label:  "Quilt",
		exact: []OutputSpec{
			managed("quilt-server-launch.jar"),
			managed("quilt-server-launcher.properties"),
		},
		scopes: []OutputSpec{managedScope("libraries/")},
	},
	serverpkg.BootstrapMethodForgeLegacy: {
		launch:    Launch{Command: "java -jar " + forgeUniversalJar + " nogui", Handler: "forge_handler"},
		installer: []string{"--installServer"},
	},
	serverpkg.BootstrapMethodForgeJar: {
		launch: Launch{Handler: "forge_handler"},
		launchJar: func(locked document.LockedServer) string {
			return "forge-" + locked.Minecraft.String() + "-" + locked.CoreVersion.String() + ".jar"
		},
		scopes:    forgeProcessorScopes,
		inputZone: forgeInputZone,
		installer: []string{"--installServer"},
	},
	serverpkg.BootstrapMethodForge: {
		launch: Launch{Command: "sh run.sh", Handler: "forge_handler"},
		exact: []OutputSpec{
			managed("run.sh"),
			managed("run.bat"),
			{Path: "user_jvm_args.txt", Zone: ZoneSeed},
			{Path: "README.txt", Zone: ZoneSeed},
		},
		scopes: forgeProcessorScopes,
		optional: func(locked document.LockedServer) map[string]OutputSpec {
			shim := forgeRootShimPath(locked)
			if shim == "" {
				return nil
			}
			return map[string]OutputSpec{shim: managed(shim)}
		},
		inputZone: forgeInputZone,
		installer: []string{"--installServer"},
	},
}

var forgeProcessorScopes = []OutputSpec{
	{Scope: ".bootstrap-data/", Zone: ZoneBootstrapOnly},
	managedScope("libraries/"),
}

func forgeInputZone(serverRelativePath string) OutputZone {
	if isForgeDiscardInput(serverRelativePath) {
		return ZoneBootstrapOnly
	}
	return ZoneManaged
}

// methodContractFor returns the behavior table entry of method.
func methodContractFor(method serverpkg.BootstrapMethod) (methodContract, error) {
	contract, ok := bootstrapMethods[method]
	if !ok {
		return methodContract{}, method.Validate()
	}
	return contract, nil
}

// LaunchFor reports the start command and log handler of a locked server.
func LaunchFor(locked document.LockedServer) Launch {
	contract, ok := bootstrapMethods[locked.Bootstrap]
	if !ok {
		return bootstrapMethods[serverpkg.BootstrapMethodVanilla].launch
	}
	launch := contract.launch
	if contract.launchJar != nil {
		launch.Command = "java -jar " + shell.Quote(contract.launchJar(locked)) + " nogui"
	}
	return launch
}

// Outputs reports the known server-relative managed paths of a method.
// Preflight validation and staged output classification share this contract.
func Outputs(locked document.LockedServer) ([]string, error) {
	exact, _, err := validateContract(locked)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, spec := range exact {
		if spec.Zone == ZoneManaged {
			paths = append(paths, spec.Path)
		}
	}
	slices.Sort(paths)
	return paths, nil
}

// CorePath returns the server-relative path where the method keeps the core
// artifact unchanged, or an empty path when it keeps no copy.
func CorePath(locked document.LockedServer) (string, error) {
	contract, err := methodContractFor(locked.Bootstrap)
	if err != nil {
		return "", err
	}
	return contract.corePath(locked)
}

// InputPath places one locked input in the server tree of method. Libraries
// follow the Maven layout under libraries/. The Mojang server jar lands where
// the method's launcher or patcher reads it.
func InputPath(method serverpkg.BootstrapMethod, input catalog.Artifact) (string, error) {
	if _, err := methodContractFor(method); err != nil {
		return "", err
	}
	return inputPath(method, input)
}

const forgeUniversalJar = "forge-universal.jar"

func inputPath(method serverpkg.BootstrapMethod, input catalog.Artifact) (string, error) {
	var placed string
	switch {
	case method == serverpkg.BootstrapMethodForgeLegacy && input.Provider == catalog.ProviderForge:
		placed = forgeUniversalJar
	case input.Provider == catalog.ProviderMaven:
		p, err := maven.Path(input.ProjectID)
		if err != nil {
			return "", err
		}
		placed = path.Join("libraries", p)
		if !strings.HasPrefix(placed, "libraries/") {
			return "", fmt.Errorf("library %s escapes libraries/", input.ProjectID)
		}
	case input.Provider == catalog.ProviderMojang && input.ProjectID == "minecraft":
		placed = "server.jar"
		if method == serverpkg.BootstrapMethodPaperclip || method == serverpkg.BootstrapMethodForgeLegacy {
			v := input.Version.String()
			if v == "" || strings.ContainsAny(v, "/\\") || strings.Contains(v, "..") {
				return "", fmt.Errorf("invalid Mojang server version %q", v)
			}
			if method == serverpkg.BootstrapMethodForgeLegacy {
				placed = "minecraft_server." + v + ".jar"
			} else {
				placed = "cache/mojang_" + v + ".jar"
			}
		}
	case input.Provider == catalog.ProviderMojang && input.ProjectID == "server-mappings":
		placed = "server-mappings.txt"
	default:
		return "", fmt.Errorf(
			"bootstrap input %s:%s has no place in a %s server tree",
			input.Provider, input.ProjectID, method,
		)
	}
	if err := document.SafeRelativePath(placed); err != nil {
		return "", err
	}
	return placed, nil
}

// inputPaths places every locked input of server in input order.
func inputPaths(server document.LockedServer) ([]string, error) {
	paths := make([]string, len(server.Inputs))
	seen := make(map[string]bool, len(server.Inputs))
	for i, input := range server.Inputs {
		placed, err := inputPath(server.Bootstrap, input)
		if err != nil {
			return nil, err
		}
		if seen[placed] {
			return nil, fmt.Errorf("two locked inputs land at %s", placed)
		}
		seen[placed] = true
		paths[i] = placed
	}
	return paths, nil
}
