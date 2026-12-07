package cli

import "github.com/mclucy/lucy/app"

// AppProvider lazily assembles the machine-scoped services a command uses. A
// command that never calls it pays nothing for composition, so documentation,
// schema, and completion stay service-free.
type AppProvider func() (*app.App, error)
