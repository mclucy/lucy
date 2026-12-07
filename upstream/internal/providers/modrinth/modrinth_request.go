package modrinth

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/upstream/internal/providers/providerapi"
	"github.com/mclucy/lucy/upstream/internal/providers/retry"
)

// Modrinth documents no batch cap. One hundred keeps request URLs short and
// each response bounded; the API accepts this size.
const batchSize = 100

// Modrinth requires a distinctive User-Agent on every request.
const modrinthUserAgent = "lucy/1.0 (+https://github.com/mclucy/lucy)"

// metadataRequestHeaders is shared read-only by every GET.
var metadataRequestHeaders = http.Header{
	"User-Agent": []string{modrinthUserAgent},
}

const (
	versionFilesUrl        = "https://api.modrinth.com/v2/version_files"
	versionsByIdsUrlPrefix = "https://api.modrinth.com/v2/versions?ids="
	projectsByIdsUrlPrefix = "https://api.modrinth.com/v2/projects?ids="
)

// maxBatchResponseBytes bounds one batch response body. A batch of 100 version
// objects with long changelogs stays well under it; the limit only stops a
// runaway body.
const maxBatchResponseBytes = 16 * 1024 * 1024

// versionFilesRequest is the body for POST /v2/version_files.
type versionFilesRequest struct {
	Hashes    []string `json:"hashes"`
	Algorithm string   `json:"algorithm"`
}

type versionFileMatch struct {
	version *versionResponse
	file    fileResponse
	err     error
}

// versionFilesByHash identifies returned matches against their requested
// digests. An incomplete match is reported for its own digest and prevents
// caching the response. A hash the API omits is a clean miss.
func (p *Provider) versionFilesByHash(
	ctx context.Context,
	hashes []string,
) (map[string]versionFileMatch, error) {
	body, err := json.Marshal(versionFilesRequest{
		Hashes:    hashes,
		Algorithm: "sha1",
	})
	if err != nil {
		return nil, retry.Permanent(
			fmt.Errorf("modrinth: encode hash lookup: %w", err),
		)
	}

	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	headers.Set("User-Agent", modrinthUserAgent)

	p.logger.Debug("modrinth api: POST " + versionFilesUrl)

	var out map[string]versionFileMatch
	var incomplete error
	outcome := retry.Do(
		ctx,
		retry.Default,
		func(ctx context.Context) retry.Attempt {
			res, err := p.network.CachedPostRequest(
				ctx,
				versionFilesUrl,
				body,
				cache.BytesRequestOptions{
					Kind:     cache.KindMetadata,
					Headers:  headers,
					MaxBytes: maxBatchResponseBytes,
				},
				func(raw []byte) error {
					var versions map[string]*versionResponse
					if err := json.Unmarshal(raw, &versions); err != nil {
						return retry.Permanent(fmt.Errorf("modrinth: failed to parse response: %w", err))
					}
					if versions == nil {
						return retry.Permanent(fmt.Errorf("%w: expected a hash-to-version object", ErrInvalidAPIResponse))
					}
					out = make(map[string]versionFileMatch, min(len(versions), len(hashes)))
					incomplete = nil
					for _, hash := range hashes {
						version, ok := versions[hash]
						if !ok {
							continue
						}
						file, err := requireVersionFile(version, hash)
						out[hash] = versionFileMatch{version: version, file: file, err: err}
						if incomplete == nil {
							incomplete = err
						}
					}
					if incomplete != nil {
						return retry.Permanent(incomplete)
					}
					return nil
				},
			)
			if res != nil && res.StatusCode != http.StatusOK {
				p.logger.Debug(
					fmt.Sprintf(
						"modrinth api: POST %s returned status %d",
						versionFilesUrl,
						res.StatusCode,
					),
				)
			}
			return retry.AttemptFrom(res, err)
		},
	)
	if incomplete != nil && errors.Is(outcome.Err, incomplete) {
		// Cache admission failed, but each returned hash has its own result.
		return out, nil
	}
	if outcome.Status == 0 {
		if outcome.Err == nil {
			return nil, fmt.Errorf("modrinth: hash lookup returned no response")
		}
		return nil, fmt.Errorf("modrinth: request failed: %w", outcome.Err)
	}
	if outcome.Status != http.StatusOK {
		statusErr := fmt.Errorf(
			"%w: %w",
			ErrInvalidAPIResponse,
			outcome.FinalError(nil),
		)
		if outcome.Err != nil {
			return nil, errors.Join(statusErr, outcome.Err)
		}
		return nil, statusErr
	}
	if outcome.Err != nil {
		return nil, fmt.Errorf("modrinth: request failed: %w", outcome.Err)
	}
	return out, nil
}

// versionsByIdsUrl and projectsByIdsUrl serialize IDs as one JSON array in a
// query parameter, as the Modrinth API expects.
func versionsByIdsUrl(ids []string) string {
	return versionsByIdsUrlPrefix + url.QueryEscape(jsonArray(ids))
}

func projectsByIdsUrl(ids []string) string {
	return projectsByIdsUrlPrefix + url.QueryEscape(jsonArray(ids))
}

func jsonArray(values []string) string {
	encoded, _ := json.Marshal(values)
	return string(encoded)
}

// reader is one configured Modrinth metadata read.
func (p *Provider) reader() providerapi.Reader {
	return providerapi.Reader{
		Network:   p.network,
		Logger:    p.logger,
		Name:      "modrinth",
		LogPrefix: "modrinth api: GET ",
		Headers:   metadataRequestHeaders,
		Wrap:      modrinthStatusWrap,
	}
}

// modrinthStatusWrap labels every non-OK status, including a throttle, as an
// invalid Modrinth API response.
func modrinthStatusWrap(err error) error {
	return fmt.Errorf("%w: %w", ErrInvalidAPIResponse, err)
}

func (p *Provider) requestBytes(
	ctx context.Context,
	rawURL string,
) (*cache.BytesResponse, error) {
	return p.reader().Bytes(ctx, rawURL)
}

// attemptBytes retries one GET and keeps the body of a successful response.
func (p *Provider) attemptBytes(
	ctx context.Context,
	rawURL string,
) ([]byte, retry.Attempt) {
	var data []byte
	outcome := retry.Do(
		ctx,
		retry.Default,
		func(ctx context.Context) retry.Attempt {
			res, err := p.requestBytes(ctx, rawURL)
			if res != nil && res.StatusCode == http.StatusOK {
				data = res.Data
			}
			return retry.AttemptFrom(res, err)
		},
	)
	return data, outcome
}

// requestJSON decodes one GET response. A non-2xx status is classified even
// when reading its body failed, so a 404 still names the caller's not-found
// answer and a throttled response carries the delay that later requests must
// observe.
func (p *Provider) requestJSON(
	ctx context.Context,
	rawURL string,
	out any,
	notFound error,
) error {
	return p.reader().GetJSON(ctx, rawURL, out, notFound)
}
