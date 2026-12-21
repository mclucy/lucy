package mcdr

import (
	"errors"
	"fmt"

	"github.com/mclucy/lucy/upstream"
)

var (
	ErrorGhApi        = errors.New("error from GitHub API")
	ErrorCatalogueApi = errors.New("error from MCDR plugin catalogue API")
)

// ErrPluginNotFound reports a catalogue id the API does not know.
func ErrPluginNotFound(id string) error {
	return fmt.Errorf("mcdr: %w: %s", upstream.ErrProjectNotFound, id)
}
