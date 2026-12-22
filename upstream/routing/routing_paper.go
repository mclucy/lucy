package routing

import (
	"archive/zip"
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mclucy/lucy/artifact"
	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

const (
	fillProjectBase = "https://fill.papermc.io/v3/projects/"
	fillUserAgent   = "lucy (+https://github.com/mclucy/lucy)"
)

// fillMetadata performs a Fill metadata request. Fill asks clients to identify
// themselves, while the generic Metadata helper sends no User-Agent.
func (r *Router) fillMetadata(
	ctx context.Context,
	endpoint string,
	target any,
) error {
	found, err := r.buildMetadata(ctx, endpoint, fillUserAgent, target)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("fetch failed: status %d", http.StatusNotFound)
	}
	return nil
}

// A 404 on a version or build endpoint means the provider does not publish
// that version or build. Other failures leave availability unknown.
func (r *Router) buildMetadata(
	ctx context.Context,
	endpoint, userAgent string,
	target any,
) (bool, error) {
	r.logger.Debug("routing: metadata request", "endpoint", endpoint)
	opts := cache.BytesRequestOptions{Kind: cache.KindMetadata}
	if userAgent != "" {
		opts.Headers = http.Header{"User-Agent": {userAgent}}
	}
	res, err := r.network.CachedGetRequest(ctx, endpoint, opts)
	if err != nil {
		return false, err
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		return false, nil
	case res.StatusCode < 200 || res.StatusCode >= 300:
		return false, fmt.Errorf("fetch failed: status %d", res.StatusCode)
	}
	if err := json.Unmarshal(res.Data, target); err != nil {
		return false, fmt.Errorf("decode %s: %w", endpoint, err)
	}
	return true, nil
}

// fillBuildsEndpoint builds a Fill v3 build-list URL. An empty channel keeps
// the unfiltered list.
func fillBuildsEndpoint(project, minecraft, channel string) string {
	endpoint := fillProjectBase + project + "/versions/" + minecraft + "/builds"
	if channel != "" {
		endpoint += "?channel=" + channel
	}
	return endpoint
}

// paperBuild is one build entry from the PaperMC fill API.
type paperBuild struct {
	ID        *int   `json:"id"`
	Channel   string `json:"channel"`
	Downloads struct {
		Server *struct {
			Name      string            `json:"name"`
			URL       string            `json:"url"`
			Checksums map[string]string `json:"checksums"`
		} `json:"server:default"`
	} `json:"downloads"`
}

func (b paperBuild) stability() upstream.BuildStability {
	switch b.Channel {
	case "STABLE", "RECOMMENDED":
		return upstream.BuildStable
	case "ALPHA", "BETA":
		return upstream.BuildPrerelease
	default:
		return upstream.BuildUnknown
	}
}

func (b paperBuild) selectable(selector version.Version) bool {
	return b.Downloads.Server != nil &&
		(selector != version.Stable || b.stability() == upstream.BuildStable)
}

func buildNumber(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && strconv.Itoa(n) == s
}

// identifyFillBuild matches a server jar digest against the published builds
// of a PaperMC fill project. Init uses it when a renamed jar no longer carries
// its build number.
func (r *Router) identifyFillBuild(
	ctx context.Context,
	project string,
	minecraft version.Version,
	sha256 string,
) (version.Version, bool, error) {
	// Fill has no digest lookup, and GraphQL only moves the same build list
	// behind an experimental schema, so the version's build list is the
	// narrowest documented request for matching a jar's checksum.
	var builds []paperBuild
	endpoint := fillBuildsEndpoint(project, minecraft.String(), "")
	if err := r.fillMetadata(ctx, endpoint, &builds); err != nil {
		return "", false, err
	}
	for _, build := range builds {
		asset := build.Downloads.Server
		if asset == nil || build.ID == nil {
			continue
		}
		if strings.EqualFold(asset.Checksums["sha256"], sha256) {
			return version.Version(strconv.Itoa(*build.ID)), true, nil
		}
	}
	return "", false, nil
}

