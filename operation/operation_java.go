package operation

import (
	"errors"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/filetrack"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

// JavaChangeResult reports the declared Java requirements after a change.
type JavaChangeResult struct {
	Java              document.JavaSelection `json:"java"`
	PublishedManifest bool                   `json:"published_manifest"`
}

// SetJava changes only the manifest. Installation reconciles the lock.
func (s *Service) SetJava(root string, selectPolicy func(document.JavaSelection) document.JavaSelection) (result *JavaChangeResult, resultErr error) {
	writer, err := workspacewrite.Lock(root, s.logger)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, writer.Close()) }()
	if err := filetrack.RecoverLocked(root, s.logger); err != nil {
		return nil, err
	}
	d, err := document.ManifestFile(root).Read()
	if err != nil {
		return nil, err
	}
	before := d.Server.Java
	d.Server.Java = selectPolicy(before)
	result = &JavaChangeResult{Java: d.Server.Java}
	if d.Server.Java == before {
		return result, nil
	}
	if err := document.ManifestFile(root).Write(d); err != nil {
		return nil, err
	}
	result.PublishedManifest = true
	s.logger.Info(
		"java override changed",
		"version", d.Server.Java.Major(),
		"distribution", d.Server.Java.Distribution().String(),
	)
	result.Java = d.Server.Java
	return result, nil
}
