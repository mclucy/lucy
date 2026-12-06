package bootstrap

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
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

// methodContract is the closed behavior of one bootstrap method.
type methodContract struct {
	launch    Launch
	outputs   func(document.LockedServer) (exact, scopes []OutputSpec, err error)
	optional  func(document.LockedServer) map[string]OutputSpec
	inputZone func(serverRelativePath string) OutputZone
	corePath  func(document.LockedServer) (string, error)
	inputPath func(serverpkg.BootstrapMethod, catalog.Artifact) (string, error)
	prepare   func(prepareRequest) error
	// installer lists the arguments of the native installer entry point. It
	// is nil when the method runs no installer tool.
	installer []string
}

func managedInput(string) OutputZone { return ZoneManaged }

// bootstrapMethods is the single descriptor table of bootstrap behavior.
var bootstrapMethods = map[serverpkg.BootstrapMethod]methodContract{
	serverpkg.BootstrapMethodVanilla: {
		launch: Launch{Command: "java -jar server.jar nogui", Handler: "vanilla_handler"},
		outputs: func(document.LockedServer) ([]OutputSpec, []OutputSpec, error) {
			return []OutputSpec{
				{Path: "server.jar", Zone: ZoneManaged},
			}, nil, nil
		},
		inputZone: managedInput,
		corePath: func(document.LockedServer) (string, error) {
			return "server.jar", nil
		},
		inputPath: inputPath,
		prepare: func(request prepareRequest) error {
			return placeArtifact(
				request.corePath,
				filepath.Join(request.root, "server.jar"),
				request.link,
			)
		},
	},
	serverpkg.BootstrapMethodPaperclip: {
		launch: Launch{Command: "java -jar server.jar nogui", Handler: "bukkit_handler"},
		outputs: func(document.LockedServer) ([]OutputSpec, []OutputSpec, error) {
			return []OutputSpec{
				{Path: "server.jar", Zone: ZoneManaged},
			}, []OutputSpec{
				{Scope: "versions/", Zone: ZoneManaged},
				{Scope: "libraries/", Zone: ZoneManaged},
				{Scope: "cache/", Zone: ZoneManaged},
			}, nil
		},
		inputZone: managedInput,
		corePath: func(document.LockedServer) (string, error) {
			return "server.jar", nil
		},
		inputPath: inputPath,
		prepare: func(request prepareRequest) error {
			return preparePaperclip(
				request.ctx,
				request.root,
				request.corePath,
				request.link,
				request.java,
				request.output,
			)
		},
	},
	serverpkg.BootstrapMethodFabric: {
		launch: Launch{Command: "sh run.sh", Handler: "vanilla_handler"},
		outputs: func(locked document.LockedServer) ([]OutputSpec, []OutputSpec, error) {
			loaderPath, err := fabricLoaderPath(locked.CoreVersion.String())
			if err != nil {
				return nil, nil, fmt.Errorf("resolving Fabric loader path: %w", err)
			}
			return []OutputSpec{
				{Path: "run.sh", Zone: ZoneManaged},
				{Path: "run.bat", Zone: ZoneManaged},
				{Path: "fabric-server-launch.jar", Zone: ZoneManaged},
				{Path: "fabric-server-launcher.properties", Zone: ZoneManaged},
				{Path: loaderPath, Zone: ZoneManaged},
			}, []OutputSpec{
				{Scope: "libraries/", Zone: ZoneManaged},
			}, nil
		},
		inputZone: managedInput,
		corePath: func(locked document.LockedServer) (string, error) {
			return fabricLoaderPath(locked.CoreVersion.String())
		},
		inputPath: inputPath,
		prepare: func(request prepareRequest) error {
			return prepareFabric(request.root, request.locked, request.corePath, request.link)
		},
	},
	serverpkg.BootstrapMethodQuilt: {
		launch: Launch{Command: "java -jar quilt-server-launch.jar nogui", Handler: "vanilla_handler"},
		outputs: func(locked document.LockedServer) ([]OutputSpec, []OutputSpec, error) {
			loaderPath, err := quiltLoaderPath(locked.CoreVersion.String())
			if err != nil {
				return nil, nil, fmt.Errorf("resolving Quilt loader path: %w", err)
			}
			return []OutputSpec{
				{Path: "quilt-server-launch.jar", Zone: ZoneManaged},
				{Path: "quilt-server-launcher.properties", Zone: ZoneManaged},
				{Path: loaderPath, Zone: ZoneManaged},
			}, []OutputSpec{
				{Scope: "libraries/", Zone: ZoneManaged},
			}, nil
		},
		inputZone: managedInput,
		corePath: func(locked document.LockedServer) (string, error) {
			return quiltLoaderPath(locked.CoreVersion.String())
		},
		inputPath: inputPath,
		prepare: func(request prepareRequest) error {
			return prepareQuilt(request.root, request.locked, request.corePath, request.link)
		},
	},
	serverpkg.BootstrapMethodForge: {
		launch: Launch{Command: "sh run.sh", Handler: "forge_handler"},
		outputs: func(document.LockedServer) ([]OutputSpec, []OutputSpec, error) {
			return []OutputSpec{
				{Path: "run.sh", Zone: ZoneManaged},
				{Path: "run.bat", Zone: ZoneManaged},
				{Path: "user_jvm_args.txt", Zone: ZoneSeed},
				{Path: "README.txt", Zone: ZoneSeed},
			}, []OutputSpec{
				{Scope: ".bootstrap-data/", Zone: ZoneBootstrapOnly},
				{Scope: "libraries/", Zone: ZoneManaged},
			}, nil
		},
		optional: func(locked document.LockedServer) map[string]OutputSpec {
			shim := forgeRootShimPath(locked)
			if shim == "" {
				return nil
			}
			return map[string]OutputSpec{
				shim: {Path: shim, Zone: ZoneManaged},
			}
		},
		inputZone: func(serverRelativePath string) OutputZone {
			if isForgeDiscardInput(serverRelativePath) {
				return ZoneBootstrapOnly
			}
			return ZoneManaged
		},
		corePath: func(document.LockedServer) (string, error) {
			return "", nil
		},
		inputPath: inputPath,
		prepare: func(request prepareRequest) error {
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
		},
		installer: []string{"--installServer"},
	},
}

// methodContractFor returns the behavior table entry of method.
func methodContractFor(method serverpkg.BootstrapMethod) (methodContract, error) {
	contract, ok := bootstrapMethods[method]
	if !ok {
		return methodContract{}, method.Validate()
	}
	return contract, nil
}

// LaunchFor reports the start command and log handler of a bootstrap method.
// Methods that generate no launcher of their own start server.jar directly.
func LaunchFor(method serverpkg.BootstrapMethod) Launch {
	contract, ok := bootstrapMethods[method]
	if !ok {
		return bootstrapMethods[serverpkg.BootstrapMethodVanilla].launch
	}
	return contract.launch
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
		if spec.Zone != ZoneManaged {
			continue
		}
		paths = append(paths, spec.Path)
	}
	slices.Sort(paths)
	return paths, nil
}