func (r *Router) identifyPaperBuild(
	ctx context.Context,
	minecraft version.Version,
	sha256 string,
) (version.Version, bool, error) {
	return r.identifyFillBuild(ctx, "paper", minecraft, sha256)
}

func (r *Router) identifyFoliaBuild(
	ctx context.Context,
	minecraft version.Version,
	sha256 string,
) (version.Version, bool, error) {
	return r.identifyFillBuild(ctx, "folia", minecraft, sha256)
}

func (r *Router) paperBuilds(
	ctx context.Context,
	minecraft version.Version,
) (upstream.ServerProductBuilds, error) {
	var result upstream.ServerProductBuilds
	builds, err := r.paperCandidates(ctx, minecraft, version.Any)
	if err != nil {
		return result, err
	}
	result.Builds = make([]upstream.ServerProductBuild, 0, len(builds))
	for _, build := range builds {
		v := version.Version(strconv.Itoa(*build.ID))
		stability := build.stability()
		result.Builds = append(result.Builds, upstream.ServerProductBuild{
			Version:   v,
			Stability: stability,
		})
		if result.Default == "" {
			result.Default = v
		}
		if result.Recommended == "" && stability == upstream.BuildStable {
			result.Recommended = v
		}
	}
	return result, nil
}

// Fill's /builds/latest can name a build without a server download.
func (r *Router) paperCandidates(
	ctx context.Context,
	minecraft, selector version.Version,
) ([]paperBuild, error) {
	channel := ""
	if selector == version.Stable {
		channel = "STABLE,RECOMMENDED"
	}
	var builds []paperBuild
	endpoint := fillBuildsEndpoint("paper", minecraft.String(), channel)
	found, err := r.buildMetadata(ctx, endpoint, fillUserAgent, &builds)
	if err != nil || !found {
		return nil, err
	}
	if builds == nil {
		return nil, fmt.Errorf("missing Paper build list for Minecraft %s", minecraft)
	}
	candidates := builds[:0]
	for _, build := range builds {
		if build.ID == nil || *build.ID < 0 {
			return nil, fmt.Errorf("invalid Paper build ID for Minecraft %s", minecraft)
		}
		if build.selectable(selector) {
			candidates = append(candidates, build)
		}
	}
	slices.SortFunc(candidates, func(a, b paperBuild) int {
		return cmp.Compare(*b.ID, *a.ID)
	})
	return slices.CompactFunc(candidates, func(a, b paperBuild) bool {
		return *a.ID == *b.ID
	}), nil
}

func (r *Router) resolvePaper(
	ctx context.Context,
	req upstream.ServerProductRequest,
	out *upstream.ServerProductResolution,
) error {
	var build paperBuild
	if floating(req.ProductVersion) {
		builds, err := r.paperCandidates(ctx, req.Minecraft, req.ProductVersion)
		if err != nil {
			return err
		}
		if len(builds) == 0 {
			return noPaperBuildError(req)
		}
		build = builds[0]
	} else {
		requested := req.ProductVersion.String()
		id, ok := buildNumber(requested)
		if !ok {
			return noPaperBuildError(req)
		}
		endpoint := fillBuildsEndpoint("paper", req.Minecraft.String(), "") +
			"/" + requested
		found, err := r.buildMetadata(ctx, endpoint, fillUserAgent, &build)
		if err != nil {
			return err
		}
		if !found || build.ID == nil || *build.ID != id ||
			!build.selectable(req.ProductVersion) {
			return noPaperBuildError(req)
		}
	}
	asset := build.Downloads.Server
	v := strconv.Itoa(*build.ID)
	out.ProductVersion = version.Version(v)
	out.Bootstrap = server.BootstrapMethodPaperclip
	out.Artifact = catalog.Artifact{
		Provider:  catalog.ProviderPaperMC,
		ProjectID: "paper",
		ReleaseID: req.Minecraft.String() + "/" + v,
		FileID:    "server:default",
		Version:   version.Version(v),
		Filename:  asset.Name,
		URL:       asset.URL,
		Hashes:    asset.Checksums,
	}
	r.logger.Debug(
		"routing: paper build selected",
		"minecraft", req.Minecraft,
		"build", v,
		"channel", build.Channel,
		"requested", req.ProductVersion,
	)
	return nil
}

