package fileschema

import (
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/mclucy/lucy/internal/fn"
)

type FileMcdrPluginIdentifier struct {
	ID               string                   `json:"id"`
	Version          string                   `json:"version"`
	Name             string                   `json:"name"`
	Description      FileMcdrDescription      `json:"description"`
	Author           fn.SingleOrSlice[string] `json:"author"`
	Link             string                   `json:"link"`
	Dependencies     map[string]string        `json:"dependencies"`
	Requirements     []string                 `json:"requirements"`
	RequirementsFile jsontext.Value           `json:"requirements_file"`
	Resources        []string                 `json:"-"`
}

// FileMcdrDescription is the plugin description. MCDR accepts one string or a
// map from language to text.
type FileMcdrDescription struct {
	EnUs string
	ZhCn string
}

func (d *FileMcdrDescription) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		d.EnUs = text
		return nil
	}
	var localized map[string]string
	if err := json.Unmarshal(data, &localized); err != nil {
		// The loader ignores a description it cannot read.
		return nil
	}
	d.EnUs = localized["en_us"]
	d.ZhCn = localized["zh_cn"]
	return nil
}
