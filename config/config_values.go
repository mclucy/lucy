package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/mclucy/lucy/document"
	"go.yaml.in/yaml/v4"
)

// Values describes one configuration layer. A nil scalar inherits from the
// previous layer; an explicit empty value selects that setting's automatic
// behavior and masks an inherited value.
type Values struct {
	Java       Java       `yaml:"java,omitempty" json:"java"`
	GitHub     GitHub     `yaml:"github,omitempty" json:"github"`
	CurseForge CurseForge `yaml:"curseforge,omitempty" json:"curseforge"`
	Store      Store      `yaml:"store,omitempty" json:"store"`
}

type Java struct {
	Home *string `yaml:"home,omitempty" json:"home"`
}

type GitHub struct {
	Proxy *string `yaml:"proxy,omitempty" json:"proxy"`
}

type CurseForge struct {
	APIKey *string `yaml:"api_key,omitempty" json:"api_key"`
}

type Store struct {
	Link *string `yaml:"link,omitempty" json:"link"`
}

// setting is one configuration leaf. Every setting exists in both scopes, and
// a workspace value overrides a global one.
type setting struct {
	key      string
	secret   bool
	validate func(string) error
	get      func(*Values) *string
	set      func(*Values, string)
}

var settings = [...]setting{
	{
		key: "java.home",
		get: func(values *Values) *string { return values.Java.Home },
		set: func(values *Values, text string) { values.Java.Home = &text },
	},
	{
		key:      "github.proxy",
		validate: validateProxyURL,
		get:      func(values *Values) *string { return values.GitHub.Proxy },
		set:      func(values *Values, text string) { values.GitHub.Proxy = &text },
	},
	{
		key:    "curseforge.api_key",
		secret: true,
		get:    func(values *Values) *string { return values.CurseForge.APIKey },
		set:    func(values *Values, text string) { values.CurseForge.APIKey = &text },
	},
	{
		key: "store.link",
		get: func(values *Values) *string { return values.Store.Link },
		set: func(values *Values, text string) { values.Store.Link = &text },
	},
}

// Keys returns every key Get accepts: the layer groups and every setting leaf.
func Keys() []string {
	keys := []string{"java", "github", "curseforge", "store"}
	return append(keys, SettingKeys()...)
}

// SettingKeys returns every key Set accepts, in declaration order.
func SettingKeys() []string {
	keys := make([]string, 0, len(settings))
	for _, item := range settings {
		keys = append(keys, item.key)
	}
	return keys
}

func settingFor(key string) (setting, bool) {
	for _, item := range settings {
		if item.key == key {
			return item, true
		}
	}
	return setting{}, false
}

// value returns the effective text of the setting in the given layer view.
func (item setting) value(values *Values) string {
	if selected := item.get(values); selected != nil {
		return *selected
	}
	return ""
}

// overlay applies workspace values over global values. Every leaf in the
// result is set, so a caller can read the effective view without inspecting
// layers.
func overlay(global, workspace *Values) *Values {
	merged := &Values{}
	for _, item := range settings {
		if workspace != nil {
			if selected := item.get(workspace); selected != nil {
				item.set(merged, *selected)
				continue
			}
		}
		item.set(merged, item.value(global))
	}
	return merged
}

// copyValues returns an independent copy of one layer, keeping unset leaves
// unset.
func copyValues(values *Values) *Values {
	copied := &Values{}
	for _, item := range settings {
		if selected := item.get(values); selected != nil {
			item.set(copied, *selected)
		}
	}
	return copied
}

func decodeValues(reader io.Reader) (*Values, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	if err := checkStringScalars(data); err != nil {
		return nil, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	values := &Values{}
	err = decoder.Decode(values)
	if errors.Is(err, io.EOF) {
		return &Values{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	var tail yaml.Node
	switch err = decoder.Decode(&tail); {
	case errors.Is(err, io.EOF):
		return values, nil
	case err != nil:
		return nil, fmt.Errorf("decode config tail: %w", err)
	}
	return nil, fmt.Errorf("config must contain one YAML document")
}

func encodeValues(values *Values) ([]byte, error) {
	return yaml.Dump(values)
}

// mergeConfigBytes writes values into the configuration the file already
// holds. Comments the user wrote survive.
func mergeConfigBytes(existing []byte, values *Values) ([]byte, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return encodeValues(values)
	}
	if _, err := decodeValues(bytes.NewReader(existing)); err != nil {
		return nil, err
	}
	return document.MergeYAML(existing, values)
}

// checkStringScalars rejects non-string scalars for configuration settings,
// which are all strings. A quoted number stays a string. An alias that reaches
// a node already on the walk path is rejected instead of walked forever. A
// node that passed the walk is skipped when another alias reaches it, so a
// shared subtree costs one visit instead of one per reference.
func checkStringScalars(data []byte) error {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil || len(document.Content) == 0 {
		return nil
	}
	onPath := map[*yaml.Node]bool{}
	validated := map[*yaml.Node]bool{}
	var walk func(node *yaml.Node, key string) error
	walk = func(node *yaml.Node, key string) error {
		if node.Kind == yaml.AliasNode {
			node = node.Alias
		}
		if onPath[node] {
			if key == "" {
				return errors.New("config contains a recursive alias")
			}
			return fmt.Errorf("config %s contains a recursive alias", key)
		}
		if validated[node] {
			return nil
		}
		onPath[node] = true
		defer delete(onPath, node)
		switch node.Kind {
		case yaml.SequenceNode:
			for _, item := range node.Content {
				if err := walk(item, key); err != nil {
					return err
				}
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(node.Content); i += 2 {
				name := node.Content[i].Value
				if key != "" {
					name = key + "." + name
				}
				if err := walk(node.Content[i+1], name); err != nil {
					return err
				}
			}
		case yaml.ScalarNode:
			if key != "" && node.Tag != "!!str" && node.Tag != "!!null" {
				return fmt.Errorf("config %s must be a string", key)
			}
		case yaml.DocumentNode, yaml.AliasNode, yaml.StreamNode:
		}
		validated[node] = true
		return nil
	}
	return walk(document.Content[0], "")
}

// RedactedValue replaces a secret setting in configuration output.
const RedactedValue = "********"

// Secret reports whether a setting holds a credential that output must mask.
func Secret(key string) bool {
	item, ok := settingFor(key)
	return ok && item.secret
}

// Redacted returns value with every secret setting masked, so the output is
// safe to share. A caller that needs one secret reads that setting by its exact
// key instead.
func Redacted(value any) any {
	switch value := value.(type) {
	case *Values:
		if value == nil {
			return value
		}
		copied := copyValues(value)
		redactValues(copied)
		return copied
	case CurseForge:
		values := Values{CurseForge: value}
		redactValues(&values)
		return values.CurseForge
	}
	return value
}

// redactValues masks the non-empty secret fields reachable from values in
// place. An empty secret keeps its empty value, which selects the fallback.
func redactValues(values *Values) {
	for _, item := range settings {
		if !item.secret {
			continue
		}
		if selected := item.get(values); selected != nil && *selected != "" {
			item.set(values, RedactedValue)
		}
	}
}
