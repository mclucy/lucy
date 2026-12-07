package document

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

func checkYAMLFields(node *yaml.Node, fields ...string) error {
	return checkYAMLFieldsPath(
		node,
		fields,
		map[*yaml.Node]bool{},
		map[*yaml.Node]bool{},
	)
}

// checkYAMLFieldsPath checks the keys of one mapping. onPath holds the
// containers the current walk reached, so a merge that reaches one of them
// again is rejected instead of followed forever. done holds the containers
// that already passed the walk, so a merge that reaches one of them again
// skips it instead of validating its subtree once per reference.
func checkYAMLFieldsPath(
	node *yaml.Node,
	fields []string,
	onPath map[*yaml.Node]bool,
	done map[*yaml.Node]bool,
) error {
	if node.Kind != yaml.MappingNode {
		return errors.New("expected a YAML mapping")
	}
	if onPath[node] {
		return errors.New("YAML merge refers to a mapping that contains it")
	}
	if done[node] {
		return nil
	}
	onPath[node] = true
	defer delete(onPath, node)
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Value == "<<" {
			if err := checkMergedYAMLFields(value, fields, onPath, done); err != nil {
				return err
			}
			continue
		}
		if !slices.Contains(fields, key.Value) {
			return fmt.Errorf("unknown YAML field %q", key.Value)
		}
	}
	done[node] = true
	return nil
}

// checkMergedYAMLFields checks the keys a merge key contributes.
func checkMergedYAMLFields(
	node *yaml.Node,
	fields []string,
	onPath map[*yaml.Node]bool,
	done map[*yaml.Node]bool,
) error {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	switch node.Kind {
	case yaml.MappingNode:
		return checkYAMLFieldsPath(node, fields, onPath, done)
	case yaml.SequenceNode:
		if onPath[node] {
			return errors.New("YAML merge refers to a sequence that contains it")
		}
		if done[node] {
			return nil
		}
		onPath[node] = true
		defer delete(onPath, node)
		for _, item := range node.Content {
			if err := checkMergedYAMLFields(item, fields, onPath, done); err != nil {
				return err
			}
		}
		done[node] = true
		return nil
	case yaml.DocumentNode, yaml.ScalarNode, yaml.AliasNode, yaml.StreamNode:
		return errors.New("YAML merge requires a mapping or a sequence of mappings")
	}
	return errors.New("YAML merge requires a mapping or a sequence of mappings")
}

// MergeYAML writes value into existing and preserves existing comments.
func MergeYAML(existing []byte, value any) ([]byte, error) {
	var incoming yaml.Node
	if err := incoming.Encode(value); err != nil {
		return nil, err
	}
	var target yaml.Node
	loader, err := yaml.NewLoader(bytes.NewReader(existing))
	if err != nil {
		return nil, fmt.Errorf("decode existing yaml: %w", err)
	}
	if err := loader.Load(&target); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("decode existing yaml: %w", err)
	}
	root := documentRoot(&target)
	if root == nil {
		header := strings.TrimSpace(string(existing))
		if header == "" {
			return dumpYAMLNode(&incoming)
		}
		// A document that held only comments keeps them as a document header,
		// independent of the entries written below.
		return dumpYAMLNode(&yaml.Node{
			Kind:        yaml.DocumentNode,
			HeadComment: header,
			Content:     []*yaml.Node{&incoming},
		})
	}
	mergeYAMLNode(root, &incoming)
	return dumpYAMLNode(&target)
}

func documentRoot(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return nil
		}
		return node.Content[0]
	}
	if node.Kind == 0 {
		return nil
	}
	return node
}

// mergeYAMLNode rewrites existing from incoming. Existing comments always win;
// incoming comments only fill empty slots or accompany new nodes.
func mergeYAMLNode(existing, incoming *yaml.Node) {
	fillComments(existing, incoming)
	if existing.Kind != incoming.Kind || existing.Tag != incoming.Tag {
		replaceNode(existing, incoming)
		return
	}
	switch existing.Kind {
	case yaml.DocumentNode:
		if len(existing.Content) == 0 || len(incoming.Content) == 0 {
			replaceNode(existing, incoming)
			return
		}
		mergeYAMLNode(existing.Content[0], incoming.Content[0])
	case yaml.MappingNode:
		if len(existing.Content) == 0 {
			// An empty flow mapping such as {} carries no layout to preserve.
			existing.Style = incoming.Style
		}
		mergeMappingNode(existing, incoming)
	case yaml.SequenceNode:
		if len(existing.Content) == 0 {
			existing.Style = incoming.Style
		}
		mergeSequenceNode(existing, incoming)
	case yaml.ScalarNode:
		existing.Value = incoming.Value
		existing.Style = incoming.Style
	case yaml.AliasNode:
		existing.Alias = incoming.Alias
		existing.Value = incoming.Value
	case yaml.StreamNode:
	}
}

