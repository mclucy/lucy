package javainstall

import (
	"archive/tar"
	"archive/zip"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/java"
)

const (
	foojayPackagesURL = "https://api.foojay.io/disco/v3.0/packages"
	foojayIDURL       = "https://api.foojay.io/disco/v3.0/ids/"

	// The metadata only changes with releases, so a short TTL keeps the latest
	// build current without a network read on every plan.
	foojayCacheTTL = 12 * time.Hour
)

type download struct {
	url, filename, checksum, archive, destination string
	size                                          int64
}

type foojayPackages struct {
	Result []foojayPackage `json:"result"`
}

// foojayPackage is one package of the list and of the detailed /ids response.
type foojayPackage struct {
	ID                string `json:"id"`
	ArchiveType       string `json:"archive_type"`
	Distribution      string `json:"distribution"`
	Filename          string `json:"filename"`
	JavaVersion       string `json:"java_version"`
	PackageType       string `json:"package_type"`
	Checksum          string `json:"checksum"`
	ChecksumType      string `json:"checksum_type"`
	ChecksumURI       string `json:"checksum_uri"`
	DirectDownloadURI string `json:"direct_download_uri"`
	Size              int64  `json:"size"`
}

// anyDistributionOrder lists the distributions that a request for any
// distribution tries in turn; foojay has no Temurin build for some old majors
// and platforms, such as Java 8 on Apple silicon.
var anyDistributionOrder = []java.Distribution{
	java.DistributionTemurin,
	java.DistributionZulu,
	java.DistributionCorretto,
	java.DistributionLiberica,
}

func (h *Host) downloadPlan(ctx context.Context, req Request) (*Plan, error) {
	architecture, ok := downloadArchitecture(h.goarch)
	if !ok {
		return nil, nil
	}
	operatingSystem, ok := downloadOperatingSystem(h.goos)
	if !ok {
		return nil, nil
	}
	distributions := []java.Distribution{req.Distribution}
	if req.Distribution == java.DistributionAny {
		distributions = anyDistributionOrder
	}
	return h.downloadPlanFor(ctx, req.Major, distributions, architecture, operatingSystem)
}

// downloadPlanFor finds a verifiable download of the first preferred
// distribution that has one, asking for a JRE before the JDK. Each package type
// is listed once per distribution set; dropping the type filter would reorder
// archive candidates.
func (h *Host) downloadPlanFor(
	ctx context.Context,
	major int,
	distributions []java.Distribution,
	architecture, operatingSystem string,
) (*Plan, error) {
	listings := make(map[string][]foojayPackage, 2)
	for _, distribution := range distributions {
		for _, packageType := range []string{"jre", "jdk"} {
			packages, listed := listings[packageType]
			if !listed {
				var err error
				packages, err = h.fetchDownloadPackages(ctx, major, distributions, architecture, operatingSystem, packageType)
				if err != nil {
					return nil, err
				}
				listings[packageType] = packages
			}
			found := h.pickDownload(ctx, packages, packageType, distribution, major)
			if found == nil {
				continue
			}
			root, err := h.managedRoot()
			if err != nil {
				return nil, fmt.Errorf("find the Java runtime directory: %w", err)
			}
			return &Plan{
				summary: PlanSummary{
					Method:       MethodDownload,
					Package:      found.filename,
					Distribution: distribution,
					Major:        major,
				},
				download:     found,
				downloadRoot: root,
			}, nil
		}
	}
	return nil, nil
}

func (h *Host) pickDownload(
	ctx context.Context,
	packages []foojayPackage,
	packageType string,
	distribution java.Distribution,
	major int,
) *download {
	for _, pkg := range packages {
		if pkg.ID == "" ||
			!strings.EqualFold(pkg.PackageType, packageType) ||
			!strings.EqualFold(pkg.Distribution, string(distribution)) {
			continue
		}
		build, err := h.fetchDownloadBuild(ctx, pkg.ID)
		if err != nil {
			h.logger.Debug("java download package unavailable", "id", pkg.ID, "reason", err)
			continue
		}
		if build.Checksum == "" && build.ChecksumURI != "" {
			build.Checksum, err = h.fetchChecksumFile(ctx, build.ChecksumURI)
			if err != nil {
				h.logger.Debug("java download checksum unavailable", "id", pkg.ID, "reason", err)
				continue
			}
		}
		if found, ok := newDownload(pkg, build, distribution, major); ok {
			return found
		}
	}
	return nil
}

