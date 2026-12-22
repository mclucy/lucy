package hangar

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/upstream/internal/providers/providerapi"
)

const hangarAPIBaseURL = "https://hangar.papermc.io/api/v1"

var (
	ErrInvalidAPIResponse = errors.New("hangar: invalid api response")
	ErrNoVersion          = errors.New("hangar: version not found")
)

// getProject resolves one explicit project identity. A numeric project ID is
// the stable coordinate; an owner/slug path is verified against the response
// because Hangar resolves the slug without checking the owner segment.
func (p *Provider) getProject(
	ctx context.Context,
	name catalog.Name,
) (*hangarProject, error) {
	raw := name.String()
	if raw == "" {
		return nil, upstream.ErrProjectNotFound
	}
	if id, ok := hangarNumericProjectID(raw); ok {
		project, err := p.getProjectByPath(ctx, strconv.FormatInt(id, 10))
		if err != nil {
			return nil, err
		}
		if project.ID != id {
			return nil, upstream.ErrProjectNotFound
		}
		return project, nil
	}
	if strings.Contains(raw, "/") {
		owner, slug, ok := splitHangarProjectPath(raw)
		if !ok {
			return nil, upstream.ErrProjectNotFound
		}
		return p.getProjectByRef(ctx, hangarProjectRef{Owner: owner, Slug: slug})
	}
	project, err := p.getProjectByPath(ctx, raw)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(project.Namespace.Slug, raw) {
		return nil, upstream.ErrProjectNotFound
	}
	return project, nil
}

func (p *Provider) getProjectByRef(
	ctx context.Context,
	ref hangarProjectRef,
) (*hangarProject, error) {
	project, err := p.getProjectByPath(ctx, ref.LookupPath())
	if err != nil {
		return nil, err
	}
	// Hangar resolves the slug even when the owner segment is wrong, so the
	// response must be checked before it becomes a stable identity.
	if !strings.EqualFold(project.Namespace.Owner, ref.Owner) ||
		!strings.EqualFold(project.Namespace.Slug, ref.Slug) {
		return nil, upstream.ErrProjectNotFound
	}
	return project, nil
}

func (p *Provider) getProjectByPath(
	ctx context.Context,
	lookupPath string,
) (*hangarProject, error) {
	project := &hangarProject{}
	if err := p.getJSON(ctx, hangarProjectURL(lookupPath), project); err != nil {
		return nil, err
	}
	if project.ID <= 0 {
		return nil, ErrInvalidAPIResponse
	}
	return project, nil
}

func (p *Provider) searchProjects(
	ctx context.Context,
	query string,
	ecosystem catalog.Ecosystem,
) (*projectSearchResponse, error) {
	params := url.Values{}
	if query != "" {
		params.Set("query", query)
	}
	params.Set("limit", "25")
	if eco := searchEcosystem(ecosystem); eco != "" {
		params.Set("platform", eco)
	}
	res := &projectSearchResponse{}
	if err := p.getJSON(ctx, hangarProjectsURL(params), res); err != nil {
		return nil, err
	}
	return res, nil
}

func (p *Provider) listVersions(
	ctx context.Context,
	name catalog.Name,
) ([]hangarVersion, error) {
	project, err := p.getProject(ctx, name)
	if err != nil {
		return nil, err
	}
	return p.listProjectVersions(ctx, project)
}

func (p *Provider) listProjectVersions(
	ctx context.Context,
	project *hangarProject,
) ([]hangarVersion, error) {
	lookup := strconv.FormatInt(project.ID, 10)
	// Hangar serves at most 25 versions per response.
	const pageSize = 25
	versions, err := providerapi.Pages(
		ctx,
		func(
			ctx context.Context,
			offset int,
		) (providerapi.Page[hangarVersion], error) {
			params := url.Values{}
			params.Set("limit", strconv.Itoa(pageSize))
			params.Set("offset", strconv.Itoa(offset))
			res := &versionListResponse{}
			if err := p.getJSON(
				ctx,
				hangarVersionsURL(lookup, params),
				res,
			); err != nil {
				return providerapi.Page[hangarVersion]{}, err
			}
			return providerapi.Page[hangarVersion]{
				Items: res.Result,
				Done:  offset+len(res.Result) >= res.Pagination.Count,
			}, nil
		},
	)
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, ErrNoVersion
	}
	return versions, nil
}

// reader is one configured Hangar metadata read.
func (p *Provider) reader() providerapi.Reader {
	return providerapi.Reader{
		Network:   p.network,
		Logger:    p.logger,
		Name:      "hangar",
		LogPrefix: "hangar request: ",
	}
}

func (p *Provider) getJSON(
	ctx context.Context,
	rawURL string,
	out any,
) error {
	return p.reader().GetJSON(ctx, rawURL, out, upstream.ErrProjectNotFound)
}

func hangarProjectsURL(params url.Values) string {
	return withQuery(hangarAPIBaseURL+"/projects", params)
}

func hangarProjectURL(lookupPath string) string {
	segments := strings.Split(lookupPath, "/")
	for i := range segments {
		segments[i] = url.PathEscape(segments[i])
	}
	return hangarAPIBaseURL + "/projects/" + strings.Join(segments, "/")
}

func hangarVersionsURL(lookupPath string, params url.Values) string {
	return withQuery(hangarProjectURL(lookupPath)+"/versions", params)
}

func withQuery(base string, params url.Values) string {
	if len(params) == 0 {
		return base
	}
	return base + "?" + params.Encode()
}

func searchEcosystem(ecosystem catalog.Ecosystem) string {
	platforms, supported := hangarPlatformKeysFor(ecosystem)
	if !supported || len(platforms) == 0 {
		return ""
	}
	return platforms[0]
}

func hangarNumericProjectID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	if strings.IndexFunc(raw, func(r rune) bool {
		return r < '0' || r > '9'
	}) >= 0 {
		return 0, false
	}
	return id, true
}

func splitHangarProjectPath(raw string) (owner, slug string, ok bool) {
	owner, slug, ok = strings.Cut(raw, "/")
	return owner, slug, ok && owner != "" && slug != "" && !strings.Contains(slug, "/")
}
