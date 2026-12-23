package spiget

import (
	"context"
	"fmt"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/internal/providers/providerapi"
)

// Spiget identifies resources by numeric ID. Resource titles are not unique.
func (p *Provider) resolveCatalogueResource(
	ctx context.Context,
	name catalog.Name,
) (*resourceResponse, error) {
	id, ok := providerapi.NumericProjectID(name.String())
	if !ok {
		return nil, fmt.Errorf("spiget: %w: use a numeric resource ID", upstream.ErrProjectNotFound)
	}
	return p.getResource(ctx, id)
}

// downloadCapabilityError reports why a resource cannot provide a pinned
// artifact: a premium resource has no public file, every resource must report
// which version its single download URL serves, and an external URL must name
// a plugin archive.
func downloadCapabilityError(resource resourceResponse) error {
	if resource.Premium {
		return fmt.Errorf(
			"spiget: resource %d (%s) is a premium resource with no public download",
			resource.ID,
			resource.Name,
		)
	}
	if resource.currentVersionID() == 0 {
		return fmt.Errorf(
			"spiget: resource %d (%s) does not report which version its download serves",
			resource.ID,
			resource.Name,
		)
	}
	if resource.External {
		if archiveFilename(resource.File.ExternalURL) == "" {
			return fmt.Errorf(
				"spiget: resource %d (%s) downloads from %q, which is not a plugin archive pinned to a version",
				resource.ID,
				resource.Name,
				resource.File.ExternalURL,
			)
		}
		return nil
	}
	if normalizedFileExtension(resource.File.Type) == "" {
		return fmt.Errorf(
			"spiget: resource %d (%s) does not report the archive type of its download",
			resource.ID,
			resource.Name,
		)
	}
	return nil
}
