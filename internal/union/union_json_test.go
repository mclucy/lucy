package union_test

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/mclucy/lucy/internal/union"
)

//sumtype:decl
type event interface{ isEvent() }

type message struct {
	Text string `json:"text"`
}

type group struct {
	Events []event `json:"events"`
}

func (message) isEvent() {}
func (*group) isEvent()  {}

var variants = union.New([]union.Variant[event]{
	{Kind: "message", Zero: message{}},
	{Kind: "group", Zero: (*group)(nil)},
}...)

type wrapped struct{ event event }

func (w wrapped) MarshalJSONTo(enc *jsontext.Encoder) error {
	return variants.Marshal(enc, w.event)
}

func (w *wrapped) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return variants.Unmarshal(dec, &w.event)
}

func TestUnionRoundTrip(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   event
		wire string
	}{
		{name: "value variant", in: message{Text: "ready"}, wire: `{"kind":"message","text":"ready"}`},
		{name: "pointer variant", in: &group{Events: []event{}}, wire: `{"kind":"group","events":[]}`},
		{name: "nil interface", wire: `null`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := json.Marshal(wrapped{event: tt.in})
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != tt.wire {
				t.Fatalf("encoded %s, want %s", raw, tt.wire)
			}
			out := wrapped{event: message{Text: "stale"}}
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(out.event, tt.in) {
				t.Fatalf("decoded %#v, want %#v", out.event, tt.in)
			}
		})
	}
}

func TestUnionBoundaryOptions(t *testing.T) {
	type packet struct {
		Event event   `json:"event"`
		Queue []event `json:"queue"`
	}
	in := packet{
		Event: &group{Events: []event{message{Text: "ready"}}},
		Queue: []event{message{Text: "pending"}, &group{Events: []event{}}, nil},
	}
	raw, err := json.Marshal(in, json.WithMarshalers(variants.Marshalers()))
	if err != nil {
		t.Fatal(err)
	}
	const wire = `{"event":{"kind":"group","events":[{"kind":"message","text":"ready"}]},` +
		`"queue":[{"kind":"message","text":"pending"},{"kind":"group","events":[]},null]}`
	if string(raw) != wire {
		t.Fatalf("encoded %s, want %s", raw, wire)
	}
	var out packet
	if err := json.Unmarshal(raw, &out, json.WithUnmarshalers(variants.Unmarshalers()), json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("decoded %#v, want %#v", out, in)
	}
}

func TestUnionDiscriminatorOrder(t *testing.T) {
	var out event
	const raw = `{"text":"ready", "kind":"message"}`
	if err := json.Unmarshal([]byte(raw), &out, json.WithUnmarshalers(variants.Unmarshalers())); err != nil {
		t.Fatal(err)
	}
	if out != (message{Text: "ready"}) {
		t.Fatalf("decoded %#v, want ready message", out)
	}
}

func TestUnionRejectsInvalidDiscriminator(t *testing.T) {
	for _, tt := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "unknown", raw: `{"kind":"other"}`, want: `unknown kind "other"`},
		{name: "missing", raw: `{"text":"ready"}`, want: `missing "kind"`},
		{name: "not a string", raw: `{"kind":null}`, want: `"kind" discriminator must be a string`},
		{
			name: "duplicate", raw: `{"kind":"message","kind":"group"}`,
			want: `duplicate "kind"`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out event
			err := json.Unmarshal(
				[]byte(tt.raw), &out,
				json.WithUnmarshalers(variants.Unmarshalers()),
				jsontext.AllowDuplicateNames(true),
			)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("decoded with error %v, want %q", err, tt.want)
			}
		})
	}
}

type reserved struct {
	Kind string `json:"kind"`
}

func (reserved) isEvent() {}

func TestUnionRejectsVariantWithReservedMember(t *testing.T) {
	table := union.New(union.Variant[event]{Kind: "reserved", Zero: reserved{}})
	var value event = reserved{Kind: "bogus"}
	_, err := json.Marshal(&value, json.WithMarshalers(table.Marshalers()), jsontext.AllowDuplicateNames(true))
	if err == nil || !strings.Contains(err.Error(), `reserved member "kind"`) {
		t.Fatalf("encoded with error %v, want reserved member error", err)
	}
}
