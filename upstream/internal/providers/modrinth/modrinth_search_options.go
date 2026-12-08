package modrinth

import (
	"slices"
	"strings"

	"github.com/mclucy/lucy/catalog"
)

// searchOptions is one Modrinth search request.
type searchOptions struct {
	index  string
	facets []facetGroup
}

// facetGroup is one OR-joined Modrinth facet expression. Groups are AND-joined.
// See https://docs.modrinth.com/api/operations/searchprojects/.
type facetGroup []string

// serializeFacet renders groups as Modrinth's nested JSON array of strings.
func serializeFacet(groups ...facetGroup) string {
	var sb strings.Builder
	sb.WriteRune('[')
	for i, group := range groups {
		if i > 0 {
			sb.WriteRune(',')
		}
		sb.WriteRune('[')
		for j, item := range group {
			if j > 0 {
				sb.WriteRune(',')
			}
			sb.WriteRune('"')
			sb.WriteString(item)
			sb.WriteRune('"')
		}
		sb.WriteRune(']')
	}
	sb.WriteRune(']')
	return sb.String()
}

func categoryFacet(name string) facetGroup {
	return facetGroup{"categories:" + name}
}

var facetAllLoaders = facetGroup{
	"categories:forge",
	"categories:fabric",
	"categories:quilt",
	"categories:liteloader",
	"categories:modloader",
	"categories:rift",
	"categories:neoforge",
	"categories:bukkit",
}

// loaderFacetsByEcosystem maps an ecosystem to the loader category that
// identifies its packages. An ecosystem absent from the table searches every
// loader.
var loaderFacetsByEcosystem = map[catalog.Ecosystem]facetGroup{
	catalog.EcosystemForge:    categoryFacet("forge"),
	catalog.EcosystemFabric:   categoryFacet("fabric"),
	catalog.EcosystemQuilt:    categoryFacet("quilt"),
	catalog.EcosystemNeoForge: categoryFacet("neoforge"),
	catalog.EcosystemBukkit:   categoryFacet("bukkit"),
}

// loaderFacets returns the loader categories a runtime of ecosystem loads, in
// descriptor precedence order. A runtime that loads more than one ecosystem
// (Quilt loads Fabric) matches their union.
func loaderFacets(ecosystem catalog.Ecosystem) facetGroup {
	facets, ok := loaderFacetsByEcosystem[ecosystem]
	if !ok {
		return facetAllLoaders
	}
	facets = slices.Clone(facets)
	for _, loaded := range ecosystem.Loads() {
		if loaded == ecosystem {
			continue
		}
		facets = append(facets, loaderFacetsByEcosystem[loaded]...)
	}
	return facets
}

var facetServerSupported = facetGroup{
	"server_side:required",
	"server_side:optional",
}
