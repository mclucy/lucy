package operation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/javaproperties"
)

type projectReview struct {
	warnings  []string
	sensitive []string
	buf       []byte
}

// Read only selected entries. The working file may differ from the accepted
// revision or replacement, even when all three have the same name.
func reviewExport(ctx context.Context, plan *ExportPlan) error {
	files, err := os.OpenRoot(plan.root)
	if err != nil {
		return err
	}
	defer files.Close()

	var review projectReview
	for i := range plan.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := &plan.entries[i]
		name := entry.path
		if plan.Format == "lucy" {
			if prefix, rel, ok := strings.Cut(name, "/"); ok && (prefix == "files" || prefix == "data") {
				name = rel
			}
		}
		if !review.selectFile(name) {
			continue
		}
		if entry.source == "" {
			review.inspect(name, entry.data)
			continue
		}
		if !review.withinLimit(name, entry.size()) {
			continue
		}
		review.buf, err = readReviewedEntry(files, *entry, review.buf)
		if err != nil {
			return fmt.Errorf("review %q: %w", name, err)
		}
		if entry.hash == "" {
			entry.hash = reviewDigest(review.buf)
		}
		review.inspect(name, review.buf)
	}
	slices.Sort(review.sensitive)
	slices.Sort(review.warnings)
	plan.Sensitive = append(plan.Sensitive, review.sensitive...)
	plan.Warnings = append(plan.Warnings, review.warnings...)
	return ctx.Err()
}

func reviewDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// The writer checks small files before it emits any bytes to a potentially
// remote destination. A digest mismatch after streaming would be too late.
func readReviewedEntry(root *os.Root, entry exportEntry, buf []byte) ([]byte, error) {
	file, err := openExportEntry(root, entry)
	if err != nil {
		return nil, err
	}
	size := entry.size()
	if int64(cap(buf)) < size {
		buf = make([]byte, size)
	}
	buf = buf[:size]
	_, readErr := io.ReadFull(file, buf)
	checkErr := entry.checkFile(file.Stat())
	if err := errors.Join(readErr, checkErr, file.Close()); err != nil {
		return nil, err
	}
	if entry.hash != "" && reviewDigest(buf) != entry.hash {
		return nil, fmt.Errorf("%q changed since selection", entry.path)
	}
	return buf, nil
}

// A restore reports sensitive content for review instead of discarding it.
func reviewProject(ctx context.Context, root string, paths []string) ([]string, error) {
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer files.Close()

	var review projectReview
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !review.selectFile(name) {
			continue
		}
		rel := filepath.FromSlash(name)
		info, err := files.Lstat(rel)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("review %q: expected a regular file", name)
		}
		if !review.withinLimit(name, info.Size()) {
			continue
		}
		entry := exportEntry{path: name, source: filepath.Join(root, rel), info: info}
		review.buf, err = readReviewedEntry(files, entry, review.buf)
		if err != nil {
			return nil, fmt.Errorf("review %q: %w", name, err)
		}
		review.inspect(name, review.buf)
	}
	return review.findings(), ctx.Err()
}

func reviewProjectDocuments(manifest, lock []byte) []string {
	var review projectReview
	review.inspect(document.ManifestFilename, manifest)
	review.inspect(document.LockFilename, lock)
	return review.findings()
}

func (r *projectReview) findings() []string {
	all := append(r.sensitive, r.warnings...)
	slices.Sort(all)
	return all
}

// Skip binary runtime, region and player data without opening them. Check
// unfamiliar extensions too: plugins need not use a conventional config name.
func (r *projectReview) selectFile(name string) bool {
	base := strings.ToLower(path.Base(name))
	switch base {
	case "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "forwarding.secret":
		r.sensitive = append(r.sensitive, name+": remove the private key or shared secret before sharing")
		return false
	}
	switch path.Ext(base) {
	case ".p12", ".pfx", ".jks", ".key", ".keystore":
		r.sensitive = append(r.sensitive, name+": exclude the private key or keystore before sharing")
		return false
	case ".jar", ".zip", ".gz", ".zst", ".mca", ".mcr", ".mcc", ".dat", ".dat_old", ".nbt",
		".png", ".jpg", ".ogg", ".db", ".sqlite", ".sqlite3":
		return false
	}
	return true
}

