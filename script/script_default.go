package script

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fileidentity"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/receipt"
	"github.com/mclucy/lucy/workspace"
	"github.com/mclucy/lucy/workspace/discovery"
)

func defaultPlan(root string, locked *document.Lock, java javaruntime.Runtime) (*Plan, error) {
	launch := bootstrap.LaunchFor(locked.Server.Bootstrap)
	if launch == (bootstrap.Launch{}) {
		return nil, fmt.Errorf("unsupported bootstrap method %q", locked.Server.Bootstrap)
	}
	dir, err := launchDirectory(root, locked.Server.Directory)
	if err != nil {
		return nil, fmt.Errorf("locate installed server: %w; run `lucy install`", err)
	}
	if locked.MCDR != nil {
		return mcdrPlan(root, locked.MCDR.Directory, dir)
	}
	if launch.Script != "" {
		err := launchFile(dir, launch.Script)
		if err == nil {
			if runtime.GOOS == "windows" {
				return shellPlan(dir, launch.Command)
			}
			return shLauncher(dir, launch.Script), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	jar, err := installedJar(root, dir, locked, launch.Jar)
	if err != nil {
		return nil, fmt.Errorf(
			"locate %s launcher %q: %w; run `lucy install`",
			locked.Server.Product,
			cmp.Or(launch.Script, launch.Jar),
			err,
		)
	}
	// Java expands arguments beginning with @ as argument files.
	if strings.HasPrefix(jar, "@") || strings.HasPrefix(jar, "-") {
		jar = "." + string(filepath.Separator) + jar
	}
	return &Plan{
		Executable: java.Executable,
		Args:       []string{"-jar", jar, "nogui"},
		Directory:  dir,
	}, nil
}

func launchDirectory(root, relative string) (string, error) {
	relative = filepath.FromSlash(relative)
	if err := workspacewrite.SafePath(root, relative); err != nil {
		return "", err
	}
	dir := filepath.Join(root, relative)
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return dir, nil
}

func launchFile(dir, name string) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return fmt.Errorf("invalid launcher filename %q", name)
	}
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	return nil
}

func shLauncher(dir, script string) *Plan {
	return &Plan{Executable: "/bin/sh", Args: []string{script}, Directory: dir}
}

// A bootstrap-owned direct launcher is the unchanged core artifact. An
// adopted directory can also contain an unrelated server.jar.
func managedCoreJar(root string, locked *document.Lock, jar string) (bool, error) {
	current, err := receipt.Read(root)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	relative := filepath.ToSlash(filepath.Join(locked.Server.Directory, jar))
	for _, entry := range current.Entries {
		if entry.Path != relative || entry.Origin != (receipt.Bootstrap{}) {
			continue
		}
		if digest := locked.Server.Hashes["sha256"]; digest != "" {
			if !strings.EqualFold(entry.SHA256, digest) {
				return false, nil
			}
		} else {
			if current.BootstrapFingerprint == "" {
				return false, nil
			}
			expected, err := receipt.BootstrapFingerprint(locked)
			if err != nil || current.BootstrapFingerprint != expected {
				return false, err
			}
		}
		var memo *fileidentity.Memo
		file, err := memo.ObservePath(filepath.Join(root, filepath.FromSlash(relative)), nil)
		return file.Regular && file.Hashes["sha256"] == entry.SHA256, err
	}
	return false, nil
}

func installedJar(root, dir string, locked *document.Lock, jar string) (string, error) {
	server := &locked.Server
	if jar == "server.jar" {
		if managed, err := managedCoreJar(root, locked, jar); err != nil || managed {
			return jar, err
		}
	} else if jar != "" {
		if err := launchFile(dir, jar); !errors.Is(err, os.ErrNotExist) {
			return jar, err
		}
	}

	// Adoption leaves renamed launchers in place. Only accept an entry point
	// proved by discovery for the locked runtime, never a jar from a glob.
	observed := discovery.Discover(dir)
	if err := observed.Select(discovery.DeclarationRequest{Expectation: discovery.Expectation{
		Product:     server.Product,
		Minecraft:   server.Minecraft,
		CoreVersion: server.CoreVersion,
	}}); err != nil {
		return "", err
	}
	var name string
	for entry := range observed.Selected().Installation.EntryPoints() {
		if filepath.Dir(entry.Path) != dir || !strings.EqualFold(filepath.Ext(entry.Path), ".jar") {
			continue
		}
		// A Forge shim can be a Java version check, not a standalone server.
		if jar == "" && strings.HasSuffix(entry.Path, "-shim.jar") {
			continue
		}
		if name != "" {
			return "", fmt.Errorf("multiple launcher jars in %s", dir)
		}
		name = filepath.Base(entry.Path)
	}
	if name == "" {
		return "", fmt.Errorf("no standalone launcher jar in %s", dir)
	}
	return name, launchFile(dir, name)
}

func mcdrPlan(root, relative, serverDir string) (*Plan, error) {
	dir, err := launchDirectory(root, relative)
	if err != nil {
		return nil, fmt.Errorf("locate MCDReforged wrapper: %w", err)
	}
	if err := launchFile(dir, "config.yml"); err != nil {
		return nil, fmt.Errorf("locate MCDReforged configuration: %w", err)
	}
	if filepath.Clean(workspace.ServerDirectory(dir)) != serverDir {
		return nil, fmt.Errorf("MCDReforged working_directory in %s does not match the locked server directory %s",
			filepath.Join(dir, "config.yml"), serverDir)
	}
	if runtime.GOOS != "windows" {
		const launcher = "run-mcdr.sh"
		err := launchFile(dir, launcher)
		if err == nil {
			return shLauncher(dir, launcher), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	// An adopted wrapper need not include Lucy's POSIX launcher.
	executable, err := exec.LookPath("mcdreforged")
	if err != nil {
		return nil, fmt.Errorf("locate MCDReforged on PATH: %w", err)
	}
	if !filepath.IsAbs(executable) {
		return nil, fmt.Errorf("MCDReforged must have an absolute path, got %q", executable)
	}
	return &Plan{Executable: executable, Args: []string{}, Directory: dir}, nil
}
