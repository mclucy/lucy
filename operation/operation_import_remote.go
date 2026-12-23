package operation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/importpack"
	"github.com/mclucy/lucy/upstream"
)

// ImportSource names where an import reads its archive from.
//
//sumtype:decl
type ImportSource interface {
	isImportSource()
	String() string
}

// Local is a path on this machine.
type Local struct{ Path string }

// URL is an http or https archive address.
type URL struct{ URL string }

// Pack is a modpack a provider publishes. Project is a slug or, for
// CurseForge, a numeric id. Version is empty when the source does not pin a
// version or file, so the resolver chooses the provider's latest pack.
type Pack struct {
	Provider catalog.Provider
	Project  string
	Version  string
}

func (Local) isImportSource() {}

func (URL) isImportSource() {}

func (Pack) isImportSource() {}

func (s Local) String() string { return s.Path }

// String omits user information, signed query parameters and fragments.
func (s URL) String() string {
	parsed, err := url.Parse(s.URL)
	if err != nil {
		return "invalid archive URL"
	}
	return archiveLabel(parsed)
}

func archiveLabel(parsed *url.URL) string {
	return parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()
}

func (s Pack) String() string {
	label := string(s.Provider) + ":" + s.Project
	if s.Version != "" {
		label += "@" + s.Version
	}
	return label
}

const (
	modrinthIdentifierPrefix   = "modrinth:"
	curseforgeIdentifierPrefix = "curseforge:"
)

// ParseImportSource classifies source as a local path, an http(s) archive
// address, or a provider modpack. A local path is returned unresolved; callers
// anchor it with the invocation directory and pass the absolute path to Import.
func ParseImportSource(source string) (ImportSource, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, errors.New("source must not be empty")
	}
	if pack, ok, err := parseRemotePack(source); ok {
		if err != nil {
			return nil, err
		}
		return pack, nil
	}
	scheme, rest, found := strings.Cut(source, "://")
	if !found {
		return Local{Path: source}, nil
	}
	if !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
		return nil, fmt.Errorf(
			"source %q uses unsupported URL scheme %q: use an http or https URL, a local path, or a modrinth: or curseforge: reference",
			source,
			scheme,
		)
	}
	if rest == "" {
		return nil, fmt.Errorf("import URL has no host: %s", source)
	}
	parsed, err := url.Parse(source)
	if err != nil {
		return nil, fmt.Errorf("parse import URL: %w", err)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("import URL has no host: %s", source)
	}
	return URL{URL: source}, nil
}

// remoteIdentifier recognizes one provider prefix and its reference form.
type remoteIdentifier struct {
	prefix         string
	provider       catalog.Provider
	label          string
	want           string
	numericVersion bool
}

var remoteIdentifiers = []remoteIdentifier{
	{
		prefix:   modrinthIdentifierPrefix,
		provider: catalog.ProviderModrinth,
		label:    "Modrinth",
		want:     "modrinth:<slug>[@<version>]",
	},
	{
		prefix:         curseforgeIdentifierPrefix,
		provider:       catalog.ProviderCurseForge,
		label:          "CurseForge",
		want:           "curseforge:<slug-or-id>[@<file-id>] with a numeric file id",
		numericVersion: true,
	},
}

// parseRemotePack recognizes provider identifiers and modpack project pages.
// ok is false for every other source. A recognized but malformed source
// reports ok with an error, so it fails before any file is touched.
func parseRemotePack(source string) (Pack, bool, error) {
	for _, identifier := range remoteIdentifiers {
		if len(source) < len(identifier.prefix) ||
			!strings.EqualFold(source[:len(identifier.prefix)], identifier.prefix) {
			continue
		}
		body := source[len(identifier.prefix):]
		project, version, pinned := strings.Cut(body, "@")
		if !validRemoteName(project) ||
			(pinned && !versionPart(version, identifier.numericVersion)) {
			return Pack{}, true, fmt.Errorf(
				"invalid %s source %q: want %s",
				identifier.label, identifier.prefix+body, identifier.want,
			)
		}
		return Pack{
			Provider: identifier.provider,
			Project:  project,
			Version:  version,
		}, true, nil
	}
	return parseRemotePage(source)
}

// packPage recognizes one provider's modpack project pages on its host.
type packPage struct {
	host           string
	path           []string
	provider       catalog.Provider
	versionSegment string
	numericVersion bool
	label          string
	want           string
}

var packPages = []packPage{
	{
		host:           "modrinth.com",
		path:           []string{"modpack"},
		provider:       catalog.ProviderModrinth,
		versionSegment: "version",
		label:          "Modrinth",
		want:           "https://modrinth.com/modpack/<slug>[/version/<version>]",
	},
	{
		host:           "curseforge.com",
		path:           []string{"minecraft", "modpacks"},
		provider:       catalog.ProviderCurseForge,
		versionSegment: "files",
		numericVersion: true,
		label:          "CurseForge",
		want:           "https://www.curseforge.com/minecraft/modpacks/<slug>[/files/<file-id>]",
	},
}

