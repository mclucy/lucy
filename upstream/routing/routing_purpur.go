package routing

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

type purpurBuildInfo struct {
	Project  string `json:"project"`
	Build    string `json:"build"`
	Version  string `json:"version"`
	Result   string `json:"result"`
	MD5      string `json:"md5"`
	Metadata struct {
		Type string `json:"type"`
	} `json:"metadata"`
}

type purpurVersionInfo struct {
	Project string `json:"project"`
	Version string `json:"version"`
	Builds  struct {
		Latest purpurBuildInfo   `json:"latest"`
		All    []purpurBuildInfo `json:"all"`
	} `json:"builds"`
}

func (b purpurBuildInfo) selectable(minecraft version.Version) bool {
	_, numeric := buildNumber(b.Build)
	return numeric && (b.Project == "" || b.Project == "purpur") &&
		(b.Version == "" || b.Version == minecraft.String()) &&
		(b.Result == "" || b.Result == "SUCCESS") && strings.TrimSpace(b.MD5) != ""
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
	} else if _, ok := buildNumber(build.String()); !ok {
		return purpurBuildInfo{}, fmt.Errorf("invalid Purpur build %q", build)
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
	if !info.selectable(minecraft) ||
		(!floating(selector) && info.Build != selector.String()) {
		return info, fmt.Errorf("no Purpur build %s for Minecraft %s", selector, minecraft)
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
	return nil
}

// purpurBuilds lists every published build for a Minecraft version. The
// detailed version document carries every build's MD5 in one response.
func (r *Router) purpurBuilds(
	ctx context.Context,
	minecraft version.Version,
) (purpurVersionInfo, error) {
	var listed purpurVersionInfo
	endpoint := purpurProjectURL + "/" + minecraft.String() + "?detailed=true"
	found, err := r.buildMetadata(ctx, endpoint, "", &listed)
	if err != nil || !found {
		return purpurVersionInfo{}, err
	}
	if (listed.Project != "" && listed.Project != "purpur") ||
		(listed.Version != "" && listed.Version != minecraft.String()) {
		return purpurVersionInfo{}, fmt.Errorf(
			"unexpected Purpur metadata for Minecraft %s", minecraft,
		)
	}
	if listed.Builds.All == nil {
		if listed.Builds.Latest.Build == "" {
			return purpurVersionInfo{}, fmt.Errorf(
				"missing Purpur build list for Minecraft %s", minecraft,
			)
		}
		listed.Builds.All = []purpurBuildInfo{listed.Builds.Latest}
	}
	return listed, nil
}

func (r *Router) purpurProductBuilds(
	ctx context.Context,
	minecraft version.Version,
) (upstream.ServerProductBuilds, error) {
	var result upstream.ServerProductBuilds
	listed, err := r.purpurBuilds(ctx, minecraft)
	if err != nil {
		return result, err
	}
	latest := listed.Builds.Latest
	result.Builds = make([]upstream.ServerProductBuild, 0, len(listed.Builds.All))
	for _, build := range listed.Builds.All {
		if !build.selectable(minecraft) {
			continue
		}
		v := version.Version(build.Build)
		stability := upstream.BuildUnknown
		if build.Metadata.Type == "experimental" {
			stability = upstream.BuildPrerelease
		}
		result.Builds = append(result.Builds, upstream.ServerProductBuild{
			Version:   v,
			Stability: stability,
		})
		if build.Build == latest.Build && latest.selectable(minecraft) {
			result.Default = v
		}
	}
	slices.SortFunc(result.Builds, func(a, b upstream.ServerProductBuild) int {
		// Canonical decimal build numbers sort by digit count, then by value.
		return cmp.Or(
			cmp.Compare(len(b.Version), len(a.Version)),
			cmp.Compare(b.Version, a.Version),
		)
	})
	result.Builds = slices.Compact(result.Builds)
	return result, nil
}

// identifyPurpurBuild matches a Purpur jar digest against the published builds
// for a Minecraft version. Failed builds omit the digest, and an empty digest
// never matches.
func (r *Router) identifyPurpurBuild(
	ctx context.Context,
	minecraft version.Version,
	md5 string,
) (version.Version, bool, error) {
	if md5 == "" {
		return "", false, nil
	}
	listed, err := r.purpurBuilds(ctx, minecraft)
	if err != nil {
		return "", false, err
	}
	builds := listed.Builds.All
	for index := len(builds) - 1; index >= 0; index-- {
		build := builds[index]
		if !build.selectable(minecraft) {
			continue
		}
		if strings.EqualFold(build.MD5, md5) {
			return version.Version(build.Build), true, nil
		}
	}
	return "", false, nil
}