// mergeMappingNode keeps the existing entry order and appends new keys.
// Entries absent from incoming are removed.
func mergeMappingNode(existing, incoming *yaml.Node) {
	pending := make(map[string]int, len(incoming.Content)/2)
	for i := 0; i+1 < len(incoming.Content); i += 2 {
		pending[incoming.Content[i].Value] = i
	}
	kept := make([]*yaml.Node, 0, len(existing.Content))
	for i := 0; i+1 < len(existing.Content); i += 2 {
		key := existing.Content[i]
		position, ok := pending[key.Value]
		if !ok {
			continue
		}
		mergeYAMLNode(key, incoming.Content[position])
		mergeYAMLNode(existing.Content[i+1], incoming.Content[position+1])
		kept = append(kept, key, existing.Content[i+1])
		delete(pending, key.Value)
	}
	for i := 0; i+1 < len(incoming.Content); i += 2 {
		if _, ok := pending[incoming.Content[i].Value]; !ok {
			continue
		}
		kept = append(kept, cloneYAMLNode(incoming.Content[i]), cloneYAMLNode(incoming.Content[i+1]))
	}
	existing.Content = kept
}

// mergeSequenceNode merges entries by a stable path key when both sequences
// have one, and by position otherwise. Declarations such as tracked files
// keep their comments when an entry is inserted or removed.
func mergeSequenceNode(existing, incoming *yaml.Node) {
	if mergeSequenceByPath(existing, incoming) {
		return
	}
	count := min(len(existing.Content), len(incoming.Content))
	for i := range count {
		mergeYAMLNode(existing.Content[i], incoming.Content[i])
	}
	if len(incoming.Content) > len(existing.Content) {
		for _, node := range incoming.Content[count:] {
			existing.Content = append(existing.Content, cloneYAMLNode(node))
		}
		return
	}
	existing.Content = existing.Content[:count]
}

// mergeSequenceByPath reports whether it merged the sequences. It requires
// every entry on both sides to be a mapping with a unique, non-empty string
// path, which is the identity tracked files and lock entries declare.
func mergeSequenceByPath(existing, incoming *yaml.Node) bool {
	if _, ok := sequencePathIndex(existing); !ok {
		return false
	}
	incomingIndex, ok := sequencePathIndex(incoming)
	if !ok {
		return false
	}
	kept := make([]*yaml.Node, 0, len(existing.Content))
	for _, entry := range existing.Content {
		path, _ := sequenceEntryPath(entry)
		position, ok := incomingIndex[path]
		if !ok {
			continue
		}
		mergeYAMLNode(entry, incoming.Content[position])
		kept = append(kept, entry)
		delete(incomingIndex, path)
	}
	for _, entry := range incoming.Content {
		path, _ := sequenceEntryPath(entry)
		if _, ok := incomingIndex[path]; ok {
			kept = append(kept, cloneYAMLNode(entry))
		}
	}
	existing.Content = kept
	return true
}

func sequencePathIndex(node *yaml.Node) (map[string]int, bool) {
	if node.Kind != yaml.SequenceNode {
		return nil, false
	}
	index := make(map[string]int, len(node.Content))
	for i, entry := range node.Content {
		path, ok := sequenceEntryPath(entry)
		if !ok {
			return nil, false
		}
		if _, exists := index[path]; exists {
			return nil, false
		}
		index[path] = i
	}
	return index, true
}

func sequenceEntryPath(entry *yaml.Node) (string, bool) {
	if entry.Kind != yaml.MappingNode {
		return "", false
	}
	for i := 0; i+1 < len(entry.Content); i += 2 {
		key, value := entry.Content[i], entry.Content[i+1]
		if key.Value != "path" {
			continue
		}
		if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || value.Value == "" {
			return "", false
		}
		return value.Value, true
	}
	return "", false
}

func fillComments(existing, incoming *yaml.Node) {
	if existing.HeadComment == "" {
		existing.HeadComment = incoming.HeadComment
	}
	if existing.LineComment == "" {
		existing.LineComment = incoming.LineComment
	}
	if existing.FootComment == "" {
		existing.FootComment = incoming.FootComment
	}
}

// replaceNode adopts incoming's shape while keeping every comment existing
// carried.
func replaceNode(existing, incoming *yaml.Node) {
	head, line, foot := existing.HeadComment, existing.LineComment, existing.FootComment
	*existing = *cloneYAMLNode(incoming)
	if head != "" {
		existing.HeadComment = head
	}
	if line != "" {
		existing.LineComment = line
	}
	if foot != "" {
		existing.FootComment = foot
	}
}

func cloneYAMLNode(node *yaml.Node) *yaml.Node {
	cloned := *node
	cloned.Content = make([]*yaml.Node, len(node.Content))
	for i, child := range node.Content {
		cloned.Content[i] = cloneYAMLNode(child)
	}
	return &cloned
}

func dumpYAMLNode(node *yaml.Node) ([]byte, error) {
	var output bytes.Buffer
	dumper, err := yaml.NewDumper(&output)
	if err != nil {
		return nil, err
	}
	dumpErr := dumper.Dump(node)
	return output.Bytes(), errors.Join(dumpErr, dumper.Close())
}

// decodeDocument loads exactly one known-fields document into target.
func decodeDocument(reader io.Reader, name string, target any) error {
	loader, err := yaml.NewLoader(reader, yaml.WithKnownFields())
	if err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	if err := loader.Load(target); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	var extra any
	switch err := loader.Load(&extra); {
	case errors.Is(err, io.EOF):
		return nil
	case err == nil:
		return fmt.Errorf("%s must contain one YAML document", name)
	default:
		return fmt.Errorf("decode %s tail: %w", name, err)
	}
}
