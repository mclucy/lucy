package modrinth

import (
	"net/url"
	"testing"

	"github.com/mclucy/lucy/catalog"
)

func TestProjectLookupPreservesLiteralName(t *testing.T) {
	for _, name := range []catalog.Name{"example_mod", "example-mod", "AbCd1234", "a%2Fb", "a/b"} {
		want := projectUrlPrefix + url.PathEscape(name.String())
		if got := versionsUrl(name); got != want+"/version" {
			t.Errorf("versionsUrl(%q) = %q, want %q", name, got, want+"/version")
		}
	}
}
