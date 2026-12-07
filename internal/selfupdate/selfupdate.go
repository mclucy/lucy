package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/log"
)

// DefaultManifestURL is the promoted release manifest served by Cloudflare.
const DefaultManifestURL = "https://lucy.lc/latest.json"

// Doer performs one HTTP request. It is satisfied by *http.Client and by the
// cache client's uncached transport.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Options selects the executable and the release the command operates on.
type Options struct {
	// Version, Commit, and Official describe the running build.
	Version  string
	Commit   string
	Official bool
	// Force reinstalls the selected release even when it is not newer.
	Force bool
	// OnResolved runs after installation and manifest checks pass, before the
	// download starts. It receives the release that will be installed.
	OnResolved func(*Result)
	// Progress reports the archive transfer in bytes.
	Progress func(name string, read, total int64)
}

// Result reports what the manifest offered and what the command did.
type Result struct {
	CurrentVersion  string
	CurrentCommit   string
	LatestVersion   string
	LatestChannel   string
	LatestCommit    string
	UpdateAvailable bool
	Action          string
	Asset           string
	Checksum        string
	Executable      string
	ReleaseURL      string
	Notes           []string
}

// Service resolves and applies lucy releases for one platform.
type Service struct {
	doer     Doer
	logger   *log.Logger
	goos     string
	goarch   string
	lockPath string
}

// New constructs a service. logger may be nil, which records nothing.
// lockPath names the file that serializes updates across processes.
func New(doer Doer, logger *log.Logger, lockPath string) *Service {
	return &Service{
		doer:     doer,
		logger:   logger,
		goos:     runtime.GOOS,
		goarch:   runtime.GOARCH,
		lockPath: lockPath,
	}
}

// Check resolves the manifest and reports whether an update is available. It
// never writes to the installed binary.
func (s *Service) Check(ctx context.Context, opts Options) (*Result, error) {
	resolved, err := s.resolve(ctx, opts)
	if err != nil {
		return nil, err
	}
	found, err := s.detect(opts, false)
	if err != nil {
		return nil, err
	}
	result := resolved.result(opts)
	result.Action = "checked"
	result.Executable = found.Executable
	result.Notes = append(result.Notes, found.Notes()...)
	return result, nil
}

// Apply resolves the manifest and replaces the running executable when the
// release is newer, or when the caller forces a reinstall.
func (s *Service) Apply(ctx context.Context, opts Options) (*Result, error) {
	resolved, err := s.resolve(ctx, opts)
	if err != nil {
		return nil, err
	}
	result := resolved.result(opts)
	if !resolved.updateAvailable && !opts.Force {
		found, err := s.detect(opts, false)
		if err != nil {
			return nil, err
		}
		result.Action = "up-to-date"
		result.Executable = found.Executable
		result.Notes = append(result.Notes, found.Notes()...)
		return result, nil
	}
	found, err := s.detect(opts, true)
	if err != nil {
		return nil, err
	}
	if err := blocked(found.Installation, opts.Force); err != nil {
		return nil, err
	}
	result.Executable = found.Executable

	lock, err := acquireLock(s.lockPath)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := lock.Close(); closeErr != nil && s.logger != nil {
			s.logger.Warn(fmt.Errorf("self-update lock was not released: %w", closeErr))
		}
	}()

	s.logDebug("self-update started",
		"current", opts.Version,
		"latest", resolved.manifest.Version,
		"asset", resolved.file.Name,
		"executable", found.Executable,
	)
	if opts.OnResolved != nil {
		opts.OnResolved(result)
	}
	if err := s.downloadAndReplace(ctx, opts, resolved, found.Executable); err != nil {
		return nil, err
	}
	result.Action = "updated"
	s.logDebug("self-update installed",
		"previous", opts.Version,
		"version", resolved.manifest.Version,
		"executable", found.Executable,
	)
	return result, nil
}

func (s *Service) logDebug(message string, args ...any) {
	if s.logger != nil {
		s.logger.Debug(message, args...)
	}
}

func acquireLock(lockPath string) (*fsutil.FileLock, error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("prepare the update lock: %w", err)
	}
	lock, err := fsutil.TryLockFile(lockPath)
	if errors.Is(err, fsutil.ErrLocked) {
		return nil, errors.New("another lucy update is already running")
	}
	if err != nil {
		return nil, fmt.Errorf("acquire the update lock: %w", err)
	}
	return lock, nil
}