func noPaperBuildError(req upstream.ServerProductRequest) error {
	return fmt.Errorf(
		"no Paper build %s for Minecraft %s",
		req.ProductVersion,
		req.Minecraft,
	)
}

func (r *Router) resolveGithubProduct(
	ctx context.Context,
	req upstream.ServerProductRequest,
	out *upstream.ServerProductResolution,
	acquire artifact.Materializer,
) error {
	var repo struct {
		ID int64 `json:"id"`
	}
	api := "https://api.github.com/repos/" + req.Repository
	if err := r.Metadata(ctx, api, &repo); err != nil {
		return err
	}
	var releases []struct {
		ID         int64  `json:"id"`
		Tag        string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
		Draft      bool   `json:"draft"`
		Assets     []struct {
			ID     int64  `json:"id"`
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := r.Metadata(ctx, api+"/releases?per_page=100", &releases); err != nil {
		return err
	}
	for _, release := range releases {
		switch {
		case release.Draft:
			continue
		case !floating(req.ProductVersion) &&
			release.Tag != req.ProductVersion.String():
			continue
		case req.ProductVersion == version.Stable && release.Prerelease:
			continue
		}
		for _, asset := range release.Assets {
			if !strings.HasSuffix(asset.Name, ".jar") {
				continue
			}
			if req.FilePattern != "" {
				matched, err := filepath.Match(req.FilePattern, asset.Name)
				if err != nil {
					return err
				}
				if !matched {
					continue
				}
			}
			hashes := map[string]string{}
			if digest, ok := strings.CutPrefix(asset.Digest, "sha256:"); ok {
				hashes["sha256"] = digest
			}
			candidate := catalog.Artifact{
				Provider:  catalog.ProviderGitHub,
				ProjectID: strconv.FormatInt(repo.ID, 10),
				ReleaseID: strconv.FormatInt(release.ID, 10),
				FileID:    strconv.FormatInt(asset.ID, 10),
				Version:   version.Version(release.Tag),
				Filename:  asset.Name,
				URL:       asset.URL,
				Hashes:    hashes,
			}
			trial := *out
			trial.ProductVersion = version.Version(release.Tag)
			trial.Bootstrap = server.BootstrapMethodPaperclip
			materialized, err := acquire(ctx, &candidate)
			if err != nil {
				return err
			}
			candidate.Hashes = materialized.Hashes
			trial.Artifact = candidate
			if err := paperclipInput(&trial, materialized.Path); err != nil {
				continue
			}
			*out = trial
			r.logger.Debug(
				"routing: github fork core selected",
				"repository", req.Repository,
				"release", release.Tag,
				"asset", asset.Name,
			)
			return nil
		}
	}
	return fmt.Errorf(
		"no GitHub Paper fork artifact for Minecraft %s in %s",
		req.Minecraft,
		req.Repository,
	)
}

// paperclipInput records the Mojang server jar the Paperclip core downloads.
// Its download context names that jar, and bootstrap places it in the cache
// under the version this input carries.
func paperclipInput(out *upstream.ServerProductResolution, corePath string) error {
	z, err := zip.OpenReader(corePath)
	if err != nil {
		return err
	}
	defer z.Close()
	data, err := zipBytes(&z.Reader, "META-INF/download-context")
	if err != nil {
		return err
	}
	if data == nil {
		return fmt.Errorf("paper fork has no supported Paperclip download context")
	}
	fields := strings.Fields(string(data))
	if len(fields) != 3 {
		return fmt.Errorf("invalid Paperclip download context")
	}
	expected := "mojang_" + out.Minecraft.String() + ".jar"
	if fields[2] != expected {
		return fmt.Errorf(
			"core targets %s, requested Minecraft %s",
			fields[2],
			out.Minecraft,
		)
	}
	out.Inputs = []catalog.Artifact{{
		Provider:  catalog.ProviderMojang,
		ProjectID: "minecraft",
		Version:   out.Minecraft,
		Filename:  fields[2],
		URL:       fields[1],
		Hashes:    map[string]string{"sha256": fields[0]},
	}}
	return nil
}
