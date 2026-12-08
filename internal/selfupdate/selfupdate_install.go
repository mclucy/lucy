package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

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

func (Archive) Note() string {
	return ""
}

func (installation BlockedArchive) Note() string {
	return fmt.Sprintf(
		"cannot write to %s: %v; install lucy in a user-writable directory",
		installation.Directory,
		installation.Problem,
	)
}

func (Homebrew) Note() string {
	return "run `brew upgrade --cask lucy`"
}

func (Nix) Note() string {
	return "upgrade the Nix profile or flake input"
}

func (Container) Note() string {
	return "pull the latest image instead"
}

func (Source) Note() string {
	return "rebuild it with `task build`, reinstall it with " +
		"`go install github.com/mclucy/lucy@latest`, or use --force"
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
	executable := opts.Executable
	if executable == "" {
		found, err := os.Executable()
		if err != nil {
			return Detection{}, fmt.Errorf("locate the lucy executable: %w", err)
		}
		executable = found
	}
	executable, err := filepath.Abs(executable)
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
		directory := filepath.Dir(executable)
		if !probe {
			detection.Installation = Archive{}
			break
		}
		if err := probeDirectory(directory); err != nil {
			detection.Installation = BlockedArchive{
				Directory: directory,
				Problem:   err,
			}
			break
		}
		detection.Installation = Archive{}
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
	return firstError(closeErr, removeErr)
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
