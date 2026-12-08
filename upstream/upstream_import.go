package upstream

import (
	"github.com/mclucy/lucy/catalog"
)

// ImportPack is a downloadable server pack resolved from a registry project.
type ImportPack struct {
	Provider catalog.Provider
	Project  string
	Name     string
	Version  string
	Filename string
	URL      string
	Hashes   map[string]string
}
