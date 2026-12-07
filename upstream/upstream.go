// Package upstream defines the core upstream abstraction layer.
//
// catalog.Provider identifies the source for metadata or artifacts. A provider
// may serve a package registry (Registry: search, project metadata, builds,
// candidates) and may additionally identify artifact content (HashLookup).
//
// Dependency inversion: this package defines the capability interfaces and
// normalized conversion contracts; concrete providers implement those small
// interfaces and depend on these contracts. Callers execute them through
// upstream/routing.
package upstream
