package cache

import (
	"cmp"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Config struct {
	Enabled           bool          `json:"enabled"`
	DownloadMaxSize   int64         `json:"download_max_size"`
	DownloadKeepFor   time.Duration `json:"download_keep_for"`
	IndexMaxSize      int64         `json:"index_max_size"`
	IndexRefreshAfter time.Duration `json:"index_refresh_after"`
}

func DefaultCacheConfig() Config {
	return Config{
		Enabled:           true,
		DownloadMaxSize:   2 * 1024 * 1024 * 1024, // 2 GB
		DownloadKeepFor:   7 * 24 * time.Hour,     // 7 days
		IndexMaxSize:      50 * 1024 * 1024,       // 50 MB
		IndexRefreshAfter: 4 * time.Hour,          // 4 hours
	}
}

func (c *Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	checks := []struct {
		name  string
		value any
		ok    bool
	}{
		{"download_max_size", c.DownloadMaxSize, c.DownloadMaxSize > 0},
		{"download_keep_for", c.DownloadKeepFor, c.DownloadKeepFor > 0},
		{"index_max_size", c.IndexMaxSize, c.IndexMaxSize > 0},
		{"index_refresh_after", c.IndexRefreshAfter, c.IndexRefreshAfter > 0},
	}
	for _, check := range checks {
		if !check.ok {
			return fmt.Errorf("%s must be positive, got %v", check.name, check.value)
		}
	}
	return nil
}

// maxSize is the storage quota for one entry kind.
func (c *Config) maxSize(kind EntryKind) int64 {
	if kind == KindMetadata {
		return c.IndexMaxSize
	}
	return c.DownloadMaxSize
}

// ttl is the retention for one entry kind.
func (c *Config) ttl(kind EntryKind) time.Duration {
	if kind == KindMetadata {
		return c.IndexRefreshAfter
	}
	return c.DownloadKeepFor
}

// expiredEntries uses the same boundary as cache lookups: an entry is dead
// once its expiration is reached.
func expiredEntries(entries map[key]*Entry, now time.Time) []key {
	var expired []key
	for k, entry := range entries {
		if !entry.Expiration.After(now) {
			expired = append(expired, k)
		}
	}
	return expired
}

type evictionTarget struct {
	key key
	exp time.Time
}

// evictionCandidates lists expired-first entries whose removal brings each
// kind under its quota, counting shared content once until its last reference
// leaves.
func evictionCandidates(entries map[key]*Entry, config Config) []evictionTarget {
	type objectKey struct {
		kind EntryKind
		hash string
	}
	totals := map[EntryKind]int64{}
	references := make(map[objectKey]int, len(entries))
	targets := make([]evictionTarget, 0, len(entries))
	for k, entry := range entries {
		object := objectKey{entry.Kind, entry.ContentHash}
		if references[object] == 0 {
			totals[entry.Kind] += entry.Size
		}
		references[object]++
		targets = append(targets, evictionTarget{k, entry.Expiration})
	}
	slices.SortFunc(targets, func(a, b evictionTarget) int {
		return cmp.Or(a.exp.Compare(b.exp), cmp.Compare(a.key, b.key))
	})
	var result []evictionTarget
	for _, target := range targets {
		entry := entries[target.key]
		if totals[entry.Kind] <= config.maxSize(entry.Kind) {
			continue
		}
		result = append(result, target)
		object := objectKey{entry.Kind, entry.ContentHash}
		references[object]--
		if references[object] == 0 {
			totals[entry.Kind] -= entry.Size
		}
	}
	return result
}

func canonicalizeKey(k string) key {
	u, err := url.Parse(k)
	if err != nil || u.Scheme == "" {
		return key(k)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443") {
		u.Host = u.Hostname()
	}
	if u.Path != "" {
		u.Path = path.Clean(u.Path)
	}
	if u.RawQuery != "" {
		params := u.Query()
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(params)) {
			vals := slices.Sorted(slices.Values(params[k]))
			for _, v := range vals {
				parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
			}
		}
		u.RawQuery = strings.Join(parts, "&")
	}
	u.Fragment, u.RawFragment = "", ""
	return key(u.String())
}

// speculateFilename prefers the server's Content-Disposition name and falls
// back to the last segment of the request URL.
func speculateFilename(resp *http.Response) string {
	if value := resp.Header.Get("Content-Disposition"); value != "" {
		if _, params, err := mime.ParseMediaType(value); err == nil {
			if filename, ok := params["filename"]; ok {
				return filename
			}
		}
	}
	u, err := url.Parse(resp.Request.URL.String())
	if err != nil {
		return ""
	}
	_, filename, found := strings.CutLast(u.Path, "/")
	if !found {
		return u.Path
	}
	return filename
}

// sanitizeFilename prevents path traversal by stripping directory components.
func sanitizeFilename(name, fallback string) string {
	name = filepath.Base(name)
	if name == "." || name == ".." || !filepath.IsLocal(name) {
		return fallback
	}
	return name
}

// containedUnder reports whether child is strictly inside parent.
func containedUnder(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
