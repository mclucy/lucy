package app

import (
	"net/http"

	"github.com/mclucy/lucy/linkmode"
	"github.com/mclucy/lucy/log"
)

// Options supplies the machine-scoped decisions one App applies to every
// workspace. The command boundary resolves configuration and passes the
// effective values so the App itself reads no user settings.
type Options struct {
	// Paths names the machine roots. Empty fields select platform defaults.
	Paths Paths
	// Logger records diagnostics. A nil logger records nothing.
	Logger *log.Logger
	// HTTPClient carries every network request. A nil client creates one that
	// the App owns and closes.
	HTTPClient *http.Client
	// LinkMode selects how stored artifacts reach a workspace. The zero value
	// selects clone.
	LinkMode linkmode.Mode
	// GitHubProxy prefixes GitHub release downloads. An empty value downloads
	// directly.
	GitHubProxy string
	// CurseForgeKey authenticates CurseForge requests. An empty value leaves
	// the provider without a key.
	CurseForgeKey string
}
