package operation

import (
	"context"

	"github.com/mclucy/lucy/install"
)

// Sync converges the workspace to its manifest and lock. A missing manifest or
// lock is allowed only when the other document can drive the operation.
func (s *Service) Sync(ctx context.Context, root string, mode install.Converge) (*install.Result, error) {
	err := s.withWorkspace(root, func(w *workspaceSession) error {
		d, old, err := w.documents()
		if err != nil {
			return err
		}
		mode.Basis.Manifest = d
		mode.Basis.Previous = old
		if err := pinWorkspaceDocuments(&mode.Basis, d, old); err != nil {
			return err
		}
		return w.release()
	})
	if err != nil {
		return nil, err
	}
	return s.install.Sync(ctx, root, mode)
}
