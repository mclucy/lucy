package operation

import (
	"github.com/mclucy/lucy/document"
)

// JavaChangeResult reports the declared Java requirements after a change.
type JavaChangeResult struct {
	Java              document.JavaSelection `json:"java"`
	PublishedManifest bool                   `json:"published_manifest"`
}

// SetJava changes only the manifest. Installation reconciles the lock.
func (s *Service) SetJava(root string, selectPolicy func(document.JavaSelection) document.JavaSelection) (*JavaChangeResult, error) {
	var result *JavaChangeResult
	err := s.withWorkspace(root, func(w *workspaceSession) error {
		manifest, err := w.manifestRequired()
		if err != nil {
			return err
		}
		before := manifest.Server.Java
		after := selectPolicy(before)
		result = &JavaChangeResult{Java: after}
		if after == before {
			return nil
		}
		manifest.Server.Java = after
		if err := document.ManifestFile(w.Root).Write(manifest); err != nil {
			return err
		}
		result.Java = manifest.Server.Java
		result.PublishedManifest = true
		s.logger.Info(
			"java override changed",
			"version", after.Major(),
			"distribution", after.Distribution().String(),
		)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
