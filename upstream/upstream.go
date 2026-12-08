// Package upstream defines the core upstream abstraction layer.
//
// catalog.Provider identifies the source for metadata or artifacts. A provider
// may also serve a package registry: a Registry implementation answers
// searches, project metadata, builds, and candidates. A registered provider may
// additionally identify artifact content (HashLookup) or publish server packs.
//
// Dependency inversion: this package defines the capability interfaces and
// normalized conversion contracts. Concrete providers implement those small
// interfaces and depend on these contracts, not the other way around.
// Callers execute capability interfaces through upstream/routing.
package upstream
