package curseforge

import (
	"context"
	"fmt"
	"math"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/internal/providers/providerapi"
)

// lookupBatchSize bounds one array-lookup request. CurseForge documents no cap
// for these arrays; a fixed batch keeps each response inside
// maxLookupResponseBytes and makes the request count independent of how many
// files a project publishes.
const lookupBatchSize = 100

// resolveProjectID resolves a project identity to a CurseForge mod ID. A
// numeric string is treated as an ID; anything else is resolved as a slug.
func (p *Provider) resolveProjectID(
	ctx context.Context,
	project string,
) (int32, error) {
	if id, ok := numericModID(project); ok {
		return id, nil
	}
	mod, err := p.resolveSlugInClass(ctx, catalog.Name(project), modsClassId)
	if err != nil {
		return 0, err
	}
	return mod.ID, nil
}

func numericModID(name string) (int32, bool) {
	id, ok := providerapi.NumericProjectID(name)
	if !ok || id > math.MaxInt32 {
		return 0, false
	}
	return int32(id), true
}

func (p *Provider) resolveMod(ctx context.Context, name catalog.Name, classID int) (*modResponse, error) {
	if id, ok := numericModID(name.String()); ok {
		return p.getModById(ctx, id)
	}
	return p.resolveSlugInClass(ctx, name, classID)
}

// CurseForge only exposes slug lookup through search. A single hit with
// a different slug is still a miss.
func (p *Provider) resolveSlugInClass(
	ctx context.Context,
	slug catalog.Name,
	classID int,
) (*modResponse, error) {
	var resp searchResponse
	if err := p.get(ctx, slugSearchUrlForClass(slug, classID), &resp); err != nil {
		return nil, err
	}
	return resp.exactSlug(slug)
}

func (s *searchResponse) exactSlug(slug catalog.Name) (*modResponse, error) {
	if s.Data == nil {
		return nil, fmt.Errorf("curseforge: missing search results for %q", slug)
	}
	var match *modResponse
	for i := range s.Data {
		mod := &s.Data[i]
		if mod.Slug != slug.String() {
			continue
		}
		if mod.ID <= 0 {
			return nil, fmt.Errorf("curseforge: project %q has no numeric ID", slug)
		}
		if match != nil && match.ID != mod.ID {
			return nil, fmt.Errorf("curseforge: ambiguous slug %q; use a numeric project ID", slug)
		}
		match = mod
	}
	if match == nil {
		return nil, fmt.Errorf("curseforge: %w: %s", upstream.ErrProjectNotFound, slug)
	}
	return match, nil
}

// Docs: https://docs.curseforge.com/rest-api/#get-mod
func (p *Provider) getModById(
	ctx context.Context,
	modId int32,
) (*modResponse, error) {
	u := modUrl(modId)
	var resp modDataResponse
	if err := p.get(ctx, u, &resp); err != nil {
		if isNotFound(err) {
			return nil, fmt.Errorf("curseforge: %w: %d", upstream.ErrProjectNotFound, modId)
		}
		return nil, err
	}
	if resp.Data.ID != modId {
		return nil, fmt.Errorf("curseforge: expected project %d, got %d", modId, resp.Data.ID)
	}
	return &resp.Data, nil
}

// getModsByIds returns many projects in one POST /v1/mods request. Projects
// the API does not know are omitted; a 404 response means the same, not a
// failed lookup. Every returned project's ID is its own identity.
// Docs: https://docs.curseforge.com/rest-api/#get-mods
func (p *Provider) getModsByIds(
	ctx context.Context,
	modIDs []int32,
) ([]modResponse, error) {
	if len(modIDs) == 0 {
		return nil, nil
	}
	payload := struct {
		ModIds []int32 `json:"modIds"`
	}{ModIds: modIDs}
	var resp modsDataResponse
	if err := p.readPost(ctx, baseUrl+"/v1/mods", payload, &resp, nil); err != nil {
		if isNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return resp.Data, nil
}

func (p *Provider) getModDescription(
	ctx context.Context,
	modId int32,
) (string, error) {
	u := modDescriptionUrl(modId)
	var resp stringDataResponse
	if err := p.get(ctx, u, &resp); err != nil {
		return "", err
	}
	return resp.Data, nil
}
