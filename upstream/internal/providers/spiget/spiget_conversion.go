package spiget

import (
	"encoding/base64"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/internal/providers/providerapi"
	versionpkg "github.com/mclucy/lucy/version"
)

const (
	spigetAPIBaseURL     = "https://api.spiget.org/v2"
	spigotWebsiteBaseURL = "https://www.spigotmc.org/"
)

// ToSearchResults exposes the numeric resource ID as the project identity, the
// only stable, installable coordinate Spiget offers.
func (s searchResponse) ToSearchResults(source catalog.Provider) upstream.SearchResponse {
	return providerapi.SearchResults(source, s)
}

// SearchHit exposes one Spiget resource under its numeric identity.
func (r resourceResponse) SearchHit(source catalog.Provider) (upstream.SearchResult, bool) {
	if r.ID <= 0 {
		return upstream.SearchResult{}, false
	}
	item := upstream.NewSearchResult(r.project(source))
	item.Title = r.Name
	item.Description = r.Tag
	item.Downloads = r.Downloads
	return item, true
}

func (r *resourceResponse) project(source catalog.Provider) catalog.Project {
	id := strconv.FormatInt(r.ID, 10)
	return catalog.NewProject(source, id, id)
}

func (r resourceResponse) ToProjectInformation() catalog.Metadata {
	description := combineHTMLSections(
		decodeBase64HTML(r.Description),
		decodeBase64HTML(r.Documentation),
	)
	info := catalog.Metadata{
		Title:       r.Name,
		Brief:       r.Tag,
		Description: description,
		URLs:        make([]catalog.URL, 0, len(r.Links)+2),
	}
	appendLinkURLs(&info, r.Links)
	if r.SourceCodeLink != "" {
		info.URLs = append(info.URLs, catalog.URL{
			Name: "Source", Type: catalog.URLSource, URL: r.SourceCodeLink,
		})
	}
	if r.DonationLink != "" {
		info.URLs = append(info.URLs, catalog.URL{
			Name: "Donate", Type: catalog.URLSponsor, URL: r.DonationLink,
		})
	}
	return info
}

// ToBuild maps one Spiget resource version to a build. Spiget version records
// carry no game versions, loaders, or channel.
func (v versionResponse) ToBuild() upstream.Build {
	build := upstream.Build{
		Version:   strings.TrimSpace(v.Name),
		Published: releaseTime(v.ReleaseDate),
	}
	if build.Version == "" && v.ID > 0 {
		build.Version = strconv.FormatInt(v.ID, 10)
	}
	return build
}

// spigetVersion reports the human version label, falling back to the numeric
// version ID when the publisher left the label empty.
func spigetVersion(name string, id int64) versionpkg.Version {
	if name = strings.TrimSpace(name); name != "" {
		return versionpkg.Version(name)
	}
	if id > 0 {
		return versionpkg.Version(strconv.FormatInt(id, 10))
	}
	return versionpkg.Unknown
}

// artifactFilename names the local file for one published version. Spiget
// never reports the uploaded file name, so a Spiget-hosted version gets a name
// derived from provider fields. An external download URL names the file
// itself, so its last path element is used unchanged.
func artifactFilename(
	resourceID int64,
	projectName, versionName string,
	versionID int64,
	fileType, downloadURL string,
) string {
	if name := archiveFilename(downloadURL); name != "" {
		return name
	}
	base := input.UnicodeSlug(projectName)
	if base == "" {
		base = strconv.FormatInt(resourceID, 10)
	}
	label := sanitizeFilenamePart(versionName)
	if label == "" && versionID > 0 {
		label = strconv.FormatInt(versionID, 10)
	}
	if label != "" {
		base += "-" + label
	}
	return base + normalizedFileExtension(fileType)
}

// archiveFilename returns the file name of a direct plugin-archive URL, or ""
// when the URL addresses a release page instead of a plugin.
func archiveFilename(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	name := path.Base(parsed.Path)
	if name == "" || name == "." || name == "/" {
		return ""
	}
	if !strings.EqualFold(path.Ext(name), ".jar") {
		return ""
	}
	if strings.ContainsAny(name, "/\\") {
		return ""
	}
	return name
}

// sanitizeFilenamePart keeps a version label safe for a file name without
// dropping its readable form.
func sanitizeFilenamePart(part string) string {
	part = strings.TrimSpace(part)
	var b strings.Builder
	b.Grow(len(part))
	lastReplaced := false
	for _, r := range part {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' ||
			r == '_' || r == '-':
			b.WriteRune(r)
			lastReplaced = false
		case !lastReplaced:
			b.WriteByte('-')
			lastReplaced = true
		}
	}
	return strings.Trim(b.String(), "-.")
}

func normalizedFileExtension(fileType string) string {
	trimmed := strings.TrimSpace(fileType)
	if trimmed == "" || strings.EqualFold(trimmed, "external") {
		return ""
	}
	if strings.HasPrefix(trimmed, ".") {
		return trimmed
	}
	return "." + trimmed
}

func decodeBase64HTML(encoded string) string {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return ""
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	return string(decoded)
}

func combineHTMLSections(description, documentation string) string {
	switch {
	case description != "" && documentation != "":
		return description +
			"\n\n<hr />\n\n<h2>Documentation</h2>\n" + documentation
	case description != "":
		return description
	default:
		return documentation
	}
}

func appendLinkURLs(info *catalog.Metadata, links map[string]string) {
	for key, rawValue := range links {
		value := normalizeSpigetURL(rawValue)
		if value == "" {
			continue
		}
		name, kind := classifySpigetLink(key)
		info.URLs = append(
			info.URLs,
			catalog.URL{Name: name, Type: kind, URL: value},
		)
	}
}

func normalizeSpigetURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	if strings.HasPrefix(raw, "/") {
		return strings.TrimSuffix(spigotWebsiteBaseURL, "/") + raw
	}
	for _, prefix := range []string{"threads/", "resources/", "members/"} {
		if strings.HasPrefix(raw, prefix) {
			return spigotWebsiteBaseURL + raw
		}
	}
	return raw
}

func classifySpigetLink(key string) (string, catalog.URLType) {
	switch key {
	case "additionalInformation":
		return "Additional information", catalog.URLHome
	case "alternativeSupport":
		return "Support", catalog.URLForum
	case "discussion":
		return "Discussion", catalog.URLForum
	}
	if decoded := decodeBase64HTML(key); decoded != "" {
		if _, err := url.ParseRequestURI(decoded); err == nil {
			return "Link", catalog.URLMisc
		}
		return prettifyLinkName(decoded), catalog.URLMisc
	}
	return prettifyLinkName(key), catalog.URLMisc
}

func prettifyLinkName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Link"
	}
	name = strings.NewReplacer("-", " ", "_", " ").Replace(name)
	return strings.ToUpper(name[:1]) + name[1:]
}
