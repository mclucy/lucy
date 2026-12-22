package routing

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"path"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/maven"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	versionpkg "github.com/mclucy/lucy/version"
)

type mavenLibrary struct {
	Name           string   `json:"name"`
	URL            string   `json:"url"`
	ServerRequired bool     `json:"serverreq"`
	Checksums      []string `json:"checksums"`
	Downloads      struct {
		Artifact *struct {
			Path string `json:"path"`
			URL  string `json:"url"`
			SHA1 string `json:"sha1"`
		} `json:"artifact"`
	} `json:"downloads"`
}

// libraryInput turns one profile library into a bootstrap input. The library
// coordinate decides its placement, so a download that declares a different
// path fails resolution. The second result is false when the profile names a
// library that cannot be downloaded: Forge declares the client classifier with
// an empty artifact URL because the jar exists nowhere public.
func libraryInput(
	lib mavenLibrary,
	z *zip.Reader,
	version versionpkg.Version,
) (catalog.Artifact, bool, error) {
	download := lib.Downloads.Artifact
	p, err := maven.Path(lib.Name)
	if err != nil {
		return catalog.Artifact{}, false, err
	}
	if download != nil && download.Path != "" && download.Path != p {
		return catalog.Artifact{}, false, fmt.Errorf(
			"library %s declares download path %s, but its coordinate places it at %s",
			lib.Name, download.Path, p,
		)
	}
	a := catalog.Artifact{
		Provider:  catalog.ProviderMaven,
		ProjectID: lib.Name,
		Version:   version,
		Filename:  path.Base(p),
		Hashes:    map[string]string{},
	}
	if z != nil {
		found, err := embeddedInput(z, "maven/"+p, &a)
		if err != nil || found {
			return a, found, err
		}
	}
	if download != nil && download.URL == "" {
		return catalog.Artifact{}, false, nil
	}
	if download != nil {
		a.URL = download.URL
	}
	if a.URL == "" {
		base := lib.URL
		if base == "" {
			base = "https://libraries.minecraft.net/"
		}
		a.URL = strings.TrimRight(base, "/") + "/" + p
	}
	if download != nil && download.SHA1 != "" {
		a.Hashes["sha1"] = download.SHA1
	}
	return a, true, nil
}

func embeddedInput(z *zip.Reader, name string, a *catalog.Artifact) (bool, error) {
	raw, err := zipBytes(z, name)
	if err != nil || raw == nil {
		return false, err
	}
	a.Embedded = name
	sum := sha256.Sum256(raw)
	a.Hashes["sha256"] = hex.EncodeToString(sum[:])
	return true, nil
}

func zipBytes(z *zip.Reader, name string) ([]byte, error) {
	raw, _, err := fsutil.ReadZipEntry(z, name, fsutil.MaxNestedZipEntryBytes)
	return raw, err
}

func (r *Router) resolveInstaller(
	ctx context.Context,
	req upstream.ServerProductRequest,
	out *upstream.ServerProductResolution,
	installer string,
) error {
	z, err := zip.OpenReader(installer)
	if err != nil {
		return err
	}
	defer z.Close()
	raw, err := zipBytes(&z.Reader, "install_profile.json")
	if err != nil {
		return err
	}
	if raw == nil {
		return fmt.Errorf("installer has no install_profile.json")
	}
	var profile installerProfile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return err
	}
	if profile.Install != nil && req.Product == server.ProductForge {
		profile.Minecraft = profile.Install.Minecraft
	}
	if profile.Minecraft != req.Minecraft.String() {
		return fmt.Errorf(
			"%s installer targets Minecraft %s, requested %s",
			req.Product,
			profile.Minecraft,
			req.Minecraft,
		)
	}
	out.ProductVersion = req.ProductVersion
	if floating(out.ProductVersion) {
		out.ProductVersion = versionpkg.Version(strings.TrimSuffix(
			strings.TrimPrefix(
				out.Artifact.Filename,
				req.Product.String()+"-",
			),
			"-installer.jar",
		))
		if req.Product == server.ProductForge {
			out.ProductVersion = versionpkg.Version(strings.TrimPrefix(
				out.ProductVersion.String(),
				req.Minecraft.String()+"-",
			))
		}
	}
	out.Artifact.Version = out.ProductVersion
	if profile.JSON != "" {
		raw, err := zipBytes(&z.Reader, strings.TrimPrefix(profile.JSON, "/"))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &profile.VersionInfo); err != nil {
			return err
		}
	}
	if req.Product == server.ProductForge && len(profile.Processors) == 0 {
		return r.resolveLegacyForge(
			ctx,
			&z.Reader,
			&profile,
			out,
		)
	}
	out.Bootstrap = server.BootstrapMethodForge
	if req.Product == server.ProductForge && profile.launchesJar() {
		out.Bootstrap = server.BootstrapMethodForgeJar
	}
	profile.Libraries = append(profile.Libraries, profile.VersionInfo.Libraries...)
	seen := map[string]bool{}
	for _, lib := range profile.Libraries {
		input, downloadable, err := libraryInput(lib, &z.Reader, out.ProductVersion)
		if err != nil {
			return err
		}
		if !downloadable || seen[input.ProjectID] {
			continue
		}
		seen[input.ProjectID] = true
		out.Inputs = append(out.Inputs, input)
	}
	if out.Bootstrap == server.BootstrapMethodForgeJar {
		return nil
	}
	// Processors may need Mojang server mappings in addition to the server JAR.
	var index struct {
		Versions []struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"versions"`
	}
	if err := r.Metadata(ctx, mojangVersionManifestURL, &index); err != nil {
		return err
	}
	for _, v := range index.Versions {
		if v.ID != req.Minecraft.String() {
			continue
		}
		var detail struct {
			Downloads map[string]struct {
				URL  string `json:"url"`
				SHA1 string `json:"sha1"`
			} `json:"downloads"`
		}
		if err := r.Metadata(ctx, v.URL, &detail); err != nil {
			return err
		}
		if mapping, ok := detail.Downloads["server_mappings"]; ok {
			out.Inputs = append(out.Inputs, catalog.Artifact{
				Provider:  catalog.ProviderMojang,
				ProjectID: "server-mappings",
				Version:   req.Minecraft,
				Filename:  "server-mappings.txt",
				URL:       mapping.URL,
				Hashes:    map[string]string{"sha1": mapping.SHA1},
			})
		}
		break
	}
	r.logger.Debug(
		"routing: installer inputs resolved",
		"product", req.Product,
		"version", out.ProductVersion,
		"inputs", len(out.Inputs),
	)
	return nil
}

type installerProfile struct {
	Minecraft  string         `json:"minecraft"`
	Path       string         `json:"path"`
	JSON       string         `json:"json"`
	Libraries  []mavenLibrary `json:"libraries"`
	Processors []struct {
		Args []string `json:"args"`
	} `json:"processors"`
	Install *struct {
		Minecraft string `json:"minecraft"`
		FilePath  string `json:"filePath"`
	} `json:"install"`
	VersionInfo struct {
		Libraries []mavenLibrary `json:"libraries"`
	} `json:"versionInfo"`
}

// Newer installers can name a root shim as well as generate launch files.
// The processor outputs distinguish them from direct JAR launches.
func (p *installerProfile) launchesJar() bool {
	if p.Path == "" {
		return false
	}
	for _, processor := range p.Processors {
		for _, arg := range processor.Args {
			if strings.HasSuffix(arg, "/unix_args.txt") {
				return false
			}
		}
	}
	return true
}
