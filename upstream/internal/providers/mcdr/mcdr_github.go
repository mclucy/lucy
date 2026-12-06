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

// ghItem is one file or directory entry returned by GitHub's API.
type ghItem struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Sha         string `json:"sha"`
	Size        int    `json:"size"`
	URL         string `json:"url"`
	HtmlUrl     string `json:"html_url"`
	GitUrl      string `json:"git_url"`
	DownloadUrl string `json:"download_url"`
	Type        string `json:"type"` // "file", "dir", etc.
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
) (msg *ghApiMessage, items []ghItem, err error) {
	res, err := p.githubGet(ctx, apiEndpoint)
	if err != nil {
		return nil, nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf(
			"github: request failed: status %d",
			res.StatusCode,
		)
	}
	if msg := checkGitHubMessage(res.Data); msg != nil {
		return msg, nil, nil
	}
	if err := json.Unmarshal(res.Data, &items); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", errCannotDecode, err)
	}
	return nil, items, nil
}

func (p *Provider) githubGet(
	ctx context.Context,
	rawURL string,
) (*cache.BytesResponse, error) {
	p.logger.Debug("github api: GET " + rawURL)
	return p.network.CachedGetRequest(
		ctx,
		rawURL,
		cache.BytesRequestOptions{Kind: cache.KindMetadata},
	)
}

func checkGitHubMessage(data []byte) *ghApiMessage {
	var msg *ghApiMessage
	err := json.Unmarshal(data, &msg)
	if err == nil && msg != nil && msg.Message != "" {
		return msg
	}
	return nil
}