// parseRemotePage reads a modpack project page. ok is false when the URL is not
// a provider page, so direct archive URLs stay on their own path.
func parseRemotePage(source string) (Pack, bool, error) {
	parsed, err := url.Parse(source)
	if err != nil || parsed.Scheme != "https" {
		return Pack{}, false, nil
	}
	segments := strings.FieldsFunc(parsed.Path, func(r rune) bool { return r == '/' })
	host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	for _, page := range packPages {
		if host != page.host || !slices.Equal(segments[:min(len(segments), len(page.path))], page.path) {
			continue
		}
		return parsePackPage(source, segments[len(page.path):], page)
	}
	return Pack{}, false, nil
}

// parsePackPage reads the path after the provider's project prefix.
func parsePackPage(source string, rest []string, page packPage) (Pack, bool, error) {
	switch {
	case len(rest) == 1 && validRemoteName(rest[0]):
		return Pack{Provider: page.provider, Project: rest[0]}, true, nil
	case len(rest) == 3 && rest[1] == page.versionSegment &&
		validRemoteName(rest[0]) && versionPart(rest[2], page.numericVersion):
		return Pack{
			Provider: page.provider,
			Project:  rest[0],
			Version:  rest[2],
		}, true, nil
	}
	return Pack{}, true, fmt.Errorf(
		"unsupported %s modpack URL %q: want %s", page.label, source, page.want,
	)
}

func versionPart(value string, numeric bool) bool {
	if numeric {
		return isDecimal(value)
	}
	return validRemoteName(value)
}

// validRemoteName reports whether name can be a slug, id or version segment
// without separators, spaces or query characters.
func validRemoteName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`/\@?#`, r)
	})
}

