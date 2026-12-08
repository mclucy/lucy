package toolchain

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/mclucy/lucy/internal/fsutil"
)

// probeCacheVersion is the layout version; other versions are ignored.
const probeCacheVersion = 1

// probeCacheFilename names the cache in Lucy's per-user cache.
const probeCacheFilename = "java-probes.json"

// probeCacheFile is the persisted form of the probe cache.
type probeCacheFile struct {
	Version int                   `json:"version"`
	Entries map[string]probeEntry `json:"entries"`
}

// probeEntry records one probe result. JavaHome keys it too: changing it makes
// a stub executable start another runtime.
type probeEntry struct {
	JavaHome     string           `json:"java_home"`
	Executable   fileIdentity     `json:"executable"`
	Release      *fileIdentity    `json:"release,omitempty"`
	Installation JavaInstallation `json:"installation"`
}

// probeCache is the in-memory cache; a nil cache stores nothing, and every
// cache failure costs a probe, never a result.
type probeCache struct {
	mutex   sync.Mutex
	path    string
	entries map[string]probeEntry
	dirty   bool
}

// loadProbeCache yields an empty cache when the file is unusable.
func loadProbeCache() *probeCache {
	cache := &probeCache{
		path:    probeCachePath(),
		entries: make(map[string]probeEntry),
	}
	if cache.path == "" {
		return cache
	}
	data, err := os.ReadFile(cache.path)
	if err != nil {
		cache.dirty = !errors.Is(err, os.ErrNotExist)
		return cache
	}
	var file probeCacheFile
	if err := json.Unmarshal(data, &file); err != nil || file.Version != probeCacheVersion {
		cache.dirty = true
		return cache
	}
	for key, entry := range file.Entries {
		cache.entries[key] = entry
	}
	return cache
}

// lookup requires the executable, its release file, and JAVA_HOME unchanged.
func (c *probeCache) lookup(executable string) (JavaInstallation, bool) {
	if c == nil {
		return JavaInstallation{}, false
	}
	key := canonical(executable)
	c.mutex.Lock()
	entry, ok := c.entries[key]
	c.mutex.Unlock()
	if !ok || entry.JavaHome != os.Getenv("JAVA_HOME") {
		return JavaInstallation{}, false
	}
	identity, ok := identify(key)
	if !ok || identity != entry.Executable {
		return JavaInstallation{}, false
	}
	if !releaseMatches(entry.Installation.Home, entry.Release) {
		return JavaInstallation{}, false
	}
	return entry.Installation, true
}

// store records a result without writing; it must carry no compiler.
func (c *probeCache) store(executable string, installation JavaInstallation) {
	if c == nil {
		return
	}
	key := canonical(executable)
	identity, ok := identify(key)
	if !ok {
		return
	}
	entry := probeEntry{
		JavaHome:     os.Getenv("JAVA_HOME"),
		Executable:   identity,
		Installation: installation,
	}
	if release, present := identify(filepath.Join(installation.Home, "release")); present {
		entry.Release = &release
	}
	c.mutex.Lock()
	c.entries[key] = entry
	c.dirty = true
	c.mutex.Unlock()
}

// save writes atomically and drops entries whose executables are gone.
func (c *probeCache) save() {
	if c == nil {
		return
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if !c.dirty || c.path == "" {
		return
	}
	entries := make(map[string]probeEntry, len(c.entries))
	for key, entry := range c.entries {
		if _, err := os.Stat(key); err != nil {
			continue
		}
		entries[key] = entry
	}
	data, err := json.Marshal(probeCacheFile{Version: probeCacheVersion, Entries: entries})
	if err != nil {
		return
	}
	if err := fsutil.AtomicWrite(c.path, data, 0o600); err != nil {
		return
	}
	c.entries = entries
	c.dirty = false
}

// releaseMatches compares the release file, including its absence.
func releaseMatches(home string, recorded *fileIdentity) bool {
	identity, present := identify(filepath.Join(home, "release"))
	return present == (recorded != nil) && (!present || identity == *recorded)
}

// probeCachePath returns "" when the platform names no cache directory.
func probeCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "lucy", "toolchain", probeCacheFilename)
}

// fileIdentity identifies one generation of a file. Platforms without device
// or inode numbers leave those fields zero.
type fileIdentity struct {
	Device   uint64 `json:"device"`
	Inode    uint64 `json:"inode"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified_ns"`
	Changed  int64  `json:"changed_ns"`
}

// identify reports false when path cannot be inspected.
func identify(path string) (fileIdentity, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return fileIdentity{}, false
	}
	return identityOf(info), true
}
