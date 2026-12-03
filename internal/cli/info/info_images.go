package info

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"syscall"
	"time"

	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/terminal/style"
)

const (
	infoImageLimit     = 8
	infoImageWorkers   = 4
	infoImageBytes     = 4 << 20
	infoImageTimeout   = 5 * time.Second
	infoImageRedirects = 3
	// Some image hosts refuse the default Go user agent.
	infoImageUserAgent = "lucy (+https://github.com/mclucy/lucy)"
)

// infoImageReserved holds special-purpose ranges that IsGlobalUnicast and
// IsPrivate accept, including IPv6 prefixes that embed IPv4 addresses.
var infoImageReserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
}

// infoEmbedImages replaces the remote images of the descriptions with data
// URIs. The Markdown renderer cannot restrict where it connects, so Lucy
// fetches the images itself. Images that cannot be fetched render as links.
func infoEmbedImages(ctx context.Context, logger *log.Logger, entries []infoEntry) {
	var sources []string
	seen := make(map[string]bool)
	for _, entry := range entries {
		for _, source := range style.RemoteImageURLs(entry.Description) {
			if !seen[source] && len(sources) < infoImageLimit {
				seen[source] = true
				sources = append(sources, source)
			}
		}
	}
	if len(sources) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, infoImageTimeout)
	defer cancel()
	client := infoImageClient()
	bodies := make([][]byte, len(sources))
	failures := make([]error, len(sources))
	slots := make(chan struct{}, infoImageWorkers)
	var group sync.WaitGroup
	for i, source := range sources {
		group.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			bodies[i], failures[i] = infoFetchImage(ctx, client, source)
		})
	}
	group.Wait()

	// Decoding is sequential, so only one decoded image is in memory at a time.
	embedded := make(map[string]string, len(sources))
	for i, source := range sources {
		data, err := "", failures[i]
		if err == nil {
			data, err = style.ImageDataURI(bodies[i])
		}
		if err != nil {
			logger.Debug("description image skipped", "url", source, "reason", err)
			continue
		}
		embedded[source] = data
	}
	for i := range entries {
		entries[i].Description = style.EmbedImages(entries[i].Description, embedded)
	}
}

func infoFetchImage(ctx context.Context, client *http.Client, source string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", infoImageUserAgent)
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close() //nolint:errcheck
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %s", response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, infoImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > infoImageBytes {
		return nil, fmt.Errorf("image exceeds %d bytes", infoImageBytes)
	}
	return body, nil
}

// infoImageClient connects only to public addresses. The dialer checks each
// resolved address, so a DNS answer cannot point the request at the local
// network. The client uses no proxy, because the check would then see the
// proxy address.
func infoImageClient() *http.Client {
	dialer := &net.Dialer{Control: infoImageDialControl}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:       dialer.DialContext,
			ForceAttemptHTTP2: true,
		},
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= infoImageRedirects {
				return errors.New("too many redirects")
			}
			if request.URL.Scheme != "https" {
				return errors.New("redirect leaves HTTPS")
			}
			return nil
		},
	}
}

func infoImageDialControl(_, address string, _ syscall.RawConn) error {
	addressPort, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if !infoImagePublic(addressPort.Addr()) {
		return fmt.Errorf("address %s is not public", addressPort.Addr())
	}
	return nil
}

func infoImagePublic(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsGlobalUnicast() || address.IsPrivate() {
		return false
	}
	for _, prefix := range infoImageReserved {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}
