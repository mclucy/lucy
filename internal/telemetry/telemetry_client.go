package telemetry

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mclucy/lucy/log"
)

// Client is a concurrency-safe telemetry client. All state lives beneath its
// private directory. Create one client per process.
type Client struct {
	disabled  bool
	directory string
	endpoint  string
	channel   string
	version   string
	commit    string
	logger    *log.Logger
	http      *http.Client
	ownsHTTP  bool
	now       func() time.Time
	sem       chan struct{}
	uploadSem chan struct{}
}

// New validates config and builds a client. The first event or explicit
// operation initializes state lazily.
func New(config Config) (*Client, error) {
	config, err := config.withDefaults()
	if err != nil {
		return nil, err
	}
	return &Client{
		disabled:  config.Disabled,
		directory: config.Directory,
		endpoint:  config.Endpoint,
		channel:   config.Channel,
		version:   config.LucyVersion,
		commit:    config.LucyCommit,
		logger:    config.Logger,
		http:      telemetryHTTPClient(config.HTTPClient),
		ownsHTTP:  config.HTTPClient == nil,
		now:       config.Now,
		sem:       make(chan struct{}, 1),
		uploadSem: make(chan struct{}, 1),
	}, nil
}

// telemetryHTTPClient bounds every request and restricts redirects. A caller's
// client is copied, so the caller keeps its own policy.
func telemetryHTTPClient(supplied *http.Client) *http.Client {
	if supplied == nil {
		client := &http.Client{Timeout: requestTimeout, CheckRedirect: safeRedirect}
		if transport, ok := http.DefaultTransport.(*http.Transport); ok {
			client.Transport = transport.Clone()
		}
		return client
	}
	cloned := *supplied
	previous := cloned.CheckRedirect
	cloned.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if err := safeRedirect(request, via); err != nil {
			return err
		}
		if previous != nil {
			return previous(request, via)
		}
		return nil
	}
	return &cloned
}

func (c *Client) Close() error {
	if c.ownsHTTP {
		c.http.CloseIdleConnections()
	}
	return nil
}

// Enabled reports whether collection is currently allowed. An empty endpoint
// still permits durable local enqueueing.
func (c *Client) Enabled(ctx context.Context) (bool, error) {
	if c.disabled || environmentDisabled() {
		return false, nil
	}
	release, err := c.enterOperation(ctx, lockWait)
	if err != nil {
		return false, err
	}
	defer release()
	state, _, err := c.loadState(c.now())
	if err != nil {
		return false, err
	}
	enabled, _, _ := c.effective(state)
	return enabled, nil
}

// RecordEvent records one invocation observation. Callers own InvocationID.
func (c *Client) RecordEvent(ctx context.Context, event Event) (Submission, error) {
	return c.enqueue(ctx, recordTypeEvent, func(state *persistedState, _ string, now time.Time) (payloadResult, error) {
		return buildEventPayload(c, event, state, now)
	})
}

// SubmitReport records one explicitly supplied report. It sanitizes and bounds
// the body. When telemetry is off, it returns a non-error Submission whose
// Reason explains the refusal.
func (c *Client) SubmitReport(ctx context.Context, report Report) (Submission, error) {
	return c.enqueue(ctx, recordTypeReport, func(state *persistedState, id string, now time.Time) (payloadResult, error) {
		return buildReportPayload(report, state, id, now)
	})
}

// SetEnabled persists an explicit opt-in or opt-out. Disabling purges queued
// records and waits for any in-flight upload in this process or another
// cooperating process.
func (c *Client) SetEnabled(ctx context.Context, enabled bool) error {
	if !enabled {
		releaseUpload, err := c.enterUpload(ctx, -1)
		if err != nil {
			return err
		}
		defer releaseUpload()
	}
	release, err := c.enterOperation(ctx, -1)
	if err != nil {
		return err
	}
	defer release()
	now := c.now()
	state, _, err := c.loadState(now)
	if err != nil {
		if enabled || !errors.Is(err, errCorruptState) {
			return err
		}
		state = newState(now)
	}
	if enabled {
		state.optIn(now)
	} else {
		state.optOut()
	}
	if err := c.saveState(state, now); err != nil {
		return err
	}
	if !enabled {
		if err := c.purgeQueue(); err != nil {
			return err
		}
	}
	return nil
}

// ResetIdentity rotates the installation UUID and restarts the statistics
// window. Pending records keep their IDs and payloads and may be accepted
// later; they count in the new window.
func (c *Client) ResetIdentity(ctx context.Context) (Identity, error) {
	release, err := c.enterOperation(ctx, -1)
	if err != nil {
		return Identity{}, err
	}
	defer release()
	now := c.now()
	state, _, err := c.loadState(now)
	if err != nil {
		return Identity{}, err
	}
	state.resetIdentity(now)
	if err := c.saveState(state, now); err != nil {
		return Identity{}, err
	}
	return Identity{
		InstallationID: state.InstallationID,
		CreatedAt:      state.IdentityCreatedAt,
		Policy:         state.Policy,
	}, nil
}

// Stats returns a transparent snapshot.
func (c *Client) Stats(ctx context.Context) (Stats, error) {
	stats := Stats{
		Policy:             CollectionDefault,
		Endpoint:           c.endpoint,
		EndpointConfigured: c.endpoint != "",
		StateDirectory:     c.directory,
	}
	release, err := c.enterOperation(ctx, lockWait)
	if err != nil {
		return stats, err
	}
	defer release()
	state, existed, err := c.loadState(c.now())
	if err != nil {
		return stats, err
	}
	enabled, policy, reason := c.effective(state)
	stats.Enabled = enabled
	stats.Reason = reason
	stats.Policy = policy
	stats.InstallationID = state.InstallationID
	if existed {
		stats.PeriodStart = state.PeriodStart
	}
	stats.Accepted = state.Accepted
	stats.Rejected = state.Rejected
	stats.Dropped = state.Dropped
	stats.Transport = state.Transport
	stats.Queue = queueStatistics(state)
	stats.CooldownUntil = state.CooldownUntil
	stats.LastError = state.LastError
	return stats, nil
}

func (c *Client) effective(state *persistedState) (bool, CollectionPolicy, SkipReason) {
	policy := state.Policy
	if policy == "" {
		policy = CollectionDefault
	}
	if c.disabled {
		return false, policy, SkipDisabled
	}
	if environmentDisabled() {
		return false, policy, SkipEnvironment
	}
	switch {
	case policy == CollectionOptOut:
		return false, policy, SkipDisabled
	case policy == CollectionOptIn, c.channel == "alpha", c.channel == "beta":
		return true, policy, SkipNone
	}
	return false, policy, SkipDisabled
}

func (c *Client) debug(message string, fields ...any) {
	if c.logger != nil {
		c.logger.Debug(message, fields...)
	}
}

// safeRedirect keeps telemetry on the configured origin.
func safeRedirect(request *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return errors.New("telemetry: too many redirects")
	}
	if len(via) > 0 && (!strings.EqualFold(request.URL.Host, via[0].URL.Host) ||
		!strings.EqualFold(request.URL.Scheme, via[0].URL.Scheme)) {
		return errors.New("telemetry: redirect must stay on the configured origin")
	}
	if request.URL.Scheme == "https" {
		return nil
	}
	if request.URL.Scheme == "http" && isLoopbackHost(request.URL.Hostname()) {
		return nil
	}
	return errors.New("telemetry: redirect must use https outside loopback")
}
