package workspaceguard

import (
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/log"
)

// RecoverInstall must run with workspace ownership before reading state for a
// new mutation. Journal detection stays read-only, so a workspace without a
// pending journal needs no runtime check; replay itself performs the mandatory
// inactivity check before any mutation.
func RecoverInstall(root string, logger *log.Logger) error {
	journal, err := workspacewrite.ReadJournal(root)
	if err != nil {
		return err
	}
	if journal == nil {
		return nil
	}
	if err := CheckInactive(root, "recovering an interrupted workspace transaction"); err != nil {
		return err
	}
	return workspacewrite.ReplayJournal(root, journal, logger)
}
