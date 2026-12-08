package discovery

import (
	"archive/zip"
	"encoding/json/v2"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/version"
)

// jarManifestPath is the manifest every recognized server product ships.
const jarManifestPath = "META-INF/MANIFEST.MF"

// mojangVersionJSONEntry is the version spec entry inside a Mojang server jar.
const mojangVersionJSONEntry = "version.json"

// manifestSections parses a JAR manifest into its main section followed by
// the named sections. Attribute names are lowercase; continuation lines are
// joined before a blank line ends a section.
func manifestSections(data []byte) []map[string]string {
	sections := []map[string]string{{}}
	for _, line := range unfoldManifestLines(data) {
		if strings.TrimSpace(line) == "" {
			if len(sections[len(sections)-1]) > 0 {
				sections = append(sections, map[string]string{})
			}
			continue
		}
		name, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		sections[len(sections)-1][strings.ToLower(strings.TrimSpace(name))] = strings.TrimSpace(value)
	}
	return sections
}

// unfoldManifestLines joins the continuation lines of a JAR manifest. A
// continuation line starts with a single space that is not part of the value.
func unfoldManifestLines(data []byte) []string {
	raw := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, " ") && len(lines) > 0 {
			lines[len(lines)-1] += line[1:]
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// manifestMainValue returns a main-section attribute value.
func manifestMainValue(manifest []map[string]string, key string) string {
	if len(manifest) == 0 {
		return ""
	}
	return manifest[0][strings.ToLower(key)]
}

// manifestValue returns the first occurrence of an attribute across sections.
func manifestValue(manifest []map[string]string, key string) string {
	key = strings.ToLower(key)
	for _, section := range manifest {
		if value := section[key]; value != "" {
			return value
		}
	}
	return ""
}

// readArchiveMainManifestValue returns one attribute of the main manifest
// section.
func readArchiveMainManifestValue(
	zipReader *zip.Reader,
	key string,
) (string, bool) {
	manifest, ok := readArchiveManifest(zipReader)
	if !ok {
		return "", false
	}
	value := manifestMainValue(manifest, key)
	return value, value != ""
}

// parseProperties parses a Java properties payload into key/value pairs.
func parseProperties(data []byte) map[string]string {
	properties := make(map[string]string)
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") ||
			strings.HasPrefix(line, "!") {
			continue
		}
		separator := strings.IndexAny(line, "=:\t ")
		if separator < 0 {
			continue
		}
		key := strings.TrimSpace(line[:separator])
		value := strings.TrimLeft(line[separator:], "=:\t ")
		properties[key] = strings.TrimSpace(value)
	}
	return properties
}

// versionJSON is the identity-bearing subset of a version.json payload.
type versionJSON struct {
	ID            version.Version
	Name          version.Version
	ReleaseTarget version.Version
	// installer reports a Forge installer control file, which carries
	// _comment and/or mainClass fields a real version spec never has.
	installer bool
}

