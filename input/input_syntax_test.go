package input

import (
	"testing"

	"github.com/mclucy/lucy/catalog"
)

func TestParseKeepsWrittenProject(t *testing.T) {
	for _, written := range []string{
		"example_mod", "example-mod", "Example Mod", "AANobbMI", "AbCd1234", "Example-Mod",
	} {
		ref, err := Parse("modrinth:" + written + "@1.0")
		if err != nil {
			t.Fatal(err)
		}
		if ref.Provider != catalog.ProviderModrinth || ref.Name.String() != written {
			t.Errorf("Parse(%q) changed the project to %s", written, ref.Ref)
		}
	}
}
