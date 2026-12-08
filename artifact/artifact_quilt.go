package artifact

import (
	"encoding/json/v2"
	"fmt"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/version"
)

const quiltModPath = "quilt.mod.json"

// validateQuiltDescriptor rejects schema versions this reader cannot
// interpret instead of guessing at a newer layout.
func validateQuiltDescriptor(descriptor *quiltModFile) error {
	if descriptor.SchemaVersion != 1 {
		return fmt.Errorf("unsupported Quilt schema_version %d", descriptor.SchemaVersion)
	}
	if descriptor.Loader.ID == "" {
		return fmt.Errorf("Quilt descriptor is missing quilt_loader.id")
	}
	return nil
}

// quiltModFile is the schema_version 1 quilt.mod.json document.
type quiltModFile struct {
	SchemaVersion int         `json:"schema_version"`
	Loader        quiltLoader `json:"quilt_loader"`
	Minecraft     struct {
		Environment string `json:"environment"`
	} `json:"minecraft"`
}

type quiltLoader struct {
	Group    string                 `json:"group"`
	ID       string                 `json:"id"`
	Version  string                 `json:"version"`
	Provides []quiltProvided        `json:"provides"`
	Jars     []string               `json:"jars"`
	Depends  []quiltDependencyEntry `json:"depends"`
	Breaks   []quiltDependencyEntry `json:"breaks"`
	Metadata *quiltMetadata         `json:"metadata"`
}

type quiltMetadata struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Contributors map[string]any    `json:"contributors"`
	Contact      map[string]string `json:"contact"`
	License      quiltLicense      `json:"license"`
}

// quiltProvided accepts the string shorthand and the object form of a
// provides entry. Version is empty when the entry omits it, which means the
// providing module's own version applies.
type quiltProvided struct {
	ID      string
	Version version.Version
}

func (p *quiltProvided) UnmarshalJSON(data []byte) error {
	var id string
	if err := json.Unmarshal(data, &id); err == nil {
		p.ID = id
		return nil
	}
	var object struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return fmt.Errorf("invalid Quilt provides entry: %w", err)
	}
	if object.ID == "" {
		return fmt.Errorf("Quilt provides entry is missing an id")
	}
	p.ID = object.ID
	p.Version = version.Version(object.Version)
	return nil
}

// quiltLicense collapses the string, array, and object license forms into the
// single display string catalog.Metadata carries.
type quiltLicense string