func isDecimal(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// importSourceValue normalizes a non-nil source pointer to the value the import
// phases select on. A typed nil is not a source.
func importSourceValue(source ImportSource) (ImportSource, error) {
	switch value := source.(type) {
	case nil:
		return nil, errors.New("import source is required")
	case Local:
		return value, nil
	case *Local:
		if value == nil {
			return nil, errors.New("import source is required")
		}
		return *value, nil
	case URL:
		return value, nil
	case *URL:
		if value == nil {
			return nil, errors.New("import source is required")
		}
		return *value, nil
	case Pack:
		return value, nil
	case *Pack:
		if value == nil {
			return nil, errors.New("import source is required")
		}
		return *value, nil
	}
	return nil, fmt.Errorf("unsupported import source %T", source)
}

// resolveImportSource returns a local archive path for source and a release
// function for any temporary download.
func (s *Service) resolveImportSource(
	ctx context.Context,
	source ImportSource,
	sha256 string,
	network *cache.Client,
	progress importpack.Progress,
) (string, func(), error) {
	switch source := source.(type) {
	case Local:
		return localImportArchive(source.Path, sha256)
	case URL:
		request, err := archiveDownload(source, sha256)
		if err != nil {
			return "", nil, err
		}
		return fetchImportArchive(ctx, network, request, progress)
	case Pack:
		if network == nil {
			return "", nil, fmt.Errorf("import source %q requires a network client", source.String())
		}
		pack, err := s.source.ResolveImportPack(ctx, source.Provider, source.Project, source.Version)
		if err != nil {
			return "", nil, fmt.Errorf("resolve import source %q: %w", source.String(), err)
		}
		request, err := packDownload(source, pack, sha256)
		if err != nil {
			return "", nil, err
		}
		return fetchImportArchive(ctx, network, request, progress)
	}
	return "", nil, fmt.Errorf("unsupported import source %T", source)
}

// localImportArchive validates a local archive and its operator digest.
func localImportArchive(path, sha256 string) (string, func(), error) {
	if !filepath.IsAbs(path) {
		return "", nil, fmt.Errorf("import source must be an absolute path: %q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, fmt.Errorf("import source: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("import source is not a regular file: %s", path)
	}
	if err := verifyImportChecksum(path, cache.HashSHA256, sha256); err != nil {
		return "", nil, err
	}
	return path, func() {}, nil
}

// importDownload describes one archive download and its expected digests.
type importDownload struct {
	Source    string
	URL       string
	Filename  string
	Direct    bool
	Algorithm cache.HashAlgorithm
	Digest    string
	SHA256    string
}

// archiveDownload describes a direct archive URL download.
func archiveDownload(source URL, sha256 string) (importDownload, error) {
	parsed, err := url.Parse(source.URL)
	if err != nil {
		return importDownload{}, fmt.Errorf("parse import URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return importDownload{}, fmt.Errorf(
			"unsupported import source scheme %q: use a local file or an http(s) URL",
			parsed.Scheme,
		)
	}
	if parsed.Host == "" {
		return importDownload{}, fmt.Errorf("import URL has no host: %s", archiveLabel(parsed))
	}
	filename := path.Base(parsed.Path)
	if filename == "" || filename == "." || filename == "/" {
		filename = "import-source"
	}
	return importDownload{
		Source:   archiveLabel(parsed),
		URL:      source.URL,
		Filename: filename,
		Direct:   true,
		SHA256:   sha256,
	}, nil
}

// packDownload describes the download a resolved modpack names. The provider's
// digest, preferring SHA-512 over SHA-1, is checked on the materialized file.
func packDownload(source Pack, pack upstream.ImportPack, sha256 string) (importDownload, error) {
	label := source.String()
	rawURL := strings.TrimSpace(pack.URL)
	if rawURL == "" {
		return importDownload{}, fmt.Errorf("import source %q: resolved pack has no download URL", label)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return importDownload{}, fmt.Errorf("import source %q: parse resolved pack URL: %w", label, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return importDownload{}, fmt.Errorf(
			"import source %q: resolved pack URL scheme %q is not http or https",
			label,
			parsed.Scheme,
		)
	}
	if parsed.Host == "" {
		return importDownload{}, fmt.Errorf("import source %q: resolved pack URL has no host", label)
	}
	name := strings.TrimSpace(pack.Filename)
	if name == "" {
		return importDownload{}, fmt.Errorf("import source %q: resolved pack has no filename", label)
	}
	name = path.Base(name)
	if name == "." || name == ".." || name == "/" {
		return importDownload{}, fmt.Errorf(
			"import source %q: resolved pack filename %q is not a file name",
			label,
			pack.Filename,
		)
	}
	algorithm, digest := importPackDigest(pack.Hashes)
	if digest == "" && strings.TrimSpace(sha256) == "" {
		return importDownload{}, fmt.Errorf(
			"import source %q: resolved pack publishes no checksum; pass --sha256 with the expected digest to verify the download",
			label,
		)
	}
	return importDownload{
		Source:    label,
		URL:       rawURL,
		Filename:  name,
		Algorithm: algorithm,
		Digest:    digest,
		SHA256:    sha256,
	}, nil
}

// fetchImportArchive downloads one archive into a private directory and
// verifies the provider digest and the operator SHA-256 on the same bytes. The
// cache serves hits without verifying, so both checks run after the download.
func fetchImportArchive(
	ctx context.Context,
	network *cache.Client,
	request importDownload,
	progress importpack.Progress,
) (string, func(), error) {
	if network == nil {
		return "", nil, fmt.Errorf("import source %q requires a network client", request.Source)
	}
	dir, err := os.MkdirTemp("", "lucy-import-*")
	if err != nil {
		return "", nil, fmt.Errorf("create import download directory: %w", err)
	}
	release := func() { _ = os.RemoveAll(dir) }
	download, err := network.CachedDownload(ctx, request.URL, dir, cache.DownloadOptions{
		Kind:          cache.KindArtifact,
		BypassCache:   request.Direct,
		ExpectedHash:  request.Digest,
		HashAlgorithm: request.Algorithm,
		Filename:      request.Filename,
		FileMode:      0o600,
		WrapReader: func(r io.Reader, size int64) io.Reader {
			progress.Report(importpack.FileStarted{Name: request.Filename, Size: size})
			return cache.ProgressReader(r, size, func(read, total int64) {
				progress.Report(importpack.FileProgress{Name: request.Filename, Read: read, Total: total})
			})
		},
	})
	if err != nil {
		release()
		return "", nil, fmt.Errorf("download import source %q: %w", request.Source, err)
	}
	file := download.File.Name()
	if err := download.File.Close(); err != nil {
		release()
		return "", nil, err
	}
	if err := verifyImportChecksum(file, request.Algorithm, request.Digest); err != nil {
		release()
		return "", nil, fmt.Errorf("verify import source %q: %w", request.Source, err)
	}
	if err := verifyImportChecksum(file, cache.HashSHA256, request.SHA256); err != nil {
		release()
		return "", nil, err
	}
	progress.Report(importpack.FileDone{Name: request.Filename, FromCache: download.CacheHit})
	return file, release, nil
}

// importPackDigest selects the strongest digest a pack publishes. An absent
// digest yields HashNone, which the cache treats as no expectation.
func importPackDigest(hashes map[string]string) (cache.HashAlgorithm, string) {
	for _, candidate := range []struct {
		name      string
		algorithm cache.HashAlgorithm
	}{
		{name: "sha512", algorithm: cache.HashSHA512},
		{name: "sha1", algorithm: cache.HashSHA1},
	} {
		if digest := strings.ToLower(strings.TrimSpace(hashes[candidate.name])); digest != "" {
			return candidate.algorithm, digest
		}
	}
	return cache.HashNone, ""
}

// verifyImportChecksum checks one expected digest on the materialized file. An
// empty digest means the source published none.
func verifyImportChecksum(file string, algorithm cache.HashAlgorithm, digest string) error {
	if digest == "" {
		return nil
	}
	_, err := install.DigestFile(file, map[string]string{
		algorithm.String(): strings.ToLower(digest),
	})
	return err
}
