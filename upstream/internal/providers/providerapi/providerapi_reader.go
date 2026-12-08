// Package providerapi holds the request, pagination, and search-result
// helpers shared by the catalogue providers.
package providerapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/upstream/internal/providers/retry"
)

// Reader performs one provider's cached metadata reads.
type Reader struct {
	Network *cache.Client
	Logger  *log.Logger
	// Name prefixes error messages.
	Name string
	// LogPrefix starts the debug line of every read.
	LogPrefix string
	// Headers are sent with every read.
	Headers http.Header
	// Status builds the error for a non-200 response. A transient status that
	// asked for a delay becomes a ThrottledError before Status is consulted.
	// Nil reports an ordinary status error.
	Status func(int) error
	// Wrap classifies every non-OK status error, after the throttle decision.
	// Nil keeps the classified error as is.
	Wrap func(error) error
	// Decode classifies a JSON decoding failure. Nil reports a malformed
	// response.
	Decode func(error) error
}

// Bytes fetches one metadata response. A non-2xx response keeps its status and
// headers even when reading its body failed.
func (r Reader) Bytes(
	ctx context.Context,
	rawURL string,
) (*cache.BytesResponse, error) {
	r.Logger.Debug(r.LogPrefix + rawURL)
	return r.Network.CachedGetRequest(
		ctx,
		rawURL,
		cache.BytesRequestOptions{
			Kind:    cache.KindMetadata,
			Headers: r.Headers,
		},
	)
}

// GetJSON decodes one 200 response. notFound, when non-nil, is returned for a
// 404 status. A non-2xx status is classified even when reading its body
// failed, so a 404 still names the caller's miss and a throttle carries the
// delay later requests must observe.
func (r Reader) GetJSON(
	ctx context.Context,
	rawURL string,
	out any,
	notFound error,
) error {
	res, err := r.Bytes(ctx, rawURL)
	if res != nil {
		if res.StatusCode == http.StatusNotFound && notFound != nil {
			return notFound
		}
		if res.StatusCode != http.StatusOK {
			statusErr := r.statusError(res)
			if err != nil {
				return errors.Join(statusErr, err)
			}
			return statusErr
		}
	}
	if err != nil {
		return fmt.Errorf("%s: request failed: %w", r.Name, err)
	}
	if res == nil {
		return fmt.Errorf("%s: lookup returned no response", r.Name)
	}
	if err := json.Unmarshal(res.Data, out); err != nil {
		if r.Decode != nil {
			return r.Decode(err)
		}
		return fmt.Errorf("%s: failed to decode response: %w", r.Name, err)
	}
	return nil
}

func (r Reader) statusError(res *cache.BytesResponse) error {
	statusErr := retry.AttemptFrom(res, nil).FinalError(r.Status)
	if r.Wrap != nil {
		return r.Wrap(statusErr)
	}
	return statusErr
}