func (l *quiltLicense) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*l = quiltLicense(single)
		return nil
	}
	var many []quiltLicense
	if err := json.Unmarshal(data, &many); err == nil {
		parts := make([]string, 0, len(many))
		for _, license := range many {
			if license != "" {
				parts = append(parts, string(license))
			}
		}
		*l = quiltLicense(strings.Join(parts, ", "))
		return nil
	}
	var object struct {
		Name string `json:"name"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return fmt.Errorf("invalid Quilt license: %w", err)
	}
	*l = quiltLicense(object.ID)
	if object.ID == "" {
		*l = quiltLicense(object.Name)
	}
	return nil
}

// quiltDependencyEntry models one element of a Quilt depends or breaks array.
// An element is a mod id string, a dependency object, or an array of
// dependency objects, and the two latter shapes may nest.
type quiltDependencyEntry struct {
	ID       string
	Versions any
	Optional bool
	// Environment is the Minecraft game provider option. A dependency that
	// applies only to the physical client does not constrain a server.
	Environment string
	Unless      *quiltDependencyEntry
	Elements    []quiltDependencyEntry
	array       bool
}

func (e *quiltDependencyEntry) UnmarshalJSON(data []byte) error {
	var id string
	if err := json.Unmarshal(data, &id); err == nil {
		e.ID = id
		return nil
	}
	var elements []quiltDependencyEntry
	if err := json.Unmarshal(data, &elements); err == nil {
		e.Elements = elements
		e.array = true
		return nil
	}
	var object struct {
		ID          string                `json:"id"`
		Versions    any                   `json:"versions"`
		Optional    bool                  `json:"optional"`
		Environment string                `json:"environment"`
		Unless      *quiltDependencyEntry `json:"unless"`
	}
	if err := json.Unmarshal(data, &object); err != nil {
		return fmt.Errorf("invalid Quilt dependency entry: %w", err)
	}
	if object.ID == "" {
		return fmt.Errorf("Quilt dependency object is missing an id")
	}
	e.ID = object.ID
	e.Versions = object.Versions
	e.Optional = object.Optional
	e.Environment = object.Environment
	e.Unless = object.Unless
	return nil
}

// serverAlternatives flattens nested arrays and drops alternatives that apply
// only to the physical client, which a dedicated server does not enforce.
func (e quiltDependencyEntry) serverAlternatives() []quiltDependencyEntry {
	if !e.array {
		if quiltDependencyAppliesToServer(e) {
			return []quiltDependencyEntry{e}
		}
		return nil
	}
	var alternatives []quiltDependencyEntry
	for _, element := range e.Elements {
		alternatives = append(alternatives, element.serverAlternatives()...)
	}
	return alternatives
}

func quiltDependencyAppliesToServer(entry quiltDependencyEntry) bool {
	switch strings.ToLower(strings.TrimSpace(entry.Environment)) {
	case "", "*", "any", "both", "server", "dedicated_server":
		return true
	default:
		return false
	}
}

// quiltVersionNode converts one versions value into a descriptor dependency
// node. Quilt states every version condition as a range, so the nesting of the
// any and all forms lowers to one Quilt range with || and spaces.
func quiltVersionNode(
	raw any,
	id string,
	kind catalog.DependencyRole,
) (catalog.DescriptorDependency, error) {
	constraint, err := quiltConstraint(raw)
	if err != nil {
		return catalog.DescriptorDependency{}, err
	}
	return catalog.DescriptorDependency{ID: id, Role: kind, Constraint: constraint}, nil
}

// quiltConstraint joins the disjunctive normal form of a versions value. An
// empty conjunction accepts every version, so it imposes no constraint.
func quiltConstraint(raw any) (string, error) {
	clauses, err := quiltVersionClauses(raw)
	if err != nil {
		return "", err
	}
	alternatives := make([]string, 0, len(clauses))
	for _, clause := range clauses {
		terms := make([]string, 0, len(clause))
		for _, term := range clause {
			if term = strings.TrimSpace(term); term != "" {
				terms = append(terms, term)
			}
		}
		if len(terms) == 0 {
			return "", nil
		}
		alternatives = append(alternatives, strings.Join(terms, " "))
	}
	return strings.Join(alternatives, " || "), nil
}

// quiltVersionClauses returns the disjunctive normal form of a versions value:
// alternatives, each a conjunction of range terms.
func quiltVersionClauses(raw any) ([][]string, error) {
	switch value := raw.(type) {
	case nil:
		return [][]string{{}}, nil
	case string:
		parts := strings.Split(value, "||")
		clauses := make([][]string, 0, len(parts))
		for _, alternative := range parts {
			if alternative = strings.TrimSpace(alternative); alternative != "" {
				clauses = append(clauses, []string{alternative})
			}
		}
		return clauses, nil
	case []any:
		return quiltAnyClauses(value)
	case map[string]any:
		if len(value) != 1 {
			return nil, fmt.Errorf("Quilt versions object must hold exactly one of any or all")
		}
		if items, ok := value["any"]; ok {
			return quiltAnyClauses(quiltVersionItems(items))
		}
		if items, ok := value["all"]; ok {
			return quiltAllClauses(quiltVersionItems(items))
		}
		return nil, fmt.Errorf("Quilt versions object must hold exactly one of any or all")
	default:
		return nil, fmt.Errorf("invalid Quilt versions value %T", raw)
	}
}

func quiltVersionItems(raw any) []any {
	if items, ok := raw.([]any); ok {
		return items
	}
	return []any{raw}
}

// quiltAnyClauses concatenates the alternatives of every item.
func quiltAnyClauses(items []any) ([][]string, error) {
	if len(items) == 0 {
		return [][]string{{}}, nil
	}
	clauses := make([][]string, 0, len(items))
	for _, item := range items {
		itemClauses, err := quiltVersionClauses(item)
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, itemClauses...)
	}
	return clauses, nil
}

// quiltAllClauses multiplies the alternatives of every item into conjunctions.
func quiltAllClauses(items []any) ([][]string, error) {
	clauses := [][]string{{}}
	for _, item := range items {
		itemClauses, err := quiltVersionClauses(item)
		if err != nil {
			return nil, err
		}
		product := make([][]string, 0, len(clauses)*len(itemClauses))
		for _, left := range clauses {
			for _, right := range itemClauses {
				product = append(product, append(append([]string{}, left...), right...))
			}
		}
		clauses = product
	}
	return clauses, nil
}