func (r *resolved) result(opts Options) *Result {
	return &Result{
		CurrentVersion:  strings.TrimSpace(opts.Version),
		CurrentCommit:   opts.Commit,
		LatestVersion:   r.manifest.Version,
		LatestChannel:   r.manifest.Channel,
		LatestCommit:    r.manifest.Commit,
		UpdateAvailable: r.updateAvailable,
		Asset:           r.file.Name,
		Checksum:        r.file.SHA256,
		ReleaseURL:      r.manifest.Release,
	}
}

// Installation names the manager that owns the running executable.
//
//sumtype:decl
type Installation interface {
	isInstallation()
	// Note tells the user how to update an installation this command cannot
	// replace.
	Note() string
}

// Archive is an official release unpacked into a directory this command may
// replace.
type Archive struct{}

// BlockedArchive is an official release in a directory the user cannot write.
type BlockedArchive struct {
	Directory string
	Problem   error
}

// Homebrew is a cask installed by Homebrew.
type Homebrew struct{}

// Nix is a binary from the Nix store.
type Nix struct{}

// Container is a binary inside a container image.
type Container struct{}

// Source is a build that no release manager installed.
type Source struct{}

func (Archive) isInstallation()        {}
func (BlockedArchive) isInstallation() {}
func (Homebrew) isInstallation()       {}
func (Nix) isInstallation()            {}
func (Container) isInstallation()      {}
func (Source) isInstallation()         {}

func (Archive) Note() string { return "" }

func (installation BlockedArchive) Note() string {
	return fmt.Sprintf(
		"cannot write to %s: %v; install lucy in a user-writable directory",
		installation.Directory,
		installation.Problem,
	)
}

func (Homebrew) Note() string  { return "run `brew upgrade --cask lucy`" }
func (Nix) Note() string       { return "upgrade the Nix profile or flake input" }
func (Container) Note() string { return "pull the latest image instead" }

func (Source) Note() string {
	return "rebuild it with `task build`, reinstall it with " +
		"`go install github.com/mclucy/lucy@latest`, or use --force"
}

// blocked reports why this command cannot replace the installation, or nil
// when it can.
func blocked(installation Installation, force bool) error {
	switch value := installation.(type) {
	case Archive:
		return nil
	case BlockedArchive:
		return fmt.Errorf("this lucy cannot replace itself; %s", value.Note())
	case Homebrew:
		return fmt.Errorf("lucy self-update is unavailable for a Homebrew installation; %s", value.Note())
	case Nix:
		return fmt.Errorf("lucy self-update is unavailable for a Nix installation; %s", value.Note())
	case Container:
		return fmt.Errorf("lucy self-update is unavailable for a container installation; %s", value.Note())
	case Source:
		if !force {
			return fmt.Errorf("this lucy cannot replace itself; %s", value.Note())
		}
	}
	return nil
}

// Detection reports the running executable and the installation that owns it.
type Detection struct {
	Executable   string
	Installation Installation
}

// Notes reports the update guidance for an installation this command cannot
// replace.
func (d Detection) Notes() []string {
	if note := d.Installation.Note(); note != "" {
		return []string{note}
	}
	return nil
}

func (s *Service) detect(opts Options, probe bool) (Detection, error) {
	executable, err := os.Executable()
	if err != nil {
		return Detection{}, fmt.Errorf("locate the lucy executable: %w", err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return Detection{}, fmt.Errorf("resolve the lucy executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	path := filepath.ToSlash(executable)
	detection := Detection{Executable: executable}
	switch {
	case strings.Contains(path, "/Caskroom/lucy/"), strings.Contains(path, "/Cellar/lucy/"):
		detection.Installation = Homebrew{}
	case strings.HasPrefix(path, "/nix/store/"):
		detection.Installation = Nix{}
	case inContainer():
		detection.Installation = Container{}
	case !opts.Official:
		detection.Installation = Source{}
	default:
		detection.Installation = Archive{}
		if !probe {
			break
		}
		directory := filepath.Dir(executable)
		if err := probeDirectory(directory); err != nil {
			detection.Installation = BlockedArchive{Directory: directory, Problem: err}
		}
	}
	return detection, nil
}

func inContainer() bool {
	for _, path := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func probeDirectory(dir string) error {
	file, err := os.CreateTemp(dir, ".lucy-update-probe-*")
	if err != nil {
		return err
	}
	name := file.Name()
	closeErr := file.Close()
	removeErr := os.Remove(name)
	if closeErr != nil {
		return closeErr
	}
	return removeErr
}
