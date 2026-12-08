package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"

	"github.com/mclucy/lucy/artifact"
	serverpkg "github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
)

// ErrInstallerUnsupported reports an identified installer whose native method
// this package cannot execute yet.
var ErrInstallerUnsupported = errors.New("installer execution is not supported")

// installerMethods maps an installer tool to the bootstrap method that runs
// its native entry point.
var installerMethods = map[artifact.InstallerKind]serverpkg.BootstrapMethod{
	artifact.InstallerForge:    serverpkg.BootstrapMethodForge,
	artifact.InstallerNeoForge: serverpkg.BootstrapMethodForge,
}

// installerArguments returns the native entry-point arguments declared by the
// bootstrap method of kind.
func installerArguments(kind artifact.InstallerKind) ([]string, bool) {
	method, ok := installerMethods[kind]
	if !ok {
		return nil, false
	}
	args := bootstrapMethods[method].installer
	return args, args != nil
}

// InstallerSupported reports whether RunInstaller can execute kind natively.
// Callers use it before selecting Java for an installer they cannot run.
func InstallerSupported(kind artifact.InstallerKind) bool {
	_, ok := installerArguments(kind)
	return ok
}

// RunInstaller executes an identified installer with its native entry point
// in root. It requires a Java executable for every supported installer.
func RunInstaller(
	ctx context.Context,
	root string,
	installer artifact.Installer,
	java string,
	output io.Writer,
) error {
	args, ok := installerArguments(installer.Kind)
	if !ok {
		return fmt.Errorf("%w: %s", ErrInstallerUnsupported, installer.Kind)
	}
	if err := requireJava(java, fmt.Sprintf("%s installer", installer.Kind)); err != nil {
		return err
	}
	command := append([]string{"-jar", installer.FilePath}, args...)
	cmd := exec.CommandContext(ctx, java, command...)
	cmd.Dir = root
	if err := runLockedProcess(cmd, output); err != nil {
		return fmt.Errorf("%s installer: %w", installer.Kind, err)
	}
	return nil
}

// nativeInstallerJava is the Java major version a Forge-family native
// installer needs. It does not depend on the Minecraft version the installer
// provisions.
const nativeInstallerJava = 17

// InstallerJavaAdvisory returns the Java major version an installer for the
// given Minecraft version needs. A version whose release line is unknown
// answers the native installer's own minimum.
func InstallerJavaAdvisory(installer artifact.Installer) int {
	parsed, err := versionpkg.ParseVersion(
		installer.Minecraft,
		versionpkg.DialectMinecraft,
	)
	if err != nil {
		return nativeInstallerJava
	}
	minecraft, ok := parsed.(*versionpkg.MinecraftVersion)
	if !ok || minecraft.Post26 {
		// A snapshot or a year-scheme release names no line this table
		// covers, so only the installer's own minimum is known.
		return nativeInstallerJava
	}
	switch {
	case minecraft.Year == 1 &&
		(minecraft.Update > 20 || minecraft.Update == 20 && minecraft.Hotfix >= 5):
		return 21
	case minecraft.Year == 1 && minecraft.Update >= 18:
		return 17
	case minecraft.Year == 1 && minecraft.Update >= 17:
		return 16
	default:
		return 8
	}
}
