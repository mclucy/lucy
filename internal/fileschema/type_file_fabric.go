package fileschema

import (
	"encoding/json/v2"

	"github.com/mclucy/lucy/internal/fn"
)

type FabricEnvironment string

// FabricAuthor handles both a plain string and a person object {"name": "..."}
// as allowed by the fabric.mod.json spec.
type FabricAuthor string

func (a *FabricAuthor) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*a = FabricAuthor(s)
		return nil
	}
	var obj struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	*a = FabricAuthor(obj.Name)
	return nil
}

// FileFabricModIdentifier represents the structure of fabric.mod.json files found
// in Fabric mods' `.jar` files.
//
// Docs: https://fabricmc.net/wiki/documentation:fabric_mod_json_spec
type FileFabricModIdentifier struct {
	SchemaVersion int            `json:"schemaVersion"`
	ID            string         `json:"id"`
	Version       string         `json:"version"`
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Authors       []FabricAuthor `json:"authors"`

	// Fields officially supported:
	//   - "email"
	//   - "homepage"
	//   - "irc"
	//   - "issues"
	//   - "sources"
	Contact map[string]string `json:"contact"`

	// License uses the SPDX license expression format. Published descriptors
	// also use other shapes, which the loader ignores.
	License FileLicense `json:"license"`

	Environment FabricEnvironment `json:"environment"`
	Provides    []string          `json:"provides"`
	Jars        []struct {
		File string `json:"file"`
	} `json:"jars"`

	// Depends > Recommends > Suggests
	// Breaks > Conflicts
	Depends    map[string]fn.SingleOrSlice[string] `json:"depends"`
	Recommends map[string]fn.SingleOrSlice[string] `json:"recommends"`
	Suggests   map[string]fn.SingleOrSlice[string] `json:"suggests"`
	Breaks     map[string]fn.SingleOrSlice[string] `json:"breaks"`
	Conflicts  map[string]fn.SingleOrSlice[string] `json:"conflicts"`
}
