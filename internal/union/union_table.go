// Package union defines discriminated JSON encodings for sealed interfaces.
package union

import (
	"fmt"
	"iter"
	"reflect"
	"unicode/utf8"
)

// Discriminator is the JSON member reserved by every union.
const Discriminator = "kind"

// Definition exposes a table's variants without a type parameter.
type Definition interface {
	Type() reflect.Type
	Variants() iter.Seq2[string, reflect.Type]
}

// Variant associates a wire kind with a concrete struct or pointer to a struct.
// Zero identifies the type. Its contents are not used, and a typed nil pointer is valid.
type Variant[T any] struct {
	Kind string
	Zero T
}

type variant struct {
	kind string
	typ  reflect.Type
}

// Table is an immutable set of variants for the sealed interface T.
type Table[T any] struct {
	variants []variant
}

// New declares variants in schema enumeration order. Invalid declarations panic.
func New[T any](entries ...Variant[T]) *Table[T] {
	if typ := reflect.TypeFor[T](); typ.Kind() != reflect.Interface || typ.NumMethod() == 0 {
		panic(fmt.Sprintf("union: %v must be a non-empty interface", typ))
	}
	t := &Table[T]{variants: make([]variant, 0, len(entries))}
	for _, entry := range entries {
		if entry.Kind == "" || !utf8.ValidString(entry.Kind) {
			panic(fmt.Sprintf("union: invalid kind %q", entry.Kind))
		}
		typ := reflect.TypeOf(entry.Zero)
		if typ == nil || typ.Kind() != reflect.Struct &&
			(typ.Kind() != reflect.Pointer || typ.Elem().Kind() != reflect.Struct) {
			panic(fmt.Sprintf("union: kind %q must name a struct or a pointer to a struct, got %v", entry.Kind, typ))
		}
		for _, v := range t.variants {
			if v.kind == entry.Kind {
				panic(fmt.Sprintf("union: duplicate kind %q", entry.Kind))
			}
			if v.typ == typ {
				panic(fmt.Sprintf("union: duplicate variant type %v", typ))
			}
		}
		t.variants = append(t.variants, variant{kind: entry.Kind, typ: typ})
	}
	return t
}

// Type returns the sealed interface type associated with this table.
func (t *Table[T]) Type() reflect.Type {
	return reflect.TypeFor[T]()
}

// Variants yields the wire kind and exact Go type in declaration order.
func (t *Table[T]) Variants() iter.Seq2[string, reflect.Type] {
	return func(yield func(string, reflect.Type) bool) {
		for _, v := range t.variants {
			if !yield(v.kind, v.typ) {
				return
			}
		}
	}
}
