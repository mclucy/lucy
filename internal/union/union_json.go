package union

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"reflect"
)

// Marshalers matches fields of type T, not concrete variants. Pass &value for a
// top-level value of type T to preserve its interface type at the JSON boundary.
func (t *Table[T]) Marshalers() *json.Marshalers {
	return json.MarshalToFunc(func(enc *jsontext.Encoder, value *T) error {
		return t.Marshal(enc, *value)
	})
}

// Unmarshalers matches destinations of type T, including fields and slice elements.
func (t *Table[T]) Unmarshalers() *json.Unmarshalers {
	return json.UnmarshalFromFunc(t.Unmarshal)
}

// Marshal writes one union value. A nil interface is encoded as JSON null.
// Variant objects must not supply a member named kind.
func (t *Table[T]) Marshal(enc *jsontext.Encoder, value T) error {
	typ := reflect.TypeOf(value)
	if typ == nil {
		return enc.WriteToken(jsontext.Null)
	}
	for _, v := range t.variants {
		if v.typ == typ {
			return marshalVariant(enc, v.kind, value)
		}
	}
	return fmt.Errorf("union: unregistered variant type %v", typ)
}

// MarshalVariant writes value as one union member with kind. A variant that
// carries its own encoder passes a shadow type without its methods, so this
// call writes the fields once.
func MarshalVariant(enc *jsontext.Encoder, kind string, value any) error {
	return marshalVariant(enc, kind, value)
}

func marshalVariant(enc *jsontext.Encoder, kind string, value any) error {
	opts := enc.Options()
	raw, err := json.Marshal(value, opts, jsontext.Multiline(false))
	if err != nil {
		return err
	}
	fields := jsontext.NewDecoder(bytes.NewBuffer(raw), opts)
	if fields.PeekKind() != '{' {
		return fmt.Errorf("union: variant %q must encode as an object", kind)
	}
	if _, err := fields.ReadToken(); err != nil {
		return err
	}
	for _, token := range [...]jsontext.Token{
		jsontext.BeginObject,
		jsontext.String(Discriminator),
		jsontext.String(kind),
	} {
		if err := enc.WriteToken(token); err != nil {
			return err
		}
	}
	for fields.PeekKind() != '}' {
		name, err := fields.ReadToken()
		if err != nil {
			return err
		}
		if name.String() == Discriminator {
			return fmt.Errorf("union: variant %q uses reserved member %q", kind, Discriminator)
		}
		if err := enc.WriteToken(name); err != nil {
			return err
		}
		field, err := fields.ReadValue()
		if err != nil {
			return err
		}
		if err := enc.WriteValue(field); err != nil {
			return err
		}
	}
	return enc.WriteToken(jsontext.EndObject)
}

// Unmarshal replaces dst only after decoding a complete variant. JSON null
// clears the interface, and the discriminator may appear in any member position.
func (t *Table[T]) Unmarshal(dec *jsontext.Decoder, dst *T) error {
	raw, err := dec.ReadValue()
	if err != nil {
		return err
	}
	switch raw.Kind() {
	case 'n':
		var zero T
		*dst = zero
		return nil
	case '{':
	case jsontext.KindInvalid, jsontext.KindFalse,
		jsontext.KindTrue, jsontext.KindString, jsontext.KindNumber,
		jsontext.KindBeginArray, jsontext.KindEndArray,
		jsontext.KindEndObject:
		return fmt.Errorf("union: expected an object or null")
	default:
		return fmt.Errorf("union: expected an object or null")
	}
	opts := dec.Options()
	kind, start, end, err := discriminatorSpan(raw, opts)
	if err != nil {
		return err
	}
	for _, v := range t.variants {
		if v.kind == kind {
			// Remove the discriminator before applying the variant's field rules.
			payload := make([]byte, 0, len(raw)-(end-start))
			payload = append(payload, raw[:start]...)
			payload = append(payload, raw[end:]...)
			return decodeVariant(payload, opts, v.typ, dst)
		}
	}
	return fmt.Errorf("union: unknown kind %q", kind)
}

func decodeVariant[T any](payload []byte, opts json.Options, typ reflect.Type, dst *T) error {
	isPointer := typ.Kind() == reflect.Pointer
	if isPointer {
		typ = typ.Elem()
	}
	value := reflect.New(typ)
	if err := json.Unmarshal(payload, value.Interface(), opts); err != nil {
		return err
	}
	if !isPointer {
		value = value.Elem()
	}
	*dst, _ = reflect.TypeAssert[T](value)
	return nil
}

func discriminatorSpan(raw jsontext.Value, opts jsontext.Options) (kind string, start, end int, err error) {
	fields := jsontext.NewDecoder(bytes.NewBuffer(raw), opts)
	if _, err := fields.ReadToken(); err != nil {
		return "", 0, 0, err
	}
	first := int(fields.InputOffset())
	for fields.PeekKind() != '}' {
		before := int(fields.InputOffset())
		name, err := fields.ReadToken()
		if err != nil {
			return "", 0, 0, err
		}
		if name.String() != Discriminator {
			if err := fields.SkipValue(); err != nil {
				return "", 0, 0, err
			}
			continue
		}
		if end != 0 {
			return "", 0, 0, fmt.Errorf("union: duplicate %q discriminator", Discriminator)
		}
		value, err := fields.ReadToken()
		if err != nil {
			return "", 0, 0, err
		}
		if value.Kind() != '"' {
			return "", 0, 0, fmt.Errorf("union: %q discriminator must be a string", Discriminator)
		}
		kind = value.String()
		start, end = before, int(fields.InputOffset())
	}
	if end == 0 {
		return "", 0, 0, fmt.Errorf("union: missing %q discriminator", Discriminator)
	}
	if start == first {
		// The first member has no leading comma. Remove its trailing comma instead.
		tail := bytes.TrimLeft(raw[end:], " \t\r\n")
		if tail[0] == ',' {
			end = len(raw) - len(tail) + 1
		}
	}
	return kind, start, end, nil
}
