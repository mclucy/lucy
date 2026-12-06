// Package artifact provides types and interfaces for extracting metadata from
// package artifact files (JAR, ZIP, PYZ, MCDR plugin archives).
package artifact

import "github.com/mclucy/lucy/catalog"

type Compatibility struct {
	FoliaSupported bool
}

// PackageInfo represents metadata extracted from a single artifact file
// (JAR/ZIP/PYZ/MCDR). Ref carries both the observed ecosystem and version.
type PackageInfo struct {
	Ref           catalog.VersionedRef
	FilePath      string
	Dependencies  []catalog.Dependency
	Metadata      catalog.Metadata
	Compatibility Compatibility
}
