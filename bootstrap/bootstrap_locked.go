package bootstrap

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/linkmode"
	serverpkg "github.com/mclucy/lucy/server"
)

// PrepareLocked builds the server tree of a locked server in stage. inputs
// holds the local file of each locked input at the same index; an embedded
// input has an empty entry because it is extracted from the installer. link
// selects how the core and the inputs share content with their store copies.
// java is the Java executable for the bootstrap steps that run Java; it may be
// empty when no runtime is installed, and only those steps fail then.
// progress reports bounded stages such as the Forge processor count.
func PrepareLocked(
	ctx context.Context,
	stage string,
	server document.LockedServer,
	corePath string,
	inputs []string,
	link linkmode.Mode,
	java string,
	output io.Writer,
	progress Progress,
) error {
	for _, part := range []string{server.Minecraft.String(), server.CoreVersion.String()} {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "/\\") {
			return fmt.Errorf("invalid locked server version %q", part)
		}
	}
	if err := document.SafeRelativePath(server.Directory); err != nil {
		return err
	}
	root := filepath.Join(stage, server.Directory)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	if len(inputs) != len(server.Inputs) {
		return fmt.Errorf("got %d input files for %d locked inputs", len(inputs), len(server.Inputs))
	}
	placed, err := inputPaths(server)
	if err != nil {
		return err
	}
	var installer *zip.ReadCloser
	if server.Bootstrap == serverpkg.BootstrapMethodForge {
		installer, err = zip.OpenReader(corePath)
		if err != nil {
			return err
		}
		defer installer.Close()
	}
	for i, input := range server.Inputs {
		dst := filepath.Join(root, filepath.FromSlash(placed[i]))
		if input.Embedded != "" {
			if installer == nil {
				return fmt.Errorf("embedded input requires an installer")
			}
			if err := extractLockedEntry(&installer.Reader, input.Embedded, dst); err != nil {
				return err
			}
			continue
		}
		if inputs[i] == "" {
			return fmt.Errorf("missing locked bootstrap input %s", input.ProjectID)
		}
		if err := placeArtifact(inputs[i], dst, link); err != nil {
			return err
		}
	}
	switch server.Bootstrap {
	case serverpkg.BootstrapMethodVanilla:
		return placeArtifact(corePath, filepath.Join(root, "server.jar"), link)
	case serverpkg.BootstrapMethodPaperclip:
		return preparePaperclip(ctx, root, corePath, link, java, output)
	case serverpkg.BootstrapMethodFabric:
		return prepareFabric(root, server, corePath, link)
	case serverpkg.BootstrapMethodQuilt:
		return prepareQuilt(root, server, corePath, link)
	case serverpkg.BootstrapMethodForge:
		return prepareForgeInstaller(ctx, root, server, corePath, &installer.Reader, java, output, progress)
	default:
		return fmt.Errorf("unsupported bootstrap method %q", server.Bootstrap)
	}
}

// placeArtifact places a stored artifact in the server tree. Methods only read
// placed artifacts, so a hardlink mode may share the store inode.
func placeArtifact(src, dst string, link linkmode.Mode) error {
	return fsutil.Materialize(src, dst, link.Perm(0o644), link)
}

func extractLockedEntry(z *zip.Reader, name, dst string) error {
	for _, f := range z.File {
		if f.Name != name {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return errors.Join(err, r.Close())
		}
		out, err := os.Create(dst)
		if err != nil {
			return errors.Join(err, r.Close())
		}
		_, err = io.Copy(out, r)
		if err != nil {
			return errors.Join(err, r.Close(), out.Close())
		}
		return errors.Join(r.Close(), out.Close())
	}
	return fmt.Errorf("missing pinned installer entry %s", name)
}

// runLockedProcess streams a subprocess's combined output to output, which
// already retains the evidence the failure report needs. An output that marks
// sections also records the command line that introduced the run.
func runLockedProcess(cmd *exec.Cmd, output io.Writer) error {
	if output == nil {
		output = io.Discard
	}
	if marker, ok := output.(interface{ Section(label string) }); ok {
		marker.Section(cmd.String())
	}
	cmd.Stdout = output
	cmd.Stderr = output
	return cmd.Run()
}

// ErrNoJava reports a bootstrap step that runs Java when no Java runtime is
// installed.
var ErrNoJava = errors.New("no Java runtime is installed")

func requireJava(java, step string) error {
	if java == "" {
		return fmt.Errorf("%s needs a Java runtime: %w", step, ErrNoJava)
	}
	return nil
}
