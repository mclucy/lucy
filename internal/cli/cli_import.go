package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/operation"
	"github.com/mclucy/lucy/workspace/discovery"
	"github.com/spf13/cobra"
)

const (
	flagImportDirectoryName = "directory"
	flagImportSHA256Name    = "sha256"
)

// importArchiveSuffixes are removed from a source basename before it becomes
// a directory name.
var importArchiveSuffixes = []string{".mrpack", ".tar.gz", ".zip"}

func NewImportCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import <source>",
		Short: help.ImportShort,
		Args:  cobra.ExactArgs(1),
		Long: "Create a workspace from a server archive, a direct archive URL, or a " +
			"modpack on Modrinth or CurseForge. Modpacks are named by identifier " +
			"(modrinth:<slug>[@<version>], curseforge:<slug-or-id>[@<file-id>]) or by " +
			"project page URL. CurseForge sources need a CurseForge API key in the " +
			"curseforge.api_key setting.",
		Example: "  lucy import ./server-pack.zip\n" +
			"  lucy import https://example.com/packs/server.mrpack\n" +
			"  lucy import modrinth:all-the-mods\n" +
			"  lucy import modrinth:all-the-mods@1.2.0\n" +
			"  lucy import https://modrinth.com/modpack/all-the-mods/version/1.2.0\n" +
			"  lucy import curseforge:all-the-mods@4567890\n" +
			"  lucy import https://www.curseforge.com/minecraft/modpacks/all-the-mods/files/4567890\n",
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionImport(cmd, inv, apps, args[0])
		},
	}
	RegisterResult[operation.ImportResult](contracts, cmd)
	cmd.Flags().StringP(
		flagImportDirectoryName,
		"d",
		"",
		"Directory to create the workspace in (default: the current directory when empty, otherwise a directory named after the source)",
	)
	cmd.Flags().String(
		flagInitNameName,
		"",
		"Server name to record (default: the target directory name)",
	)
	cmd.Flags().String(
		flagInitMCDRVersionName,
		"",
		"MCDReforged version to record",
	)
	cmd.Flags().String(
		flagImportSHA256Name,
		"",
		"Expected SHA-256 of the source archive, as 64 hexadecimal characters",
	)
	cmd.Flags().String(
		flagInitCoreName,
		"",
		"Expect this server product; no match fails and lists the observed runtimes",
	)
	cmd.Flags().String(
		flagInitCoreVersionName,
		"",
		"Expect this exact server product version",
	)
	cmd.Flags().String(
		flagInitMinecraftName,
		"",
		"Expect this exact Minecraft version",
	)
	return cmd
}

func actionImport(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	source string,
) error {
	ctx := cmd.Context()
	opts, err := importOptions(cmd, inv, source)
	if err != nil {
		return err
	}
	return importWorkspace(ctx, cmd, inv, apps, opts)
}

// importOptions turns the command line into operation options. Local sources
// resolve against the invocation directory; URLs and remote modpack references
// (modrinth:, curseforge:, or project page URLs) pass through unchanged.
func importOptions(
	cmd *cobra.Command,
	inv *Invocation,
	source string,
) (operation.ImportOptions, error) {
	parsed, err := operation.ParseImportSource(source)
	if err != nil {
		return operation.ImportOptions{}, err
	}
	if local, ok := parsed.(operation.Local); ok {
		parsed = operation.Local{Path: resolveInvocationPath(inv.Directory, local.Path)}
	}
	target, err := importTarget(
		inv,
		flagStringInit(cmd, flagImportDirectoryName),
		parsed,
	)
	if err != nil {
		return operation.ImportOptions{}, err
	}
	name := flagStringInit(cmd, flagInitNameName)
	if cmd.Flags().Changed(flagInitNameName) {
		if _, err := document.NormalizeName(name); err != nil {
			return operation.ImportOptions{}, fmt.Errorf(
				"--%s: %w",
				flagInitNameName,
				err,
			)
		}
	} else {
		name, err = document.NormalizeName(filepath.Base(target))
		if err != nil {
			return operation.ImportOptions{}, fmt.Errorf(
				"invalid default workspace name: %w; use --%s",
				err,
				flagInitNameName,
			)
		}
	}
	sha := strings.ToLower(
		strings.TrimSpace(flagStringInit(cmd, flagImportSHA256Name)),
	)
	if cmd.Flags().Changed(flagImportSHA256Name) && !validImportSHA256(sha) {
		return operation.ImportOptions{}, fmt.Errorf(
			"--%s expects %d hexadecimal characters",
			flagImportSHA256Name,
			hex.EncodedLen(sha256.Size),
		)
	}
	expectation, err := initExpectation(cmd)
	if err != nil {
		return operation.ImportOptions{}, err
	}
	return operation.ImportOptions{
		Source:      parsed,
		Directory:   target,
		Name:        name,
		MCDRVersion: flagStringInit(cmd, flagInitMCDRVersionName),
		SHA256:      sha,
		Expectation: expectation,
	}, nil
}

