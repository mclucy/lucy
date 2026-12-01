package mcdr

import (
	"errors"
	"fmt"
)

var (
	ErrorGhApi        = errors.New("error from GitHub API")
	ErrorCatalogueApi = errors.New("error from MCDR plugin catalogue API")
	errPluginNotFound = errors.New("plugin not found")
)

// ErrPluginNotFound reports a catalogue id the API does not know.
func ErrPluginNotFound(id string) error {
	return fmt.Errorf("%w: %s", errPluginNotFound, id)
}
