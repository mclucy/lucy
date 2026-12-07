// Package telemetry implements Lucy's opt-out usage telemetry client.
//
// The client owns a private, per-user state directory. It records bounded,
// typed event records and explicit reports into a durable local queue, and
// uploads them only when the caller invokes Flush. It reads only its own state
// directory and keeps process arguments, environment variables, logs, and
// arbitrary host data out of collected records.
//
// Telemetry is enabled by default for pre-release channels (alpha and beta).
// DO_NOT_TRACK=1 forces it off for a process. Persisted choices override the
// channel default. Disabling purges queued records without rotating the
// installation identity; resetting the identity keeps queued records.
//
// Every error is telemetry-local. A CLI must ignore it.
package telemetry

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mclucy/lucy/internal/appdata"
	"github.com/mclucy/lucy/log"
)

// EnvironmentVariable forces telemetry off for one process when set to 1.
const EnvironmentVariable = "DO_NOT_TRACK"

// SchemaVersion is the wire and local-state schema version.
const SchemaVersion = 1

// DefaultEndpoint is the public Lucy telemetry ingestion endpoint. Builds may
// override it with a linker flag for a separate deployment.
var DefaultEndpoint = "https://telemetry.lucy.lc"

const (
	stateDirectoryName = "telemetry"
	defaultChannel     = "alpha"

	maxQueuedRecords     = 512
	maxQueuedBytes       = 4 << 20
	maxReportBodyBytes   = 64 << 10
	maxRecordsPerRequest = 50
	maxRequestBytes      = 256 << 10
	maxRecordBytes       = 64 << 10
	maxAcceptedIDHistory = 2048
	maxRecordAge         = 7 * 24 * time.Hour
	healthTimeout        = 2 * time.Second
	requestTimeout       = 5 * time.Second
	maxAttempts          = 3
	retryBackoff         = 250 * time.Millisecond
	cooldown             = 10 * time.Minute
	lockWait             = 2 * time.Second
	maxBatches           = 4
	flushTimeout         = 15 * time.Second
	enqueueLockWait      = 250 * time.Millisecond
	truncationMarker     = "\n[truncated]"
)

// Config configures a Client. Directory, Endpoint, and Channel default to the
// platform user data directory, DefaultEndpoint, and alpha. Endpoint must use
// HTTPS unless it points at a loopback host, which keeps tests hermetic.
type Config struct {
	Disabled    bool
	Directory   string
	Endpoint    string
	Channel     string
	LucyVersion string
	LucyCommit  string
	Logger      *log.Logger
	HTTPClient  *http.Client
	Now         func() time.Time
}

func (config Config) withDefaults() (Config, error) {
	if config.Now == nil {
		config.Now = time.Now
	}
	if strings.TrimSpace(config.Directory) == "" {
		root, err := appdata.Root()
		if err != nil {
			return Config{}, fmt.Errorf("telemetry: locate state directory: %w", err)
		}
		config.Directory = filepath.Join(root, stateDirectoryName)
	}
	config.Directory = filepath.Clean(config.Directory)
	config.Channel = strings.ToLower(strings.TrimSpace(config.Channel))
	if config.Channel == "" {
		config.Channel = defaultChannel
	}
	if !validToken(config.Channel, 32, "-_.") {
		return Config{}, fmt.Errorf("telemetry: invalid channel %q", config.Channel)
	}
	config.LucyVersion = sanitizeVersion(config.LucyVersion)
	config.LucyCommit = sanitizeCommit(config.LucyCommit)
	endpoint := strings.TrimSpace(config.Endpoint)
	if endpoint == "" {
		endpoint = strings.TrimSpace(DefaultEndpoint)
	}
	normalized, err := normalizeEndpoint(endpoint)
	if err != nil {
		return Config{}, err
	}
	config.Endpoint = normalized
	return config, nil
}

func normalizeEndpoint(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("telemetry: invalid endpoint: %w", err)
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return "", errors.New("telemetry: endpoint must use https")
	}
	if parsed.Host == "" {
		return "", errors.New("telemetry: endpoint has no host")
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return "", errors.New("telemetry: endpoint must use https outside loopback")
	}
	if parsed.User != nil {
		return "", errors.New("telemetry: endpoint must not contain credentials")
	}
	if parsed.Opaque != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", errors.New("telemetry: endpoint must not contain a query or fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address := net.ParseIP(host)
	return address != nil && address.IsLoopback()
}

func environmentDisabled() bool {
	return os.Getenv(EnvironmentVariable) == "1"
}

func sanitizeVersion(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	trimmed := raw
	if len(trimmed) > 128 {
		trimmed = trimmed[:128]
	}
	var builder strings.Builder
	for _, character := range trimmed {
		switch {
		case character >= 'a' && character <= 'z':
		case character >= 'A' && character <= 'Z':
		case character >= '0' && character <= '9':
		case strings.ContainsRune("._+-", character):
		default:
			return sanitizeIdentifier(raw, "-_.:", 64)
		}
		builder.WriteRune(character)
		if builder.Len() >= 64 {
			break
		}
	}
	return builder.String()
}

func sanitizeCommit(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if len(raw) < 7 || len(raw) > 40 {
		return ""
	}
	for _, character := range raw {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return ""
		}
	}
	return raw
}
