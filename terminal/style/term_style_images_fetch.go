package style

import (
	"context"
	"encoding/base64"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mclucy/lucy/internal/netguard"
)

const (
	remoteImageLimit   = 8
	remoteImageBytes   = 4 << 20
	remoteImagesTotal  = 12 << 20
	remoteImageTimeout = 8 * time.Second
	remoteImageBudget  = 15 * time.Second
)

var (
	htmlImageSrcAttr = regexp.MustCompile(`(?i)(<img[^>]+?src=["'])(https://[^"']+)(["'])`)
	markdownImageSrc = regexp.MustCompile(`!\[([^\]]*)\]\((https://[^)\s]+)(\s+"[^"]*")?\)`)
)

// inlineRemoteImages replaces inline Markdown images and HTML image sources
// with embedded data URIs fetched through a guarded client. Images that cannot
// be fetched stay as URLs, and the renderer never loads them.
func inlineRemoteImages(markdown string) string {
	ctx, cancel := context.WithTimeout(context.Background(), remoteImageBudget)
	defer cancel()
	fetcher := &remoteImageFetcher{
		ctx:    ctx,
		client: netguard.NewClient(remoteImageTimeout),
		cache:  make(map[string]string),
	}
	return inlineRemoteImagesWith(markdown, fetcher.dataURI)
}

func inlineRemoteImagesWith(markdown string, inline func(string) (string, bool)) string {
	markdown = htmlImageSrcAttr.ReplaceAllStringFunc(markdown, func(match string) string {
		parts := htmlImageSrcAttr.FindStringSubmatch(match)
		if parts == nil {
			return match
		}
		data, ok := inline(html.UnescapeString(parts[2]))
		if !ok {
			return match
		}
		return parts[1] + data + parts[3]
	})
	return markdownImageSrc.ReplaceAllStringFunc(markdown, func(match string) string {
		parts := markdownImageSrc.FindStringSubmatch(match)
		if parts == nil {
			return match
		}
		data, ok := inline(html.UnescapeString(parts[2]))
		if !ok {
			return match
		}
		return "![" + parts[1] + "](" + data + parts[3] + ")"
	})
}

type remoteImageFetcher struct {
	ctx    context.Context
	client *http.Client
	cache  map[string]string
	tried  int
	bytes  int
}

func (f *remoteImageFetcher) dataURI(raw string) (string, bool) {
	if cached, ok := f.cache[raw]; ok {
		return cached, cached != ""
	}
	data, ok := f.fetch(raw)
	if !ok {
		f.cache[raw] = ""
		return "", false
	}
	f.cache[raw] = data
	return data, true
}

func (f *remoteImageFetcher) fetch(raw string) (string, bool) {
	if f.tried >= remoteImageLimit || f.bytes >= remoteImagesTotal {
		return "", false
	}
	f.tried++
	parsed, err := url.Parse(raw)
	if err != nil || strings.ToLower(parsed.Scheme) != "https" || parsed.User != nil {
		return "", false
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return "", false
	}
	request, err := http.NewRequestWithContext(f.ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", false
	}
	response, err := f.client.Do(request)
	if err != nil {
		return "", false
	}
	defer response.Body.Close() //nolint:errcheck
	if response.StatusCode != http.StatusOK {
		return "", false
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "image/") {
		return "", false
	}
	remaining := min(remoteImageBytes, remoteImagesTotal-f.bytes)
	if response.ContentLength > int64(remaining) {
		return "", false
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, int64(remaining)+1))
	if err != nil || len(body) == 0 || len(body) > remaining {
		return "", false
	}
	f.bytes += len(body)
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(body), true
}