func newDownload(
	pkg foojayPackage,
	build foojayPackage,
	distribution java.Distribution,
	major int,
) (*download, bool) {
	checksumType := strings.ToLower(firstNonEmpty(build.ChecksumType, pkg.ChecksumType))
	checksum := strings.ToLower(firstNonEmpty(build.Checksum, pkg.Checksum))
	address := firstNonEmpty(build.DirectDownloadURI, pkg.DirectDownloadURI)
	filename := firstNonEmpty(build.Filename, pkg.Filename)
	if checksumType != "sha256" || checksum == "" || address == "" || filename == "" {
		return nil, false
	}
	archive := cmp.Or(pkg.ArchiveType, downloadArchiveType(filename))
	if archive != "tar.gz" && archive != "zip" {
		return nil, false
	}
	version := firstNonEmpty(pkg.JavaVersion, build.JavaVersion, strconv.Itoa(major))
	return &download{
		url: address, filename: filename, checksum: checksum, archive: archive,
		size: pkg.Size, destination: downloadDirectoryName(distribution, version),
	}, true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func (h *Host) fetchDownloadPackages(
	ctx context.Context,
	major int,
	distributions []java.Distribution,
	architecture, operatingSystem, packageType string,
) ([]foojayPackage, error) {
	query := url.Values{
		"version":               {strconv.Itoa(major)},
		"architecture":          {architecture},
		"operating_system":      {operatingSystem},
		"lib_c_type":            {downloadLibC(operatingSystem == "linux" && h.usesMusl(), operatingSystem)},
		"archive_type":          {"tar.gz", "zip"},
		"package_type":          {packageType},
		"release_status":        {"ga"},
		"latest":                {"available"},
		"javafx_bundled":        {"false"},
		"directly_downloadable": {"true"},
	}
	for _, distribution := range distributions {
		query.Add("distribution", string(distribution))
	}
	return h.fetchFoojay(ctx, foojayPackagesURL+"?"+query.Encode())
}

func (h *Host) fetchDownloadBuild(ctx context.Context, id string) (foojayPackage, error) {
	builds, err := h.fetchFoojay(ctx, foojayIDURL+url.PathEscape(id))
	if err != nil {
		return foojayPackage{}, err
	}
	if len(builds) == 0 {
		return foojayPackage{}, errors.New("download package has no build")
	}
	return builds[0], nil
}

func (h *Host) fetchFoojay(ctx context.Context, address string) ([]foojayPackage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := h.fetchMetadata(ctx, address, foojayCacheTTL)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", address, err)
	}
	var packages foojayPackages
	if err := json.Unmarshal(data, &packages); err != nil {
		return nil, fmt.Errorf("parse %s: %w", address, err)
	}
	return packages.Result, nil
}

// fetchChecksumFile reads the sha256 digest from a checksum file that a
// vendor publishes next to its archive. The digest then comes from the same
// origin as the archive, so it detects a damaged download but not a replaced
// release.
func (h *Host) fetchChecksumFile(ctx context.Context, address string) (string, error) {
	if !strings.HasPrefix(address, "https://") {
		return "", fmt.Errorf("checksum file %s is not served over HTTPS", address)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data, err := h.fetchMetadata(ctx, address, foojayCacheTTL)
	if err != nil {
		return "", fmt.Errorf("fetch %s: %w", address, err)
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return "", fmt.Errorf("checksum file %s is empty", address)
	}
	if digest, err := hex.DecodeString(fields[0]); err != nil || len(digest) != sha256.Size {
		return "", fmt.Errorf("checksum file %s has no sha256 digest", address)
	}
	return strings.ToLower(fields[0]), nil
}

func downloadArchitecture(goarch string) (string, bool) {
	switch goarch {
	case "amd64":
		return "x64", true
	case "arm64":
		return "aarch64", true
	default:
		return "", false
	}
}

func downloadOperatingSystem(goos string) (string, bool) {
	switch goos {
	case "linux":
		return "linux", true
	case "darwin":
		return "macos", true
	case "windows":
		return "windows", true
	default:
		return "", false
	}
}

func downloadLibC(musl bool, operatingSystem string) string {
	switch operatingSystem {
	case "macos":
		return "libc"
	case "windows":
		return "c_std_lib"
	}
	if musl {
		return "musl"
	}
	return "glibc"
}

func downloadArchiveType(filename string) string {
	lower := strings.ToLower(filename)
	if strings.HasSuffix(lower, ".zip") {
		return "zip"
	}
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
		return "tar.gz"
	}
	return ""
}

