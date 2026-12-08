package routing

import (
	"context"
	"fmt"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

type purpurBuildInfo struct {
	Build   string `json:"build"`
	Version string `json:"version"`
	MD5     string `json:"md5"`
}

type purpurVersionInfo struct {
	Builds struct {
		Latest purpurBuildInfo   `json:"latest"`
		All    []purpurBuildInfo `json:"all"`
	} `json:"builds"`
}

// purpurBuild reads one build document. A floating selector asks for the
// latest build, and a document for another Minecraft version is rejected.
func (r *Router) purpurBuild(
	ctx context.Context,
	minecraft, selector version.Version,
) (purpurBuildInfo, error) {
	build := selector
	if floating(build) {
		build = "latest"
	}
	var info purpurBuildInfo
	endpoint := purpurProjectURL + "/" + minecraft.String() + "/" + build.String()
	if err := r.Metadata(ctx, endpoint, &info); err != nil {
		return info, err
	}
	if info.Version != minecraft.String() {
		return info, fmt.Errorf(
			"purpur release targets Minecraft %s, requested %s",
			info.Version,
			minecraft,
		)
	}
	return info, nil
}

// resolvePurpur selects a Purpur build for one Minecraft version. Purpur
// publishes Paperclip jars, and its build document carries the MD5 of the
// published download.
func (r *Router) resolvePurpur(
	ctx context.Context,
	req upstream.ServerProductRequest,
	out *upstream.ServerProductResolution,
) error {
	info, err := r.purpurBuild(ctx, req.Minecraft, req.ProductVersion)
	if err != nil {
		return err
	}
	out.ProductVersion = version.Version(info.Build)
	out.Artifact = catalog.Artifact{
		Provider:  catalog.ProviderPurpur,
		ProjectID: "purpur",
		ReleaseID: info.Build,
		Version:   version.Version(info.Build),
		Filename: "purpur-" + req.Minecraft.String() + "-" +
			info.Build + ".jar",
		URL: purpurProjectURL + "/" +
			req.Minecraft.String() + "/" + info.Build + "/download",
		Hashes: map[string]string{"md5": info.MD5},
	}
	out.Bootstrap = server.BootstrapMethodPaperclip
	r.logger.Debug(
		"routing: server product route selected",
		"product", req.Product,
		"provider", catalog.ProviderPurpur,
		"build", info.Build,
	)
	return nil
}

// purpurBuilds lists every published build for a Minecraft version. The
// detailed version document carries every build's MD5 in one response.
func (r *Router) purpurBuilds(
	ctx context.Context,
	minecraft version.Version,
) ([]purpurBuildInfo, error) {
	var listed purpurVersionInfo
	endpoint := purpurProjectURL + "/" + minecraft.String() + "?detailed=true"
	if err := r.Metadata(ctx, endpoint, &listed); err != nil {
		return nil, err
	}
	if len(listed.Builds.All) == 0 {
		return []purpurBuildInfo{listed.Builds.Latest}, nil
	}
	return listed.Builds.All, nil
}

// identifyPurpurBuild matches a Purpur jar digest against the published builds
// for a Minecraft version. Init walks builds from newest to oldest until one
// matches. Failed builds omit the digest, and an empty digest never matches.
func (r *Router) identifyPurpurBuild(
	ctx context.Context,
	minecraft version.Version,
	md5 string,
) (version.Version, bool, error) {
	if md5 == "" {
		return "", false, nil
	}
	builds, err := r.purpurBuilds(ctx, minecraft)
	if err != nil {
		return "", false, err
	}
	for index := len(builds) - 1; index >= 0; index-- {
		build := builds[index]
		if build.Build == "" {
			continue
		}
		if build.Version != "" && build.Version != minecraft.String() {
			continue
		}
		if build.MD5 == "" {
			continue
		}
		if strings.EqualFold(build.MD5, md5) {
			return version.Version(build.Build), true, nil
		}
	}
	return "", false, nil
}
