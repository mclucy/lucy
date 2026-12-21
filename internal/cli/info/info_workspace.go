package info

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

// infoReadLock reports the workspace lock when one is readable. A missing or
// invalid lock only removes lock-derived matching; it never fails info.
func infoReadLock(root string) *document.Lock {
	if root == "" {
		return nil
	}
	lock, err := document.LockFile(root).Read()
	if err != nil {
		return nil
	}
	return lock
}

// A lock records where a file belongs. Only matching bytes at that destination
// establish an installation, even when the archive declares several modules.
func infoInstalledAt(
	root string,
	lock *document.Lock,
	project catalog.Project,
) (*infoInstalled, string) {
	if lock == nil {
		return nil, ""
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		return nil, ""
	}
	defer files.Close()

	var installed *infoInstalled
	for i := range lock.Packages {
		pkg := &lock.Packages[i]
		if !infoLockPackageMatches(pkg, project) || !filepath.IsLocal(pkg.Filename) {
			continue
		}
		path, err := lock.PackageDestination(pkg)
		if err != nil {
			continue
		}
		image, err := workspacewrite.ObserveInstallImage(files, path)
		if err != nil || image == nil || !strings.EqualFold(image.SHA256, pkg.Hashes["sha256"]) {
			continue
		}
		if installed != nil {
			return nil, "multiple installed files match " + project.Ref.String() + "; inspect each file with lucy info"
		}
		installed = &infoInstalled{
			Ref:     infoClean(project.Ref.String(), infoTextLine),
			Version: infoVersionText(pkg.Version),
			Path:    infoClean(path, infoTextPath),
		}
	}
	return installed, ""
}

func infoLockPackageMatches(pkg *document.Package, project catalog.Project) bool {
	if pkg.Provider != project.Ref.Provider {
		return false
	}
	// A name can be reassigned to another project.
	if project.ProjectID != "" && pkg.ProjectID != "" {
		return pkg.ProjectID == project.ProjectID
	}
	for ref := range pkg.ProjectReferences(catalog.EcosystemUnspecified) {
		if ref == project.Ref {
			return true
		}
	}
	return false
}
