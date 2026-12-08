package spiget

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/upstream/internal/providers/providerapi"
)

// reader is one configured Spiget metadata read.
func (p *Provider) reader() providerapi.Reader {
	return providerapi.Reader{
		Network:   p.network,
		Logger:    p.logger,
		Name:      "spiget",
		LogPrefix: "spiget api: GET ",
	}
}

func (p *Provider) requestJSON(
	ctx context.Context,
	requestURL string,
	out any,
	notFound error,
) error {
	reader := p.reader()
	reader.Status = func(status int) error {
		return unexpectedStatusError(requestURL, status)
	}
	return reader.GetJSON(ctx, requestURL, out, notFound)
}

func (p *Provider) searchResources(
	ctx context.Context,
	query string,
) (
	searchResponse,
	error,
) {
	u := searchResourcesURL(query)
	resp := searchResponse{}
	if err := p.requestJSON(ctx, u, &resp, nil); err != nil {
		return nil, err
	}
	return resp, nil
}

func (p *Provider) getResource(
	ctx context.Context,
	id int64,
) (*resourceResponse, error) {
	resp := &resourceResponse{}
	if err := p.requestJSON(ctx, resourceURL(id), resp, ErrNoProject); err != nil {
		return nil, err
	}
	return resp, nil
}

const spigetVersionPageSize = 1000

func (p *Provider) listVersions(
	ctx context.Context,
	resourceID int64,
) ([]versionResponse, error) {
	return providerapi.Pages(
		ctx,
		func(
			ctx context.Context,
			offset int,
		) (providerapi.Page[versionResponse], error) {
			page := offset/spigetVersionPageSize + 1
			var resp []versionResponse
			if err := p.requestJSON(
				ctx,
				versionsURL(resourceID, page),
				&resp,
				ErrNoVersion,
			); err != nil {
				return providerapi.Page[versionResponse]{}, err
			}
			return providerapi.Page[versionResponse]{
				Items: resp,
				Done:  len(resp) < spigetVersionPageSize,
			}, nil
		},
	)
}

func searchResourcesURL(query string) string {
	values := url.Values{}
	values.Set("size", "20")
	return spigetAPIBaseURL + "/search/resources/" + url.PathEscape(query) + "?" + values.Encode()
}

func resourceURL(id int64) string {
	return spigetAPIBaseURL + "/resources/" + strconv.FormatInt(id, 10)
}

// resourceDownloadURL returns the resource-scoped download endpoint. Spiget
// redirects it to the CDN copy of the resource's CURRENT file; the endpoint
// accepts no version selector, so it is only used for the current version.
func resourceDownloadURL(resourceID int64) string {
	return resourceURL(resourceID) + "/download"
}

// currentVersionID reports which published version the resource's file belongs
// to. Spiget exposes it as the resource's version pointer and repeats it as the
// version query of file.url; either identifies the single external download.
func (r resourceResponse) currentVersionID() int64 {
	if r.Version.ID > 0 {
		return r.Version.ID
	}
	return fileURLVersionID(r.File.URL)
}

func fileURLVersionID(raw string) int64 {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	versionID, err := strconv.ParseInt(parsed.Query().Get("version"), 10, 64)
	if err != nil || versionID <= 0 {
		return 0
	}
	return versionID
}

func versionsURL(resourceID int64, page int) string {
	values := url.Values{}
	values.Set("size", strconv.Itoa(spigetVersionPageSize))
	values.Set("page", strconv.Itoa(page))
	values.Set("sort", "-releaseDate")
	return resourceURL(resourceID) + "/versions?" + values.Encode()
}

func parseNumericResourceID(name catalog.Name) (int64, bool) {
	trimmed := strings.TrimSpace(name.String())
	if trimmed == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}
