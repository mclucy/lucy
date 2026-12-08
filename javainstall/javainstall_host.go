package javainstall

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mclucy/lucy/cache"
	"github.com/mclucy/lucy/log"
)

// probeTimeout bounds a read-only package manager query. A query that exceeds
// it counts as a missing package.
const probeTimeout = 30 * time.Second

// command is one process invocation. args[0] names the executable.
type command struct {
	args              []string
	env               []string
	stdin             io.Reader
	stdout            io.Writer
	stderr            io.Writer
	interruptOnCancel bool
}

func runCommand(ctx context.Context, invoked command) error {
	if len(invoked.args) == 0 {
		return errors.New("empty command")
	}
	process := exec.CommandContext(ctx, invoked.args[0], invoked.args[1:]...)
	process.Env = invoked.env
	process.Stdin = invoked.stdin
	process.Stdout = invoked.stdout
	process.Stderr = invoked.stderr
	if invoked.interruptOnCancel {
		process.Cancel = func() error {
			if process.Process == nil {
				return os.ErrProcessDone
			}
			return interruptCommand(process.Process)
		}
		// WaitDelay stays zero on purpose: killing the process before it
		// exits would orphan the child the interrupt mode exists to wait for.
	}
	err := process.Run()
	if err == nil {
		return nil
	}
	ctxErr := ctx.Err()
	if ctxErr != nil && !errors.Is(err, ctxErr) {
		err = fmt.Errorf("%w: %w", err, ctxErr)
	}
	if invoked.interruptOnCancel && commandExitUnconfirmed(process.ProcessState, ctxErr != nil) {
		return fmt.Errorf("%w: %w", errChildUnconfirmed, err)
	}
	return err
}

func readSystemRelease() (map[string]string, error) {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		fields[key] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return fields, nil
}

func detectMusl() bool {
	if _, err := os.Stat("/etc/alpine-release"); err == nil {
		return true
	}
	for _, pattern := range []string{"/lib/ld-musl-*.so.1", "/usr/lib/ld-musl-*.so.1", "/lib64/ld-musl-*.so.1"} {
		if matches, _ := filepath.Glob(pattern); len(matches) > 0 {
			return true
		}
	}
	return false
}

// Host is the boundary for Java provisioning. It finds executables, runs
// read-only probes, names the managed runtime directory, reads system release
// and elevation facts, and reaches the network through the supplied cache
// client. A Host must not be copied after use.
type Host struct {
	network *cache.Client
	logger  *log.Logger
	goos    string
	goarch  string
	managed string

	releaseOnce sync.Once
	release     map[string]string
	muslOnce    sync.Once
	musl        bool
	rootOnce    sync.Once
	root        bool
}

// NewHost returns the host boundary for one invocation. network carries the
// invocation's HTTP transport and cache, logger records planning decisions,
// and managedRoot is the directory that holds downloaded Java runtimes; the
// caller that owns the machine root supplies it.
func NewHost(network *cache.Client, logger *log.Logger, managedRoot string) *Host {
	return &Host{
		network: network,
		logger:  logger,
		goos:    runtime.GOOS,
		goarch:  runtime.GOARCH,
		managed: managedRoot,
	}
}

func (h *Host) managedRoot() (string, error) {
	if h.managed == "" {
		return "", errors.New("managed Java root is unavailable")
	}
	return h.managed, nil
}

// systemRelease returns the fields of /etc/os-release. An absent file yields
// an empty map.
func (h *Host) systemRelease() map[string]string {
	h.releaseOnce.Do(func() {
		release, err := readSystemRelease()
		if err != nil {
			h.logger.Debug("read os-release failed", "reason", err)
		}
		if release == nil {
			release = map[string]string{}
		}
		h.release = release
	})
	return h.release
}

func (h *Host) usesMusl() bool {
	h.muslOnce.Do(func() { h.musl = detectMusl() })
	return h.musl
}

func (h *Host) isRoot() bool {
	h.rootOnce.Do(func() { h.root = os.Geteuid() == 0 })
	return h.root
}

// rootAvailable reports whether a step that needs root can run. A
// non-interactive invocation never elevates.
func (h *Host) rootAvailable(interactive bool) bool {
	if root := h.isRoot(); root || !interactive {
		return root
	}
	_, err := exec.LookPath("sudo")
	return err == nil
}

// rowAvailable reports whether the row's platform and tools are present.
func (h *Host) rowAvailable(row methodRow) bool {
	if len(row.goos) > 0 && !slices.Contains(row.goos, h.goos) {
		return false
	}
	for _, tool := range row.tools {
		if _, err := exec.LookPath(tool); err != nil {
			return false
		}
	}
	return true
}

// systemProbe runs a read-only package manager query with a bounded wait.
func (h *Host) systemProbe(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, errors.New("empty system probe")
	}
	return h.probe(ctx, probeTimeout, nil, args[0], args[1:]...)
}

// probe runs one read-only command with a bounded wait. A nil environment
// uses the supplied system environment.
func (h *Host) probe(
	ctx context.Context,
	wait time.Duration,
	environment []string,
	name string,
	args ...string,
) ([]byte, error) {
	probeCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, err
	}
	if environment == nil {
		environment = os.Environ()
	}
	var stdout, stderr bytes.Buffer
	err = runCommand(probeCtx, command{
		args:   append([]string{path}, args...),
		env:    environment,
		stdout: &stdout,
		stderr: &stderr,
	})
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		line := strings.Join(append([]string{name}, args...), " ")
		if detail == "" {
			return stdout.Bytes(), fmt.Errorf("%s: %w", line, err)
		}
		return stdout.Bytes(), fmt.Errorf("%s: %w: %s", line, err, detail)
	}
	return stdout.Bytes(), nil
}

func (h *Host) fetchMetadata(ctx context.Context, address string, ttl time.Duration) ([]byte, error) {
	return h.network.CachedGetBytes(ctx, address, cache.BytesRequestOptions{
		Kind: cache.KindMetadata,
		TTL:  ttl,
	})
}

func (h *Host) request(ctx context.Context, address string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	return h.network.Do(request)
}
