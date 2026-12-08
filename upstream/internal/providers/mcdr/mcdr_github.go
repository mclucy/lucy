package mcdr

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"github.com/mclucy/lucy/cache"
)

var errCannotDecode = errors.New("failed to decode GitHub API response")

// ghItem is one file entry returned by GitHub's contents API.
type ghItem struct {
	Name string `json:"name"`
}

// ghApiMessage is GitHub's API error envelope.
type ghApiMessage struct {
	Message string `json:"message"`
}

// getDirectoryFromGitHub lists one GitHub contents directory. A non-OK
// response is an error; an API error envelope is returned as msg.
func (p *Provider) getDirectoryFromGitHub(
	ctx context.Context,
	apiEndpoint string,
) (*ghApiMessage, []ghItem, error) {
	p.logger.Debug("github api: GET " + apiEndpoint)
	res, err := p.network.CachedGetRequest(
		ctx,
		apiEndpoint,
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
	if err != nil {
		return nil, nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf(
			"github: request failed: status %d",
			res.StatusCode,
		)
	}
	var msg *ghApiMessage
	if json.Unmarshal(res.Data, &msg) == nil && msg != nil && msg.Message != "" {
		return msg, nil, nil
	}
	var items []ghItem
	if err := json.Unmarshal(res.Data, &items); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errCannotDecode, err)
	}
	return nil, items, nil
}
