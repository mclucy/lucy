package loadermeta

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
)

type loaderResponses map[string]string

func (responses loaderResponses) RoundTrip(req *http.Request) (*http.Response, error) {
	body, ok := responses[req.URL.Path]
	if !ok {
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func (responses loaderResponses) provider(t *testing.T, definition Definition) *Provider {
	t.Helper()
	client := cache.New(t.TempDir(), cache.Config{}, &http.Client{Transport: responses}, nil)
	t.Cleanup(func() { _ = client.Close() })
	return New(client, definition)
}

func TestQuiltBuildsUseGlobalOrderAndExcludeIncompatibleLoaders(t *testing.T) {
	provider := loaderResponses{
		"/v3/versions/loader/1.21.1": `[
			{"loader":{"version":"0.30.2"}},
			{"loader":{"version":"0.31.0-beta.6"}}
		]`,
		"/v3/versions/loader": `[
			{"version":"0.31.0"},
			{"version":"0.31.0-beta.6"},
			{"version":"0.30.2"}
		]`,
	}.provider(t, quiltDefinition())

	got, err := provider.Builds(t.Context(), "1.21.1")
	if err != nil {
		t.Fatal(err)
	}
	want := []upstream.ServerProductBuild{
		{Version: "0.31.0-beta.6", Stability: upstream.BuildPrerelease},
		{Version: "0.30.2", Stability: upstream.BuildStable},
	}
	if !slices.Equal(got.Builds, want) {
		t.Fatalf("Quilt builds = %v, want %v", got.Builds, want)
	}
}

func TestFabricBuildsUseStableFlag(t *testing.T) {
	provider := loaderResponses{
		"/v2/versions/loader/1.21.1": `[
			{"loader":{"version":"0.17.0-beta.1"}},
			{"loader":{"version":"0.16.9"}},
			{"loader":{"version":"0.16.8"}}
		]`,
		"/v2/versions/loader": `[
			{"version":"0.17.0-beta.1","stable":false},
			{"version":"0.16.9","stable":true},
			{"version":"0.16.8","stable":false}
		]`,
	}.provider(t, Definition{
		APIBase:    "https://meta.fabricmc.net",
		APIVersion: "v2",
		StableFlag: true,
	})

	got, err := provider.Builds(t.Context(), "1.21.1")
	if err != nil {
		t.Fatal(err)
	}
	want := []upstream.ServerProductBuild{
		{Version: "0.17.0-beta.1", Stability: upstream.BuildPrerelease},
		{Version: "0.16.9", Stability: upstream.BuildStable},
		{Version: "0.16.8", Stability: upstream.BuildUnknown},
	}
	if !slices.Equal(got.Builds, want) {
		t.Fatalf("Fabric builds = %v, want %v", got.Builds, want)
	}
}

func TestResolveLoaderVersionExact(t *testing.T) {
	provider := loaderResponses{
		"/v3/versions/loader": `[
			{"version":"0.30.2"},
			{"version":"0.30.1-beta.4","maven":"org.quiltmc:quilt-loader:0.30.1-beta.4"}
		]`,
	}.provider(t, quiltDefinition())

	got, err := provider.ResolveLoaderVersion(t.Context(), "0.30.1-beta.4")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "0.30.1-beta.4" || got.Maven != "org.quiltmc:quilt-loader:0.30.1-beta.4" {
		t.Fatalf("wrong loader pin: %+v", got)
	}
	if got, err := provider.ResolveLoaderVersion(t.Context(), "0.30.0"); err == nil {
		t.Fatalf("unpublished pin resolved to %q", got.Version)
	}
}

func TestSelectGameVersion(t *testing.T) {
	versions := []gameVersionEntry{
		{Version: "1.21.2-pre1", Stable: false},
		{Version: "1.21.1", Stable: true},
		{Version: "1.21", Stable: true},
		{Version: "1.20.6", Stable: true},
	}

	stable, err := selectGameVersion(versions, version.Stable)
	if err != nil {
		t.Fatalf("select stable game version: %v", err)
	}
	if stable.Version != "1.21.1" {
		t.Fatalf("stable game = %q, want 1.21.1", stable.Version)
	}

	for _, selector := range []version.Version{version.Any, version.Beta} {
		got, err := selectGameVersion(versions, selector)
		if err != nil {
			t.Fatalf("select %s game version: %v", selector, err)
		}
		if got.Version != "1.21.2-pre1" {
			t.Fatalf("%s game = %q, want newest entry", selector, got.Version)
		}
	}

	explicit, err := selectGameVersion(
		versions,
		version.Version("1.20.6"),
	)
	if err != nil {
		t.Fatalf("select explicit game version: %v", err)
	}
	if explicit.Version != "1.20.6" {
		t.Fatalf("explicit game = %q, want 1.20.6", explicit.Version)
	}

	if got, err := selectGameVersion(
		versions,
		version.Version("1.21.3"),
	); err == nil {
		t.Fatalf("unknown game = %q, want an error", got.Version)
	}
}
