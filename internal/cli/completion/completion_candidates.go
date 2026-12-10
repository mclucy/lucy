package completion

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"time"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/config"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/java"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
)

// javaDiscoveryTimeout bounds machine probing because a shell waits for
// completion output.
const javaDiscoveryTimeout = 750 * time.Millisecond

// StaticPackageEcosystemCandidates lists ecosystems that own package
// requirements, including MCDR, which wraps a server without serving packages
// of its own.
func StaticPackageEcosystemCandidates() []CompletionCandidate {
	ecosystems := catalog.Ecosystems()
	candidates := make([]CompletionCandidate, 0, len(ecosystems))
	for _, ecosystem := range ecosystems {
		if !ecosystem.ServesPackages() && ecosystem != catalog.EcosystemMCDR {
			continue
		}
		candidates = append(candidates, CompletionCandidate{
			Value:       ecosystem.String(),
			Description: ecosystem.Title(),
		})
	}
	return candidates
}

func StaticLogLevelCandidates() []CompletionCandidate {
	return []CompletionCandidate{
		{Value: "debug", Description: "Detailed internal diagnostics"},
		{Value: "info", Description: "Normal progress and results"},
		{Value: "warn", Description: "Recoverable problems"},
		{Value: "error", Description: "Failures that stop the command"},
		{Value: "fatal", Description: "Only the most severe failures"},
	}
}

// ProductCandidates lists server products. createOnly keeps the products that
// can install a new server.
func ProductCandidates(createOnly bool) []CompletionCandidate {
	products := server.Products()
	candidates := make([]CompletionCandidate, 0, len(products))
	for _, product := range products {
		if createOnly && !product.SupportsCreate() {
			continue
		}
		candidates = append(candidates, CompletionCandidate{
			Value:       product.String(),
			Description: product.Title(),
		})
	}
	return candidates
}

// MinecraftVersionCandidates lists the latest keyword before the versions the
// workspace currently records. keywords adds it; channels also adds release
// and snapshot for products that track Minecraft's channels.
func MinecraftVersionCandidates(
	root string,
	keywords bool,
	channels bool,
) []CompletionCandidate {
	candidates := make([]CompletionCandidate, 0, 5)
	seen := make(map[string]bool, 5)
	add := func(value, description string) {
		if value == "" || seen[value] {
			return
		}
		seen[value] = true
		candidates = append(candidates, CompletionCandidate{
			Value:       value,
			Description: description,
		})
	}
	if keywords {
		add("latest", "Version the selected product serves")
		if channels {
			add("release", "Latest stable Minecraft release")
			add("snapshot", "Latest Minecraft snapshot")
		}
	}
	if manifest, ok := readManifest(root); ok {
		addConcreteMinecraft(add, manifest.Server.Minecraft)
	}
	if lock, ok := readLock(root); ok {
		addConcreteMinecraft(add, lock.Server.Minecraft)
	}
	return candidates
}

func addConcreteMinecraft(
	add func(value, description string),
	minecraft version.Version,
) {
	if !concreteVersion(minecraft) {
		return
	}
	add(minecraft.String(), "Current Minecraft version")
}

// CoreVersionCandidates lists the core versions the workspace records.
func CoreVersionCandidates(root string) []CompletionCandidate {
	candidates := make([]CompletionCandidate, 0, 2)
	seen := make(map[string]bool, 2)
	add := func(value version.Version) {
		if !concreteVersion(value) || seen[value.String()] {
			return
		}
		seen[value.String()] = true
		candidates = append(candidates, CompletionCandidate{
			Value:       value.String(),
			Description: "Current core version",
		})
	}
	if manifest, ok := readManifest(root); ok {
		add(manifest.Server.Core.ProductVersion)
	}
	if lock, ok := readLock(root); ok {
		add(lock.Server.CoreVersion)
	}
	return candidates
}

// MCDRVersionCandidates lists the MCDReforged versions the workspace records.
func MCDRVersionCandidates(root string) []CompletionCandidate {
	candidates := make([]CompletionCandidate, 0, 2)
	seen := make(map[string]bool, 2)
	add := func(value version.Version) {
		if !concreteVersion(value) || seen[value.String()] {
			return
		}
		seen[value.String()] = true
		candidates = append(candidates, CompletionCandidate{
			Value:       value.String(),
			Description: "Current MCDReforged version",
		})
	}
	if manifest, ok := readManifest(root); ok {
		if manifest.MCDR != nil {
			add(manifest.MCDR.Version)
		}
	}
	if lock, ok := readLock(root); ok {
		if lock.MCDR != nil {
			add(lock.MCDR.Version)
		}
	}
	return candidates
}