func downloadDirectoryName(distribution java.Distribution, version string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_+", r) {
			return r
		}
		return '-'
	}, string(distribution)+"-"+version)
	if name = strings.Trim(name, ".-"); name == "" {
		return "java"
	}
	return name
}

// runDownload downloads, verifies, and extracts under root; an existing
// directory is a finished installation and a lock serializes one root.
func runDownload(ctx context.Context, host *Host, d *download, root string, out io.Writer) error {
	if d == nil || d.url == "" || d.checksum == "" {
		return errors.New("incomplete java download")
	}
	if root == "" {
		return errors.New("java runtime directory is unknown")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create java runtime directory: %w", err)
	}
	lock, err := lockRuntimeDirectory(ctx, root)
	if err != nil {
		return fmt.Errorf("lock java runtime directory: %w", err)
	}
	defer lock.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	target := filepath.Join(root, d.destination)
	if installed, err := downloadTargetExists(target); err != nil {
		return err
	} else if installed {
		downloadProgress(out, "Already installed %s", target)
		return nil
	}
	archive, err := os.CreateTemp(root, ".lucy-java-download-*")
	if err != nil {
		return err
	}
	archivePath := archive.Name()
	defer os.Remove(archivePath)
	downloadProgress(out, "Downloading %s (%s)", d.filename, downloadSize(d.size))
	if err := fetchDownloadArchive(ctx, host, d, archive); err != nil {
		archive.Close()
		return err
	}
	if err := archive.Close(); err != nil {
		return err
	}
	work, err := os.MkdirTemp(root, ".lucy-java-extract-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	downloadProgress(out, "Extracting %s", d.filename)
	if err := extractDownloadArchive(archivePath, d.archive, work); err != nil {
		return fmt.Errorf("extract %s: %w", d.filename, err)
	}
	source := work
	if entries, err := os.ReadDir(work); err == nil && len(entries) == 1 && entries[0].IsDir() {
		source = filepath.Join(work, entries[0].Name())
	}
	if installed, err := downloadTargetExists(target); err != nil {
		return err
	} else if installed {
		downloadProgress(out, "Already installed %s", target)
		return nil
	}
	if err := os.Rename(source, target); err != nil {
		return fmt.Errorf("install java into %s: %w", target, err)
	}
	downloadProgress(out, "Installed %s", target)
	return nil
}

// lockRuntimeDirectory waits for the runtime root lock without outliving ctx.
// A second install sleeps between attempts so cancellation ends the wait.
func lockRuntimeDirectory(ctx context.Context, root string) (*fsutil.FileLock, error) {
	path := filepath.Join(root, ".lock")
	for {
		lock, err := fsutil.TryLockFile(path)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, fsutil.ErrLocked) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// downloadTargetExists rejects a file at path instead of counting it installed.
func downloadTargetExists(path string) (bool, error) {
	info, err := os.Stat(path)
	switch {
	case err == nil && info.IsDir():
		return true, nil
	case err == nil:
		return false, fmt.Errorf("%s exists and is not a directory", path)
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// fetchDownloadArchive verifies the sha256 checksum as the bytes arrive.
func fetchDownloadArchive(ctx context.Context, host *Host, d *download, dst io.Writer) error {
	response, err := host.request(ctx, d.url)
	if err != nil {
		return fmt.Errorf("download %s: %w", d.filename, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: server responded %s", d.filename, response.Status)
	}
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, hash), response.Body); err != nil {
		return fmt.Errorf("download %s: %w", d.filename, err)
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actual, d.checksum) {
		return fmt.Errorf("checksum of %s is %s, want %s", d.filename, actual, d.checksum)
	}
	return nil
}

// extractDownloadArchive unpacks through a root, so no entry can reach outside
// dir, also not through a symbolic link that an earlier entry created.
func extractDownloadArchive(archivePath, archiveType, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	switch archiveType {
	case "tar.gz":
		err = extractDownloadTarGz(archivePath, root)
	case "zip":
		err = extractDownloadZip(archivePath, root)
	default:
		err = fmt.Errorf("unsupported archive type %q", archiveType)
	}
	if err != nil {
		return err
	}
	return verifyDownloadLinks(root)
}

func extractDownloadTarGz(archivePath string, root *os.Root) error {
	archive, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer archive.Close()
	compressed, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	defer compressed.Close()
	reader := tar.NewReader(compressed)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name, err := downloadEntryName(header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeReg:
			err = writeDownloadFile(root, name, reader, header.FileInfo().Mode())
		case tar.TypeSymlink:
			err = writeDownloadSymlink(root, name, header.Linkname)
		case tar.TypeLink:
			err = writeDownloadHardlink(root, name, header.Linkname)
		default:
			err = fmt.Errorf("archive entry %q has unsupported type %d", header.Name, header.Typeflag)
		}
		if err != nil {
			return err
		}
	}
}

func extractDownloadZip(archivePath string, root *os.Root) error {
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer archive.Close()
	for _, entry := range archive.File {
		name, err := downloadEntryName(entry.Name)
		if err != nil {
			return err
		}
		if err := extractDownloadZipEntry(entry, name, root); err != nil {
			return err
		}
	}
	return nil
}

func extractDownloadZipEntry(entry *zip.File, name string, root *os.Root) error {
	mode := entry.Mode()
	if mode&os.ModeSymlink != 0 {
		reader, err := entry.Open()
		if err != nil {
			return err
		}
		target, readErr := io.ReadAll(io.LimitReader(reader, 4096))
		if closeErr := reader.Close(); readErr == nil {
			readErr = closeErr
		}
		if readErr != nil {
			return readErr
		}
		return writeDownloadSymlink(root, name, string(target))
	}
	if entry.FileInfo().IsDir() {
		return root.MkdirAll(name, 0o755)
	}
	if !mode.IsRegular() {
		return fmt.Errorf("archive entry %q has unsupported mode", entry.Name)
	}
	reader, err := entry.Open()
	if err != nil {
		return err
	}
	return errors.Join(writeDownloadFile(root, name, reader, mode), reader.Close())
}

func writeDownloadFile(root *os.Root, name string, reader io.Reader, mode os.FileMode) error {
	permissions := mode.Perm()
	if permissions == 0 {
		permissions = 0o644
	}
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	file, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, permissions)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, reader); err != nil {
		return errors.Join(err, file.Close())
	}
	return file.Close()
}

