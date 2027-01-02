package routing

import (
	"archive/zip"
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/maven"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
)

// The last LaunchWrapper installers use the modern profile schema but still
// launch the bundled JAR directly. Only the older schema uses serverreq.
func (p *installerProfile) universalEntry() (string, error) {
	if p.Install != nil {
		entry := p.Install.FilePath
		if path.Base(entry) != entry || strings.Contains(entry, `\`) || !strings.HasSuffix(entry, ".jar") {
			return "", fmt.Errorf("invalid Forge universal JAR name %q", entry)
		}
		return entry, nil
	}
	rel, err := maven.Path(p.Path)
	if err != nil {
		return "", fmt.Errorf("Forge launch artifact: %w", err)
	}
	return "maven/" + rel, nil
}

func (r *Router) resolveLegacyForge(
	ctx context.Context,
	z *zip.Reader,
	profile *installerProfile,
	out *upstream.ServerProductResolution,
) error {
	entry, err := profile.universalEntry()
	if err != nil {
		return err
	}
	universal := catalog.Artifact{
		Provider:  catalog.ProviderForge,
		ProjectID: "universal",
		Version:   out.ProductVersion,
		Filename:  path.Base(entry),
		Hashes:    map[string]string{},
	}
	found, err := embeddedInput(z, entry, &universal)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("Forge installer has no universal JAR %s", entry)
	}
	out.Bootstrap = server.BootstrapMethodForgeLegacy
	out.Inputs = append(out.Inputs, universal)
	start := len(out.Inputs)
	for _, lib := range profile.VersionInfo.Libraries {
		if profile.Install != nil {
			if !lib.ServerRequired {
				continue
			}
			// Old profiles reference retired HTTP Forge mirrors.
			if lib.URL != "" {
				lib.URL = "https://maven.minecraftforge.net/"
			}
		} else if lib.Name == profile.Path {
			continue
		}
		input, downloadable, err := libraryInput(lib, nil, out.ProductVersion)
		if err != nil {
			return err
		}
		if !downloadable {
			return fmt.Errorf("Forge server library %s has no download", lib.Name)
		}
		if len(lib.Checksums) != 0 {
			// Pin the published JAR, not the alternate Pack200 build.
			input.Hashes["sha1"] = lib.Checksums[0]
		}
		out.Inputs = append(out.Inputs, input)
	}
	if len(out.Inputs) == start {
		return fmt.Errorf("Forge installer has no server libraries")
	}
	return r.trustMavenInputs(ctx, out.Inputs[start:], "sha1")
}
