//go:build schemagen

package main

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/invopop/jsonschema"
	"github.com/mclucy/lucy/cmd"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/mclucy/lucy/internal/cli/info"
	"github.com/mclucy/lucy/internal/union"
)

func main() {
	dir := flag.String("dir", "../internal/cli/schema", "directory for the generated contracts")
	check := flag.Bool("check", false, "report differences without writing files")
	flag.Parse()
	if err := generate(*dir, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(dir string, check bool) error {
	runner := cmd.NewRunner(nil, cmd.RunnerOptions{})
	defer runner.Close()
	types := runner.SchemaResultTypes()
	if !check {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tables := append(cli.SchemaUnions(), info.ResultUnions()...)
	names := make(map[string]struct{}, len(types))
	for _, path := range slices.Sorted(maps.Keys(types)) {
		name := cli.SchemaFilename(path)
		if _, exists := names[name]; exists {
			return fmt.Errorf("schema filename collision: %s", name)
		}
		names[name] = struct{}{}
		schema := reflectContract(types[path], tables)
		schema.Title = "lucy " + path + " JSON result"
		if path == "_error" {
			schema.Title = "Lucy JSON failure"
		}
		data, err := json.Marshal(schema, json.Deterministic(true), jsontext.Multiline(true), jsontext.WithIndent("  "))
		if err != nil {
			return fmt.Errorf("encode %s schema: %w", path, err)
		}
		if err := update(filepath.Join(dir, name), append(data, '\n'), check); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		if _, exists := names[entry.Name()]; exists {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if check {
			return fmt.Errorf("obsolete schema %s; run task schema:gen", path)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}

func update(path string, data []byte, check bool) error {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if bytes.Equal(old, data) {
		return nil
	}
	if check {
		return fmt.Errorf("schema drift in %s; run task schema:gen", path)
	}
	return os.WriteFile(path, data, 0o644)
}

func reflectContract(types []reflect.Type, tables []union.Definition) *jsonschema.Schema {
	definitions := make(jsonschema.Definitions)
	byType := make(map[reflect.Type]union.Definition, len(tables))
	for _, table := range tables {
		byType[table.Type()] = table
	}
	reflector := &jsonschema.Reflector{
		Anonymous:        true,
		ExpandedStruct:   true,
		AdditionalFields: jsonOutputFields,
		Namer:            typeName,
	}
	reflector.Mapper = func(typ reflect.Type) *jsonschema.Schema {
		if typ == reflect.TypeFor[jsontext.Value]() {
			return &jsonschema.Schema{Ref: jsonschema.Version}
		}
		switch typ {
		case reflect.TypeFor[install.Warnings]():
			return &jsonschema.Schema{Type: "array", Items: &jsonschema.Schema{Type: "string"}}
		case reflect.TypeFor[document.JavaSelection]():
			typ = reflect.TypeFor[document.JavaPolicy]()
		case reflect.TypeFor[document.Binding]():
			typ = reflect.TypeFor[document.PackageBinding]()
		}
		table, ok := byType[typ]
		if !ok {
			return nil
		}
		name := typeName(typ)
		if _, seen := definitions[name]; !seen {
			variants := &jsonschema.Schema{}
			definitions[name] = variants
			for kind, variant := range table.Variants() {
				if variant.Kind() == reflect.Pointer {
					variant = variant.Elem()
				}
				schema := reflector.ReflectFromType(variant)
				maps.Copy(definitions, schema.Definitions)
				schema.Definitions, schema.Version = nil, ""
				pinInstallResultSchema(schema, variant)
				if schema.Properties == nil {
					schema.Properties = jsonschema.NewProperties()
				}
				schema.Properties.Set(union.Discriminator, &jsonschema.Schema{Const: kind})
				schema.Required = append(schema.Required, union.Discriminator)
				variants.OneOf = append(variants.OneOf, schema)
			}
			if table.Nullable() {
				variants.OneOf = append(variants.OneOf, &jsonschema.Schema{Type: "null"})
			}
		}
		return &jsonschema.Schema{Ref: "#/$defs/" + name}
	}
	var choices []*jsonschema.Schema
	for _, typ := range types {
		s := reflector.ReflectFromType(typ)
		maps.Copy(definitions, s.Definitions)
		s.Definitions, s.Version = nil, ""
		pinInstallResultSchema(s, typ)
		choices = append(choices, s)
	}
	if definition, ok := definitions[typeName(reflect.TypeFor[install.Result]())]; ok {
		pinInstallResultSchema(definition, reflect.TypeFor[install.Result]())
	}
	if definition, ok := definitions[typeName(reflect.TypeFor[cli.Failure]())]; ok {
		pinFailureSchema(definition)
	}
	pinDependencyPlacements(definitions)
	root := choices[0]
	if len(choices) > 1 {
		root = &jsonschema.Schema{AnyOf: choices}
	}
	root.Version, root.Definitions = jsonschema.Version, definitions
	return root
}

func typeName(t reflect.Type) string {
	if t.Name() == "" {
		return ""
	}
	return strings.ReplaceAll(t.PkgPath(), "/", ".") + "." + t.Name()
}

// pinInstallResultSchema fixes the shared installation result to the wire
// version it emits. The version field distinguishes schema revisions, so a
// contract that accepts every integer cannot validate compatibility.
func pinInstallResultSchema(schema *jsonschema.Schema, typ reflect.Type) {
	if !carriesInstallResult(typ) || schema.Properties == nil {
		return
	}
	property, ok := schema.Properties.Get("schema")
	if !ok {
		return
	}
	property.Const = install.ResultSchema
}

// pinFailureSchema fixes every failure variant to the wire version it emits.
// The version field distinguishes schema revisions, so a contract that accepts
// every integer cannot validate compatibility.
func pinFailureSchema(schema *jsonschema.Schema) {
	for _, variant := range schema.OneOf {
		if variant.Properties == nil {
			continue
		}
		if property, ok := variant.Properties.Get("schema"); ok {
			property.Const = cli.ErrorSchema
		}
	}
}

// pinDependencyPlacements narrows the archive entry's dependency lists to the
// kinds each one carries. The union also names bundled, server, conflict, and
// incompatible edges, which only the full dependencies list can hold.
func pinDependencyPlacements(definitions jsonschema.Definitions) {
	var dependency *jsonschema.Schema
	for name, definition := range definitions {
		if strings.HasSuffix(name, ".infoDependency") {
			dependency = definition
			break
		}
	}
	if dependency == nil {
		return
	}
	replacements := map[string]*jsonschema.Schema{
		"needs":    dependencyPlacement(dependency, "required"),
		"optional": dependencyPlacement(dependency, "optional"),
	}
	for _, definition := range definitions {
		narrowDependencyLists(definition, replacements)
	}
}

// dependencyPlacement selects the union variants of one placement kind.
func dependencyPlacement(
	dependency *jsonschema.Schema,
	kind string,
) *jsonschema.Schema {
	placement := &jsonschema.Schema{}
	for _, variant := range dependency.OneOf {
		if variantKind(variant) == kind {
			placement.OneOf = append(placement.OneOf, variant)
		}
	}
	return placement
}

// variantKind reads the discriminator a union variant pins.
func variantKind(variant *jsonschema.Schema) string {
	if variant.Properties == nil {
		return ""
	}
	property, ok := variant.Properties.Get(union.Discriminator)
	if !ok {
		return ""
	}
	kind, _ := property.Const.(string)
	return kind
}

// narrowDependencyLists replaces the item schema of every placement list that
// accepts the full dependency union.
func narrowDependencyLists(
	schema *jsonschema.Schema,
	replacements map[string]*jsonschema.Schema,
) {
	if schema == nil {
		return
	}
	if schema.Properties != nil {
		for name, property := range schema.Properties.FromOldest() {
			if replacement, isList := replacements[name]; isList &&
				property.Type == "array" &&
				property.Items != nil &&
				strings.HasSuffix(property.Items.Ref, ".infoDependency") {
				property.Items = replacement
				continue
			}
			narrowDependencyLists(property, replacements)
		}
	}
	for _, variant := range schema.OneOf {
		narrowDependencyLists(variant, replacements)
	}
	for _, variant := range schema.AnyOf {
		narrowDependencyLists(variant, replacements)
	}
	narrowDependencyLists(schema.Items, replacements)
	narrowDependencyLists(schema.AdditionalProperties, replacements)
}

// carriesInstallResult reports whether typ's JSON object includes the shared
// installation result, directly or through one of its embedded structs.
func carriesInstallResult(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflect.TypeFor[install.Result]() {
		return true
	}
	if t.Kind() != reflect.Struct {
		return false
	}
	for i := range t.NumField() {
		field := t.Field(i)
		if field.Anonymous && carriesInstallResult(field.Type) {
			return true
		}
	}
	return false
}

func jsonOutputFields(t reflect.Type) []reflect.StructField {
	var fields []reflect.StructField
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		tags := strings.Split(field.Tag.Get("json"), ",")
		if tags[0] == "-" || field.Anonymous && tags[0] == "" {
			continue
		}
		omitEmpty := slices.Contains(tags[1:], "omitempty")
		omitZero := slices.Contains(tags[1:], "omitzero")
		keyword := ""
		switch field.Type.Kind() {
		case reflect.Pointer:
			if !omitEmpty && !omitZero {
				keyword = "nullable"
			}
		case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
			reflect.Float32, reflect.Float64:
			if omitEmpty && !omitZero {
				keyword = "required"
			}
		}
		if keyword == "" {
			continue
		}
		old, exists := field.Tag.Lookup("jsonschema")
		updated := keyword
		if old != "" {
			updated = old + "," + keyword
		}
		tag := string(field.Tag)
		if exists {
			tag = strings.Replace(tag, "jsonschema:"+strconv.Quote(old), "jsonschema:"+strconv.Quote(updated), 1)
		} else {
			tag += " jsonschema:" + strconv.Quote(updated)
		}
		field.Tag = reflect.StructTag(tag)
		fields = append(fields, field)
	}
	return fields
}