func (r *projectReview) withinLimit(name string, size int64) bool {
	limit := int64(importMetadataMaxBytes)
	if name == document.ManifestFilename || name == document.LockFilename {
		limit = projectMaxMetadataBytes
	}
	if size <= limit {
		return true
	}
	message := name + ": too large to check for credentials; exclude or replace before sharing"
	base := strings.ToLower(path.Base(name))
	if strings.HasPrefix(base, ".env.") {
		base = ".env"
	}
	switch path.Ext(base) {
	case ".properties", ".yaml", ".yml", ".toml", ".json", ".json5", ".jsonc", ".conf",
		".cfg", ".ini", ".env", ".pem", ".xml":
		r.sensitive = append(r.sensitive, message)
	default:
		r.warnings = append(r.warnings, message)
	}
	return false
}

// Match key suffixes so both database_password and botToken are covered.
// Never interpolate the match, the untrusted key or a parser error into a finding.
const credentialKey = `(?i)(?:password|passwd|passphrase|pwd|token|secret|authorization|` +
	`(?:api|access|private|secret)[._-]?key|webhook(?:[._-]?url)?)`

var (
	credentialProperty = regexp.MustCompile(credentialKey + `$`)
	credentialSetting  = regexp.MustCompile(credentialKey + `["']?[ \t]*(?:` +
		`[:=][ \t]*(?:[\r\n \t]*"[^"\r\n]|[\r\n \t]*'[^'\r\n]|[^\s"',}\]])|>\s*[^<\s])`)
	credentialURL = regexp.MustCompile(`(?i)(?::(?:\\?/){2}[^/?#\s@"']+@|` +
		`[?&#;](?:auth|token|access[_-]?token|api[_-]?key|key|sig|signature|x-amz-signature|x-goog-signature)=[^\s&"']|` +
		`discord(?:app)?\.com/api/(?:v\d+/)?webhooks/\d+/|hooks\.slack\.com/services/)`)
	credentialToken = regexp.MustCompile(`(?i)\b(?:bearer\s+\S+|gh[pousr]_[a-z0-9]{20,}|` +
		`github_pat_[a-z0-9_]{20,}|sk-[a-z0-9_-]{16,}|xox[baprs]-[a-z0-9-]{10,})`)
)

func (r *projectReview) inspect(name string, data []byte) {
	base := strings.ToLower(path.Base(name))
	var properties map[string]string
	if path.Ext(base) == ".properties" || base == "eula.txt" {
		var err error
		properties, err = javaproperties.Parse(string(data))
		if err != nil {
			r.warnings = append(r.warnings, name+": unreadable properties; review the file manually")
		}
	}
	if reason := credentialReason(data, properties); reason != "" {
		r.sensitive = append(r.sensitive, name+": "+reason+"; remove or replace before sharing")
	}
	switch base {
	case "server.properties":
		if strings.EqualFold(strings.TrimSpace(properties["online-mode"]), "false") {
			r.warnings = append(r.warnings, name+": online-mode=false; players are not authenticated with Mojang")
		}
		if strings.EqualFold(strings.TrimSpace(properties["enable-rcon"]), "true") {
			r.warnings = append(r.warnings, name+": enable-rcon=true; remote console access is enabled")
		}
	case "eula.txt":
		if strings.EqualFold(strings.TrimSpace(properties["eula"]), "true") {
			r.warnings = append(r.warnings, name+": eula=true; the Minecraft EULA was accepted in the source")
		}
	case "ops.json":
		var ops []struct{}
		if err := json.Unmarshal(data, &ops); err != nil {
			r.warnings = append(r.warnings, name+": unreadable operator list")
		} else if len(ops) != 0 {
			r.warnings = append(r.warnings, fmt.Sprintf("%s: %d operator(s) granted", name, len(ops)))
		}
	case "whitelist.json", "banned-players.json", "banned-ips.json", "usercache.json":
		if !bytes.Equal(bytes.TrimSpace(data), []byte("[]")) {
			r.warnings = append(r.warnings, name+": review player information before sharing")
		}
	case "permissions.yml", "permissions.yaml":
		if len(bytes.TrimSpace(data)) != 0 {
			r.warnings = append(r.warnings, name+": review permission grants before sharing")
		}
	}
}

func credentialReason(data []byte, properties map[string]string) string {
	if properties["rcon.password"] != "" {
		return "rcon.password contains a password"
	}
	if bytes.Contains(data, []byte("PRIVATE KEY-----")) {
		return "possible private key"
	}
	if credentialURL.Match(data) {
		return "possible authenticated URL"
	}
	if credentialSetting.Match(data) || credentialToken.Match(data) {
		return "possible password, token or other credential"
	}
	// Java properties can escape key characters and continue a value across lines.
	for key, value := range properties {
		if value != "" && (credentialProperty.MatchString(key) || credentialURL.MatchString(value) ||
			credentialToken.MatchString(value)) {
			return "possible credential in properties"
		}
	}
	return ""
}