func writeDownloadHardlink(root *os.Root, name, target string) error {
	target, err := downloadEntryName(target)
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return root.Link(target, name)
}

// writeDownloadSymlink creates a link whose target stays inside the extraction
// directory when read from the link's own path. An absolute target would
// break after the rename. A link can still escape later, through a directory
// link that a later entry creates. verifyDownloadLinks catches that case.
func writeDownloadSymlink(root *os.Root, name, target string) error {
	local := filepath.FromSlash(target)
	if filepath.IsAbs(local) || filepath.VolumeName(local) != "" {
		return fmt.Errorf("archive symlink %q has an absolute target", name)
	}
	if !downloadContained(filepath.Join(filepath.Dir(name), local)) {
		return fmt.Errorf("archive symlink %q points outside the extraction directory", name)
	}
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return root.Symlink(local, name)
}

// verifyDownloadLinks rejects a symbolic link that does not resolve inside the
// root. A link target that does not exist is allowed. The check runs after
// extraction, because an entry can create the directory link that another
// link needs in order to escape.
func verifyDownloadLinks(root *os.Root) error {
	return fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.Type()&fs.ModeSymlink == 0 {
			return err
		}
		if _, err := root.Stat(filepath.FromSlash(name)); err != nil &&
			!errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf(
				"archive symlink %q does not resolve inside the extraction directory: %w",
				name, err,
			)
		}
		return nil
	})
}

// downloadEntryName rejects absolute names and names that leave the root.
func downloadEntryName(name string) (string, error) {
	converted := filepath.FromSlash(name)
	if filepath.IsAbs(converted) || filepath.VolumeName(converted) != "" {
		return "", fmt.Errorf("archive entry %q is absolute", name)
	}
	cleaned := filepath.Clean(converted)
	if !downloadContained(cleaned) {
		return "", fmt.Errorf("archive entry %q escapes the extraction directory", name)
	}
	return cleaned, nil
}

func downloadContained(relative string) bool {
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func downloadProgress(out io.Writer, format string, args ...any) {
	if out == nil {
		return
	}
	_, _ = fmt.Fprintf(out, format+"\n", args...)
}

func downloadSize(size int64) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(size)/(1<<10))
	case size > 0:
		return fmt.Sprintf("%d bytes", size)
	default:
		return "unknown size"
	}
}
