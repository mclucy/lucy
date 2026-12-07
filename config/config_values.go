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
	Java       Java       `yaml:"java,omitempty" json:"java" description:"Java runtime selection."`
	GitHub     GitHub     `yaml:"github,omitempty" json:"github" description:"GitHub access."`
	CurseForge CurseForge `yaml:"curseforge,omitempty" json:"curseforge" description:"CurseForge access."`
	Store      Store      `yaml:"store,omitempty" json:"store" description:"Artifact store use."`
}

type Java struct {
	Home *string `yaml:"home,omitempty" json:"home" description:"Java home or executable. An empty value lets Lucy choose a runtime." example:"/path/to/java-home"`
}

type GitHub struct {
	Proxy *string `yaml:"proxy,omitempty" json:"proxy" description:"Prefix proxy for GitHub release downloads. An empty value downloads directly." example:"https://ghfast.top/"`
}

type CurseForge struct {
	APIKey *string `yaml:"api_key,omitempty" json:"api_key" secret:"true" description:"CurseForge API key. An empty value uses the key built into this Lucy build." example:"$2a$10$example"`
}

type Store struct {
	Link *string `yaml:"link,omitempty" json:"link" description:"How installed files share content with the artifact store: clone (copy-on-write; a plain copy where the filesystem cannot clone) or hardlink (installed files share the stored copy and are read-only; a server that must rewrite a runtime file fails). An empty value selects clone. Windows installs plain copies with write bits because it cannot share a stored inode." example:"hardlink"`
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
		text := ""
		if selected := item.get(workspace); selected != nil {
			text = *selected
		} else if selected := item.get(global); selected != nil {
			text = *selected
		}
		item.set(merged, text)
	}
	return merged
}

// copyValues returns an independent copy of one layer.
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
	err = decoder.Decode(&tail)
	switch {
	case errors.Is(err, io.EOF):
		return values, nil
	case err != nil:
		return nil, fmt.Errorf("decode config tail: %w", err)
	default:
		return nil, fmt.Errorf("config must contain one YAML document")
	}
}

func encodeValues(values *Values) ([]byte, error) {
	return document.NewCommenter(document.YAMLOptions{NoComments: true}).Render(values)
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
	return document.NewCommenter(document.YAMLOptions{}).Merge(existing, values)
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
		}
		validated[node] = true
		return nil
	}
	return walk(document.Content[0], "")
}