// readVersionJSON parses a version.json payload.
func readVersionJSON(data []byte) (versionJSON, error) {
	var payload struct {
		ID            string   `json:"id"`
		Name          string   `json:"name"`
		ReleaseTarget string   `json:"release_target"`
		Comment       []string `json:"_comment"`
		MainClass     string   `json:"mainClass"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return versionJSON{}, err
	}
	return versionJSON{
		ID:            version.Version(strings.TrimSpace(payload.ID)),
		Name:          version.Version(strings.TrimSpace(payload.Name)),
		ReleaseTarget: version.Version(strings.TrimSpace(payload.ReleaseTarget)),
		installer:     len(payload.Comment) > 0 || payload.MainClass != "",
	}, nil
}

func (v versionJSON) versionCandidates() [3]version.Version {
	return [3]version.Version{v.ID, v.Name, v.ReleaseTarget}
}

// version returns the raw version the spec names, preferring id and then the
// human-readable fields. It keeps snapshots observable.
func (v versionJSON) version() version.Version {
	for _, candidate := range v.versionCandidates() {
		if concreteVersion(candidate) {
			return candidate
		}
	}
	return version.Unknown
}

// gameVersion returns the Minecraft release the spec names, or Unknown. The
// id field is authoritative; name and release_target cover legacy ids that
// append a build hash.
func (v versionJSON) gameVersion() version.Version {
	for _, candidate := range v.versionCandidates() {
		if isMinecraftReleaseVersion(string(candidate)) {
			return candidate
		}
	}
	return version.Unknown
}

// minecraftVersion returns the Minecraft version the spec names. An exact id
// or name wins because release_target only names the release a snapshot
// targets. A clean release from any field covers legacy ids that append a
// build hash.
func (v versionJSON) minecraftVersion() version.Version {
	for _, candidate := range [...]version.Version{v.ID, v.Name} {
		if isMinecraftReleaseVersion(string(candidate)) ||
			isMinecraftPrereleaseVersion(candidate) {
			return candidate
		}
	}
	if release := v.gameVersion(); release != version.Unknown {
		return release
	}
	if isMinecraftPrereleaseVersion(v.ReleaseTarget) {
		return v.ReleaseTarget
	}
	return version.Unknown
}

// isMinecraftReleaseVersion reports whether value is a positively identified
// Minecraft release id. Minecraft uses dotted numeric ids: the classic 1.x
// line and the year-based 26.x line. Arbitrary plugin versions such as 2.5.0
// are not release ids.
func isMinecraftReleaseVersion(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	return major == 1 || major >= 26
}

// isMinecraftPrereleaseVersion reports whether value is a Minecraft snapshot or
// prerelease id, which isMinecraftReleaseVersion rejects.
func isMinecraftPrereleaseVersion(value version.Version) bool {
	parsed, err := version.ParseVersion(value, version.DialectMinecraft)
	if err != nil || parsed == nil {
		return false
	}
	if release, ok := parsed.(*version.MinecraftVersion); ok {
		return release.Prerelease != ""
	}
	// The dialect parses releases and snapshots only, so the remaining type
	// is a snapshot.
	return true
}

// minecraftVersionFromName returns the first Minecraft release token in a
// product name, version string, or filename.
func minecraftVersionFromName(name string) version.Version {
	if len(name) >= len(".jar") &&
		strings.EqualFold(name[len(name)-len(".jar"):], ".jar") {
		name = name[:len(name)-len(".jar")]
	}
	for _, token := range strings.FieldsFunc(name, func(r rune) bool {
		return r == '-' || r == '_' || r == '+' || r == '/' ||
			r == '\\' || unicode.IsSpace(r)
	}) {
		token = strings.Trim(token, ".,;:()[]")
		if isMinecraftReleaseVersion(token) {
			return version.Version(token)
		}
	}
	return version.Unknown
}

// minecraftVersionPrefix returns the Minecraft release a version string
// starts with, after removing any product prefixes. It is the anchored form
// for manifest and property fields, where only the leading token is a
// version.
func minecraftVersionPrefix(
	value string,
	prefixes ...string,
) version.Version {
	value = strings.TrimSpace(value)
	for _, prefix := range prefixes {
		value = strings.TrimPrefix(value, prefix)
	}
	end := 0
	for end < len(value) {
		character := value[end]
		if (character >= '0' && character <= '9') || character == '.' {
			end++
			continue
		}
		break
	}
	candidate := strings.TrimRight(value[:end], ".")
	if isMinecraftReleaseVersion(candidate) {
		return version.Version(candidate)
	}
	return version.Unknown
}

// productCandidate reports whether a root artifact can carry an executable
// server layout. Directory layouts are only considered when they expose the
// manifest every recognized server product ships.
func productCandidate(s *scan, primary *artifact) bool {
	if primary == nil {
		return false
	}
	if !primary.IsDirectory() {
		return strings.HasSuffix(strings.ToLower(primary.Path()), ".jar")
	}
	manifest, ok := s.File(
		filepath.Join(primary.Path(), filepath.FromSlash(jarManifestPath)),
	)
	return ok && !manifest.IsDirectory()
}

// probe reads content from one candidate artifact. It records the first read
// error so a recognizer can run every gate without checking each read; the
// driver reports the error as one finding and drops the partial result.
type probe struct {
	s       *scan
	primary *artifact
	err     error
}

func newProbe(s *scan, primary *artifact) *probe {
	return &probe{s: s, primary: primary}
}

func (p *probe) fail(err error) {
	if err != nil && p.err == nil {
		p.err = err
	}
}

func (p *probe) entry(name string) ([]byte, bool) {
	data, ok, err := readProductEntry(p.s, p.primary, name)
	p.fail(err)
	return data, ok
}

func (p *probe) manifest() []map[string]string {
	data, ok := p.entry(jarManifestPath)
	if !ok {
		return nil
	}
	return manifestSections(data)
}

func (p *probe) text(name string) string {
	data, ok := p.entry(name)
	if !ok {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (p *probe) properties(name string) map[string]string {
	data, ok := p.entry(name)
	if !ok {
		return nil
	}
	return parseProperties(data)
}

func (p *probe) lines(name string) []string {
	data, ok := p.entry(name)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func (p *probe) has(name string) bool {
	ok, err := productEntryExists(p.s, p.primary, name)
	p.fail(err)
	return ok
}

// productInspection recognizes zero or more installations in one root
// artifact.
type productInspection func(*probe) []Installation

// discoverProductCandidates runs inspection over every root artifact that
// can carry an executable server layout.
func discoverProductCandidates(
	s *scan,
	inspect productInspection,
) ([]Installation, []Finding) {
	var installations []Installation
	var findings []Finding
	for _, primary := range s.RootFiles() {
		if !productCandidate(s, primary) {
			continue
		}
		probe := newProbe(s, primary)
		detected := inspect(probe)
		if probe.err != nil {
			findings = append(findings, UnreadableFile{
				Path:  primary.Path(),
				Cause: probe.err,
			})
			continue
		}
		installations = append(installations, detected...)
	}
	return installations, findings
}

// readProductEntry reads one entry from a jar artifact or from an unpacked
// directory layout artifact. Directory reads stay root-confined through the
// scan; archives use the scan-owned ReaderAt handle.
func readProductEntry(
	s *scan,
	primary *artifact,
	entryPath string,
) ([]byte, bool, error) {
	if primary == nil {
		return nil, false, nil
	}
	if primary.IsDirectory() {
		nested, ok := s.File(
			filepath.Join(primary.Path(), filepath.FromSlash(entryPath)),
		)
		if !ok || nested.IsDirectory() {
			return nil, false, nil
		}
		data, err := nested.Read()
		if err != nil {
			return nil, false, err
		}
		return data, true, nil
	}

	archive, err := primary.Archive()
	if err != nil || archive == nil {
		return nil, false, err
	}
	return readArchiveEntry(archive, entryPath)
}

// productEntryExists reports whether one entry is present without loading its
// bytes. Large payload jars are never read just to test for a marker.
func productEntryExists(
	s *scan,
	primary *artifact,
	entryPath string,
) (bool, error) {
	if primary == nil {
		return false, nil
	}
	if primary.IsDirectory() {
		nested, ok := s.File(
			filepath.Join(primary.Path(), filepath.FromSlash(entryPath)),
		)
		return ok && !nested.IsDirectory(), nil
	}

	archive, err := primary.Archive()
	if err != nil || archive == nil {
		return false, err
	}
	return archiveContains(archive, entryPath), nil
}

// archiveContains reports whether a ZIP archive has an entry with this exact
// name.
func archiveContains(zipReader *zip.Reader, name string) bool {
	for _, entry := range zipReader.File {
		if entry.Name == name {
			return true
		}
	}
	return false
}

// productEntryPrefixExists reports whether any entry below entryPrefix exists:
// a non-empty package directory inside a directory artifact, or any archive
// entry that starts with the prefix.
func productEntryPrefixExists(
	s *scan,
	primary *artifact,
	entryPrefix string,
) (bool, error) {
	if primary == nil {
		return false, nil
	}
	if primary.IsDirectory() {
		packageDir, ok := s.File(
			filepath.Join(primary.Path(), filepath.FromSlash(entryPrefix)),
		)
		if !ok || !packageDir.IsDirectory() {
			return false, nil
		}
		entries, err := s.ReadDir(packageDir.Path())
		if err != nil {
			return false, err
		}
		return len(entries) > 0, nil
	}

	archive, err := primary.Archive()
	if err != nil {
		return false, err
	}
	if archive == nil {
		return false, nil
	}
	for _, entry := range archive.File {
		if strings.HasPrefix(entry.Name, entryPrefix) {
			return true, nil
		}
	}
	return false, nil
}

// archiveClassPath returns the entries of the first Class-Path attribute in
// a jar manifest.
func archiveClassPath(zipReader *zip.Reader) []string {
	value, ok := readArchiveMainManifestValue(zipReader, "class-path")
	if !ok {
		return nil
	}
	return strings.Fields(value)
}

func readArchiveEntry(zipReader *zip.Reader, name string) ([]byte, bool, error) {
	return fsutil.ReadZipEntry(zipReader, name, fsutil.MaxZipEntryBytes)
}

// readArchiveManifest parses the manifest inside a ZIP archive.
func readArchiveManifest(zipReader *zip.Reader) ([]map[string]string, bool) {
	data, ok, err := readArchiveEntry(zipReader, jarManifestPath)
	if err != nil || !ok {
		return nil, false
	}
	return manifestSections(data), true
}

// readArchiveManifestValue returns one attribute of the archive manifest.
func readArchiveManifestValue(zipReader *zip.Reader, key string) (string, bool) {
	manifest, ok := readArchiveManifest(zipReader)
	if !ok {
		return "", false
	}
	value := manifestValue(manifest, key)
	return value, value != ""
}
