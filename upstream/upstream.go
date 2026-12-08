// Package upstream defines the core upstream abstraction layer.
//
// catalog.Provider identifies the source for metadata or artifacts. A provider
// may also serve a package registry. Provider capabilities implement the
// small interfaces in this package; server-product operations consumed by
// routing remain concrete loader methods. Provider selection,
// unspecified-provider policy, and multi-provider execution strategies live
// outside this package in upstream/routing.
//
// Dependency inversion: this package defines the capability interfaces and
// normalized conversion contracts. Concrete providers implement those small
// interfaces and depend on these contracts, not the other way around.
// Callers execute capability interfaces through upstream/routing.
package upstream
