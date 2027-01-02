package cli

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mclucy/lucy/resolve"
	versionpkg "github.com/mclucy/lucy/version"
)

const (
	maxFactChainTypes = 12
	maxFactFailures   = 5
	maxFactRejections = 8
	maxFactTextBytes  = 256
	maxFactDepth      = 32
)

// Facts is bounded evidence collected from the entire error tree.
type Facts struct {
	Chain       []string      `json:"chain,omitempty"`
	SearchLimit SearchLimit   `json:"search_limit,omitzero"`
	Failures    []ResolveFact `json:"failures,omitempty"`
}

type SearchLimit struct {
	Attempts int `json:"attempts"`
}

type ResolveFact struct {
	Project     string          `json:"project,omitempty"`
	ProjectID   string          `json:"project_id,omitempty"`
	Provider    string          `json:"provider,omitempty"`
	Ecosystem   string          `json:"ecosystem,omitempty"`
	Minecraft   string          `json:"minecraft,omitempty"`
	Candidates  int             `json:"candidates,omitzero"`
	Aborted     bool            `json:"aborted,omitzero"`
	Occurrences int             `json:"occurrences,omitzero"`
	Rejections  []RejectionFact `json:"rejections,omitempty"`
}

type RejectionFact struct {
	Kind             string   `json:"kind"`
	Detail           string   `json:"detail,omitempty"`
	Count            int      `json:"count,omitzero"`
	FirstVersion     string   `json:"first_version,omitempty"`
	LastVersion      string   `json:"last_version,omitempty"`
	RequiredBy       string   `json:"required_by,omitempty"`
	Dependency       string   `json:"dependency,omitempty"`
	Constraint       string   `json:"constraint,omitempty"`
	Selected         string   `json:"selected,omitempty"`
	Missing          []string `json:"missing,omitempty"`
	DuplicateModule  string   `json:"duplicate_module,omitempty"`
	ConflictingRoots []string `json:"conflicting_roots,omitempty"`
	Optional         bool     `json:"optional,omitzero"`
	Supplier         string   `json:"supplier,omitempty"`
	ConflictingRoot  string   `json:"conflicting_root,omitempty"`
}

func collectFacts(err error) Facts {
	var c factCollector
	c.walk(err, 0)
	return c.facts
}

type factCollector struct {
	facts Facts
	keys  []string
}

func (c *factCollector) walk(err error, depth int) {
	if err == nil || depth > maxFactDepth {
		return
	}
	c.addType(strings.TrimPrefix(fmt.Sprintf("%T", err), "*"))
	switch node := err.(type) {
	case *resolve.Failure:
		c.addFailure(node)
		c.walk(node.Unwrap(), depth+1)
	case *resolve.SearchLimitError:
		c.facts.SearchLimit.Attempts = max(node.Attempts, c.facts.SearchLimit.Attempts)
	case interface{ Unwrap() []error }:
		for _, child := range node.Unwrap() {
			c.walk(child, depth+1)
		}
	case interface{ Unwrap() error }:
		c.walk(node.Unwrap(), depth+1)
	}
}

func (c *factCollector) addType(name string) {
	switch name {
	case "", "report.Detail", "errors.errorString", "errors.joinError", "fmt.wrapError":
		return
	}
	if len(c.facts.Chain) < maxFactChainTypes && !slices.Contains(c.facts.Chain, name) {
		c.facts.Chain = append(c.facts.Chain, name)
	}
}

func (c *factCollector) addFailure(failure *resolve.Failure) {
	if failure == nil {
		return
	}
	key := failureKey(failure)
	for i, existing := range c.keys {
		if existing == key {
			entry := &c.facts.Failures[i]
			entry.Occurrences = max(1, entry.Occurrences) + 1
			return
		}
	}
	if len(c.keys) >= maxFactFailures {
		return
	}
	entry := ResolveFact{
		Project:    factText(failure.Project),
		Provider:   string(failure.Provider),
		ProjectID:  factText(failure.ProjectID),
		Minecraft:  factVersion(failure.Minecraft),
		Ecosystem:  string(failure.Ecosystem),
		Candidates: max(0, failure.Candidates),
		Aborted:    failure.Aborted,
	}
	for _, group := range failure.Groups[:min(len(failure.Groups), maxFactRejections)] {
		facts := RejectionFact{
			Kind:         group.Rejection.Kind(),
			Detail:       factText(group.Rejection.Reason()),
			Count:        max(0, group.Count),
			FirstVersion: factText(group.FirstVersion),
			LastVersion:  factText(group.LastVersion),
		}
		if module, ok := group.Rejection.(resolve.RejectedModules); ok {
			problem := &module.Problem
			facts.RequiredBy = factText(problem.RequiredBy)
			facts.Dependency = factText(problem.Dependency)
			facts.Constraint = factText(problem.Constraint)
			facts.Selected = factText(problem.Selected)
			facts.Optional = problem.Optional
			if conflict := problem.SupplierConflict; conflict != nil {
				facts.Supplier = factText(conflict.Supplier)
				facts.ConflictingRoot = factText(conflict.Root)
			}
			for _, id := range problem.Missing {
				facts.Missing = append(facts.Missing, factText(id))
			}
			if duplicate := problem.Duplicate; duplicate != nil {
				facts.DuplicateModule = factText(duplicate.ID)
				for _, ref := range duplicate.Roots {
					facts.ConflictingRoots = append(facts.ConflictingRoots, factText(ref))
				}
			}
		}
		entry.Rejections = append(entry.Rejections, facts)
	}
	c.keys = append(c.keys, key)
	c.facts.Failures = append(c.facts.Failures, entry)
}

func failureKey(failure *resolve.Failure) string {
	parts := []string{
		string(failure.Provider), failure.ProjectID, string(failure.Ecosystem),
		failure.Project, string(failure.Minecraft), fmt.Sprint(failure.Aborted),
	}
	for _, group := range failure.Groups {
		parts = append(parts, group.Rejection.Kind(), group.Rejection.Reason())
	}
	return strings.Join(parts, "\x00")
}

func factVersion(value versionpkg.Version) string {
	if value == "" || value == versionpkg.Any {
		return ""
	}
	return factText(value.String())
}

func factText(value string) string { return truncateFactText(value, maxFactTextBytes) }

func truncateFactText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 || len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "…"
}
