package app

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/internal/appdata"
)

// Paths names the machine roots one App owns. An empty field selects the
// platform default; a set field is used as given, so a consumer that names all
// three shares nothing with the platform's per-user directories.
type Paths struct {
	// Data holds the artifact store, server registry, and managed Java
	// runtimes.
	Data string
	// Config holds the global configuration file.
	Config string
	// Cache holds the network cache.
	Cache string
}

// Resolve fills empty fields with platform defaults. A missing data directory
// is an error because the machine services cannot work without it; a missing
// configuration directory leaves Config empty and its cause available through
// GlobalSettingsPath. The network cache falls back to a temporary directory.
func (p Paths) Resolve() (Paths, error) {
	if p.Data == "" {
		data, err := appdata.Root()
		if err != nil {
			return p, err
		}
		p.Data = data
	}
	if p.Config == "" {
		if directory, err := os.UserConfigDir(); err == nil {
			p.Config = filepath.Join(directory, "lucy")
		}
	}
	if p.Cache == "" {
		p.Cache = cache.DefaultRoot()
	}
	return p, nil
}

// GlobalSettingsPath reports the global configuration file. It fails when the
// configuration directory could not be resolved, so a caller can still run
// workspace-scoped commands.
func (p Paths) GlobalSettingsPath() (string, error) {
	if p.Config == "" {
		return "", errors.New("global configuration directory is unavailable")
	}
	return filepath.Join(p.Config, "config.yaml"), nil
}