// importTarget chooses the workspace directory. An explicit directory wins.
// Without one, an empty or absent invocation directory is used in place; a
// non-empty one receives a new directory named after the source.
func importTarget(inv *Invocation, explicit string, source operation.ImportSource) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return resolveInvocationPath(inv.Directory, explicit), nil
	}
	empty, err := directoryIsEmpty(inv.Directory)
	if err != nil {
		return "", err
	}
	if empty {
		return filepath.Clean(inv.Directory), nil
	}
	slug, err := importSlug(source)
	if err != nil {
		return "", err
	}
	return filepath.Join(inv.Directory, slug), nil
}

func directoryIsEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", dir, err)
	}
	return len(entries) == 0, nil
}

// importSlug derives a directory name from a source basename.
func importSlug(source operation.ImportSource) (string, error) {
	base := importSourceBase(source)
	for _, suffix := range importArchiveSuffixes {
		if len(base) > len(suffix) &&
			strings.EqualFold(base[len(base)-len(suffix):], suffix) {
			base = base[:len(base)-len(suffix)]
			break
		}
	}
	slug := input.Slug(base)
	if slug == "" {
		return "", fmt.Errorf(
			"cannot derive a directory name from %s; pass --%s",
			source.String(),
			flagImportDirectoryName,
		)
	}
	return slug, nil
}

func importSourceBase(source operation.ImportSource) string {
	switch source := source.(type) {
	case operation.Local:
		return filepath.Base(source.Path)
	case operation.URL:
		parsed, err := url.Parse(source.URL)
		if err != nil {
			return ""
		}
		base := path.Base(parsed.Path)
		if base == "/" || base == "." {
			return ""
		}
		return base
	case operation.Pack:
		return source.Project
	}
	return ""
}

func validImportSHA256(value string) bool {
	if len(value) != hex.EncodedLen(sha256.Size) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func importWorkspace(
	ctx context.Context,
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	opts operation.ImportOptions,
) error {
	machine, err := apps()
	if err != nil {
		return err
	}
	output := newInstallOutput(cmd, inv)
	defer output.Close()
	opts.Trace = output.Trace()
	opts.PromptRuntime = func(observed discovery.Result) (*discovery.Installation, error) {
		output.EndProgress()
		// The prompt owns the terminal while it runs; adoption and install
		// phases still need a renderer after it returns.
		defer output.RestartProgress()
		return promptRuntime(ctx, cmd, inv, observed)
	}
	result, err := machine.Operations.Import(ctx, opts, machine.Network)
	if err != nil {
		return output.Failure(err)
	}
	output.EndProgress()
	facts := importFacts(result)
	warnings := make([]error, len(facts.Warnings))
	for index, message := range facts.Warnings {
		warnings[index] = errors.New(message)
	}
	reportSetupWarnings(output.Output, warnings)
	reportDiscoveryFindings(&facts.Discovery, output.Output)
	if output.JSON() {
		return output.Output.WriteJSON(result)
	}
	writeImportReport(output.Human(), inv, result)
	return nil
}

// importFacts reads the facts both import outcomes report.
func importFacts(result operation.ImportResult) operation.ImportFacts {
	switch result := result.(type) {
	case *operation.Extracted:
		return result.ImportFacts
	case *operation.Imported:
		return result.ImportFacts
	}
	return operation.ImportFacts{}
}

func writeImportReport(
	w io.Writer,
	inv *Invocation,
	result operation.ImportResult,
) {
	switch result := result.(type) {
	case *operation.Extracted:
		fmt.Fprintf(
			w,
			"Extracted %s into %s\n",
			result.Name,
			displayCreatePath(result.Workspace, inv.Directory),
		)
		fmt.Fprintln(w, "  Server: not detected")
		fmt.Fprintf(w, "  Files: %s\n", importFileCount(result.ServerFiles))
		writeImportFindings(w, result.ImportFacts)
	case *operation.Imported:
		fmt.Fprintf(
			w,
			"Imported %s into %s\n",
			result.Name,
			displayCreatePath(result.Workspace, inv.Directory),
		)
		fmt.Fprintf(w, "  Server: %s\n", importServerLabel(result))
		fmt.Fprintf(
			w,
			"  Files: %d server, %d client files skipped\n",
			result.ServerFiles,
			result.SkippedClient,
		)
		fmt.Fprintf(w, "  Managed: %s\n", packageCountLabel(result.ManagedPackages))
		writeImportFindings(w, result.ImportFacts)
	}
}

// writeImportFindings reports the files lucy does not manage and the lines
// that need attention. Both import outcomes share them.
func writeImportFindings(w io.Writer, facts operation.ImportFacts) {
	if len(facts.Unmanaged) > 0 {
		fmt.Fprintf(w, "  Unmanaged: %d files\n", len(facts.Unmanaged))
		for _, file := range facts.Unmanaged {
			fmt.Fprintf(w, "    %s\n", file)
		}
	}
	if len(facts.Review) > 0 {
		fmt.Fprintln(w, "  Review:")
		for _, line := range facts.Review {
			fmt.Fprintf(w, "    %s\n", line)
		}
	}
}

func importFileCount(count int) string {
	if count == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", count)
}

func importServerLabel(result *operation.Imported) string {
	label := result.Product
	if result.CoreVersion != "" {
		label += " " + result.CoreVersion
	}
	return label + " for Minecraft " + result.Minecraft
}
