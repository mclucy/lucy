package union_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mclucy/lucy/internal/union"
)

func TestNewRejectsDuplicateVariants(t *testing.T) {
	for _, tt := range []struct {
		name  string
		entry union.Variant[event]
		want  string
	}{
		{
			name:  "duplicate kind",
			entry: union.Variant[event]{Kind: "message", Zero: (*group)(nil)},
			want:  `duplicate kind "message"`,
		},
		{
			name:  "duplicate type",
			entry: union.Variant[event]{Kind: "alias", Zero: message{}},
			want:  `duplicate variant type`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if got := fmt.Sprint(recover()); !strings.Contains(got, tt.want) {
					t.Errorf("panic = %q, want %q", got, tt.want)
				}
			}()
			union.New(union.Variant[event]{Kind: "message", Zero: message{}}, tt.entry)
		})
	}
}
