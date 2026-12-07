package operation

import (
	"fmt"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

// RenameServer changes only the manifest name of the workspace rooted at root.
// It returns the name the manifest carried before the change. Every other
// declaration, the lockfile, and installed server content stay untouched, so
// no dependency or runtime work follows a rename.
func (s *Service) RenameServer(root string, name string) (string, error) {
	name, err := document.NormalizeName(name)
	if err != nil {
		return "", err
	}
	var previous string
	err = s.withWorkspace(root, func(w *workspaceSession) error {
		manifest, err := w.manifestDocument()
		if err != nil {
			return err
		}
		if manifest == nil {
			return fmt.Errorf("no lucy workspace found in %s", w.Root)
		}
		if err := workspacewrite.SafePath(w.Root, document.ManifestFilename); err != nil {
			return err
		}
		previous = manifest.Name
		if previous == name {
			s.logger.Debug("server name unchanged", "root", w.Root, "name", name)
			return nil
		}
		manifest.Name = name
		if err := document.ManifestFile(w.Root).Write(manifest); err != nil {
			return err
		}
		s.logger.Info("server renamed", "root", w.Root, "previous", previous, "name", name)
		return nil
	})
	if err != nil {
		return "", err
	}
	return previous, nil
}