// JavaVersionCandidates lists the automatic choice, LTS majors, installed
// majors, and the manifest selection, in that order.
func JavaVersionCandidates(
	ctx context.Context,
	root string,
	logger *log.Logger,
) []CompletionCandidate {
	candidates := make([]CompletionCandidate, 0, 9)
	seen := make(map[string]bool, 9)
	add := func(major int, description string) {
		if major <= 0 {
			return
		}
		value := strconv.Itoa(major)
		if seen[value] {
			return
		}
		seen[value] = true
		candidates = append(candidates, CompletionCandidate{
			Value:       value,
			Description: description,
		})
	}
	seen["auto"] = true
	candidates = append(candidates, CompletionCandidate{
		Value:       "auto",
		Description: "Mojang-recommended major (default)",
	})
	for _, major := range []int{8, 11, 17, 21, 25} {
		add(major, fmt.Sprintf("Java %d (LTS)", major))
	}
	discoveryContext, cancel := javaDiscoveryContext(ctx)
	defer cancel()
	runtimes, err := javaRuntimesForCompletion(discoveryContext, logger)
	if err == nil {
		discovered := make(map[int]bool, len(runtimes))
		for _, runtime := range runtimes {
			if runtime.Major > 0 {
				discovered[runtime.Major] = true
			}
		}
		majors := make([]int, 0, len(discovered))
		for major := range discovered {
			majors = append(majors, major)
		}
		slices.Sort(majors)
		for _, major := range majors {
			add(major, "Installed on this machine")
		}
	}
	if manifest, ok := readManifest(root); ok {
		add(manifest.Server.Java.Major(),
			"Declared in "+document.ManifestFilename)
	}
	return candidates
}

// JavaDistributionCandidates lists every branded build in declaration order.
func JavaDistributionCandidates() []CompletionCandidate {
	candidates := make([]CompletionCandidate, 0, len(java.Distributions)+1)
	candidates = append(candidates, CompletionCandidate{
		Value:       java.DistributionAny.String(),
		Description: java.DistributionAny.Title(),
	})
	for _, distribution := range java.Distributions {
		candidates = append(candidates, CompletionCandidate{
			Value:       distribution.String(),
			Description: distribution.Title(),
		})
	}
	return candidates
}

// ConfigKeyCandidates lists settable keys. forSet excludes the layer groups
// that Set rejects.
func ConfigKeyCandidates(forSet bool) []CompletionCandidate {
	keys := config.Keys()
	if forSet {
		keys = config.SettingKeys()
	}
	candidates := make([]CompletionCandidate, 0, len(keys))
	for _, key := range keys {
		candidates = append(candidates, CompletionCandidate{Value: key})
	}
	return candidates
}

// ConfigValueCandidates lists the values a known key accepts. Keys whose value
// is free-form, such as a proxy URL or an API key, intentionally offer none.
func ConfigValueCandidates(
	ctx context.Context,
	key string,
	logger *log.Logger,
) []CompletionCandidate {
	switch key {
	case "store.link":
		return []CompletionCandidate{
			{Value: "clone", Description: "Copy the stored file into the server"},
			{Value: "hardlink", Description: "Share the stored file through hard links"},
		}
	case "java.home":
		return javaHomeCandidates(ctx, logger)
	default:
		return nil
	}
}

func javaHomeCandidates(
	ctx context.Context,
	logger *log.Logger,
) []CompletionCandidate {
	discoveryContext, cancel := javaDiscoveryContext(ctx)
	defer cancel()
	runtimes, err := javaRuntimesForCompletion(discoveryContext, logger)
	if err != nil {
		return nil
	}
	candidates := make([]CompletionCandidate, 0, len(runtimes))
	for _, runtime := range runtimes {
		if runtime.Home == "" {
			continue
		}
		candidates = append(candidates, CompletionCandidate{
			Value: runtime.Home,
			Description: fmt.Sprintf(
				"Java %d · %s", runtime.Major, runtime.Build()),
		})
	}
	return sortedUniqueCandidates(candidates)
}

// javaRuntimesForCompletion returns discovery results within the context
// deadline even while probe workers are still unwinding.
func javaRuntimesForCompletion(
	ctx context.Context,
	logger *log.Logger,
) ([]javaruntime.Runtime, error) {
	// Windows has no process-group equivalent here, so completion skips
	// subprocess discovery instead of risking an uncontained launcher.
	if runtime.GOOS == "windows" {
		return nil, nil
	}
	type result struct {
		runtimes []javaruntime.Runtime
		err      error
	}
	done := make(chan result, 1)
	go func() {
		runtimes, err := javaruntime.DiscoverReadOnly(ctx, logger)
		done <- result{runtimes: runtimes, err: err}
	}()
	select {
	case res := <-done:
		return res.runtimes, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func javaDiscoveryContext(
	ctx context.Context,
) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, javaDiscoveryTimeout)
}

func concreteVersion(value version.Version) bool {
	return value != "" && !value.CanInfer() && !value.IsInvalid()
}
