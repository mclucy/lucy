package cli

import (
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

	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/operation"
	"github.com/mclucy/lucy/workspace/discovery"
	"github.com/spf13/cobra"
)

const (
	flagImportDirectoryName = "directory"
	flagImportSHA256Name    = "sha256"
	flagImportDryRunName    = "dry-run"
	flagImportNoInstallName = "no-install"
)

// importArchiveSuffixes are removed from a source basename before it becomes
// a directory name.
var importArchiveSuffixes = []string{".lucy", ".mrpack", ".tar.gz", ".zip"}

func NewImportCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import <source>",
		Short: help.ImportShort,
		Args:  cobra.ExactArgs(1),
		Long:  help.ImportLong,
		Example: "  lucy import ./survival.lucy --dry-run\n" +
			"  lucy import ./survival.lucy -d survival\n" +
			"  lucy import ./server-pack.zip\n" +
			"  lucy import https://example.com/packs/server.mrpack\n" +
			"  lucy import modrinth:all-the-mods\n" +
			"  lucy import modrinth:all-the-mods@1.2.0\n" +
			"  lucy import https://modrinth.com/modpack/all-the-mods/version/1.2.0\n" +
			"  lucy import curseforge:all-the-mods@4567890\n" +
			"  lucy import https://www.curseforge.com/minecraft/modpacks/all-the-mods/files/4567890\n",
	}
	cmd.Flags().StringP(flagImportDirectoryName, "d", "",
		"Directory to create the workspace in (default: the current directory when empty, otherwise a directory named after the source)")
	addServerExpectationFlags(cmd, importRecordText)
	cmd.Flags().String(flagImportSHA256Name, "",
		"Expected SHA-256 of the source archive, as 64 hexadecimal characters")
	cmd.Flags().Bool(flagImportDryRunName, false,
		"Preview a .lucy project's index and documents without installing or creating a workspace")
	cmd.Flags().Bool(flagImportNoInstallName, false,
		"Restore a .lucy project without installing its server or packages")
	cmd.Flags().Bool(flagAllowPartialName, false,
		"Install a .lucy project even if some locked packages cannot be downloaded")
	cmd.ValidArgsFunction = func(
		cmd *cobra.Command,
		args []string,
		toComplete string,
	) ([]string, cobra.ShellCompDirective) {
		if len(args) >= 1 {
			return completion.CompleteNothing()
		}
		// A local archive stays a real path, so file completion stays on.
		candidates := completion.FilterByPrefix(
			completion.PackageRegistryPrefixCandidates(
				catalog.ProviderModrinth,
				catalog.ProviderCurseForge,
			),
			toComplete,
		)
		completions, directive := completion.CompleteFiles(candidates)
		if len(candidates) > 0 {
			// Keep the cursor inside the source argument after a provider
			// prefix rather than inserting a space.
			directive |= cobra.ShellCompDirectiveNoSpace
		}
		return completions, directive
	}
	registerServerRecordCompletions(cmd, inv, false)
	completion.RegisterPathFlag(cmd, flagImportDirectoryName)
	return (Command[operation.ImportResult]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (operation.ImportResult, error) {
			return actionImport(cmd, out, inv, apps, args[0])
		},
		Text: renderImportResult,
	}).Register(contracts, inv)
}

func actionImport(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	source string,
) (operation.ImportResult, error) {
	opts, err := importOptions(cmd, inv, source)
	if err != nil {
		return nil, err
	}
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	output := out.installProgress()
	defer output.spool.Discard()
	opts.Trace = output.Trace()
	if !out.JSON() {
		opts.BeforeInstall = func(core operation.ImportCore) error {
			output.EndProgress()
			defer output.RestartProgress()
			return writeImportCore(out.Human(), core)
		}
	}
	opts.PromptRuntime = func(observed discovery.Result) (*discovery.Installation, error) {
		output.EndProgress()
		// The prompt owns the terminal while it runs; adoption and install
		// phases still need a renderer after it returns.
		defer output.RestartProgress()
		return promptRuntime(cmd.Context(), cmd, inv, observed)
	}
	result, err := machine.Operations.Import(cmd.Context(), opts, machine.Network)
	if err != nil {
		return nil, output.Failure(err)
	}
	output.EndProgress()
	facts := importFacts(result)
	warnings := make([]error, len(facts.Warnings))
	for index, message := range facts.Warnings {
		warnings[index] = errors.New(message)
	}
	reportSetupWarnings(out, warnings)
	reportDiscoveryFindings(&facts.Discovery, out)
	return result, nil
}

// renderImportResult reports one imported tree. Both outcomes share the
// unmanaged files and review lines.
func renderImportResult(_ *cobra.Command, out *Output, _ []string, result operation.ImportResult) error {
	if result != nil {
		return writeImportReport(out.Human(), out.inv, result)
	}
	return nil
}

// importOptions turns the command line into operation options. Local sources
// resolve against the invocation directory; URLs and remote modpack references
// (modrinth:, curseforge:, or project page URLs) pass through unchanged.
func importOptions(cmd *cobra.Command, inv *Invocation, source string) (operation.ImportOptions, error) {
	parsed, err := operation.ParseImportSource(source)
	if err != nil {
		return operation.ImportOptions{}, err
	}
	if local, ok := parsed.(operation.Local); ok {
		parsed = operation.Local{Path: resolveInvocationPath(inv.Directory, local.Path)}
	}
	directory, _ := cmd.Flags().GetString(flagImportDirectoryName)
	dryRun := flagBool(cmd, flagImportDryRunName)
	var target string
	if !dryRun || cmd.Flags().Changed(flagImportDirectoryName) {
		target, err = importTarget(inv, directory, parsed)
		if err != nil {
			return operation.ImportOptions{}, err
		}
	}
	var name string
	if cmd.Flags().Changed(flagServerNameName) {
		raw, _ := cmd.Flags().GetString(flagServerNameName)
		name, err = document.NormalizeName(raw)
		if err != nil {
			return operation.ImportOptions{}, fmt.Errorf("--%s: %w", flagServerNameName, err)
		}
	}
	sha, _ := cmd.Flags().GetString(flagImportSHA256Name)
	sha = strings.ToLower(strings.TrimSpace(sha))
	if cmd.Flags().Changed(flagImportSHA256Name) && !validImportSHA256(sha) {
		return operation.ImportOptions{}, fmt.Errorf("--%s expects %d hexadecimal characters",
			flagImportSHA256Name, hex.EncodedLen(sha256.Size))
	}
	expectation, err := initExpectation(cmd)
	if err != nil {
		return operation.ImportOptions{}, err
	}
	mcdrVersion, _ := cmd.Flags().GetString(flagServerMCDRVersionName)
	return operation.ImportOptions{
		Source:       parsed,
		Directory:    target,
		Name:         name,
		MCDRVersion:  mcdrVersion,
		SHA256:       sha,
		Expectation:  expectation,
		DryRun:       dryRun,
		NoInstall:    flagBool(cmd, flagImportNoInstallName),
		AllowPartial: flagBool(cmd, flagAllowPartialName),
	}, nil
}

// importTarget chooses the workspace directory. An explicit directory wins.
// Without one, an empty or absent invocation directory is used in place; a
// non-empty one receives a new directory named after the source.
func importTarget(inv *Invocation, explicit string, source operation.ImportSource) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return resolveInvocationPath(inv.Directory, explicit), nil
	}
	entries, err := os.ReadDir(inv.Directory)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(entries) == 0) {
		return filepath.Clean(inv.Directory), nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", inv.Directory, err)
	}
	slug, err := importSlug(source)
	if err != nil {
		return "", err
	}
	return filepath.Join(inv.Directory, slug), nil
}

// importSlug derives a directory name from a source basename.
func importSlug(source operation.ImportSource) (string, error) {
	base := importSourceBase(source)
	for _, suffix := range importArchiveSuffixes {
		if len(base) > len(suffix) && strings.EqualFold(base[len(base)-len(suffix):], suffix) {
			base = base[:len(base)-len(suffix)]
			break
		}
	}
	if slug := input.Slug(base); slug != "" {
		return slug, nil
	}
	return "", fmt.Errorf("cannot derive a directory name from %s; pass --%s",
		source.String(), flagImportDirectoryName)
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
		if base := path.Base(parsed.Path); base != "/" && base != "." {
			return base
		}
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

func writeImportReport(w io.Writer, inv *Invocation, result operation.ImportResult) error {
	switch result := result.(type) {
	case *operation.Extracted:
		fmt.Fprintf(w, "Extracted %s into %s\n", result.Name,
			displayCreatePath(result.Workspace, inv.Directory))
		fmt.Fprintln(w, "  Server: not detected")
		fmt.Fprintf(w, "  Files: %s\n", countLabel(result.ServerFiles, "file"))
		writeImportFindings(w, result.ImportFacts)
	case *operation.Imported:
		action := "Imported"
		if result.DryRun {
			action = "Would import"
		}
		if result.Workspace == "" {
			fmt.Fprintf(w, "%s %s\n", action, result.Name)
		} else {
			fmt.Fprintf(w, "%s %s into %s\n", action, result.Name, displayCreatePath(result.Workspace, inv.Directory))
		}
		if result.DryRun {
			fmt.Fprintln(w, "  Preview only: read the index and project documents, not the file payloads.")
			fmt.Fprintln(w, "  No workspace was created or installed.")
		}
		fmt.Fprintf(w, "  Server: %s\n", importServerLabel(result))
		if (result.DryRun || result.NoInstall) && result.Core != nil {
			if err := writeImportCore(w, *result.Core); err != nil {
				return err
			}
		}
		if result.Format == "lucy" {
			fmt.Fprintf(w, "  Files: %s\n", countLabel(result.ServerFiles, "file"))
			fmt.Fprintf(w, "  Worlds: %s\n", archiveWorlds(result.Worlds))
		} else {
			fmt.Fprintf(w, "  Files: %d server, %d client files skipped\n",
				result.ServerFiles, result.SkippedClient)
		}
		fmt.Fprintf(w, "  Managed: %s\n", packageCountLabel(result.ManagedPackages))
		if result.NoInstall && !result.DryRun {
			fmt.Fprintln(w, "  Installation skipped. Run lucy install in the imported workspace.")
		}
		if len(result.Missing) > 0 {
			writeMissingPackages(w, result.Missing)
		}
		writeImportFindings(w, result.ImportFacts)
	}
	return nil
}

func writeImportCore(w io.Writer, core operation.ImportCore) error {
	if _, err := fmt.Fprintf(w, "  Locked core: %q\n", core.Filename); err != nil {
		return err
	}
	if core.URL != "" {
		if _, err := fmt.Fprintf(w, "  URL: %q\n", core.URL); err != nil {
			return err
		}
	}
	if core.ExecutesCode {
		_, err := fmt.Fprintln(w, "  Warning: Installation can run arbitrary code. Only import projects you trust.")
		return err
	}
	return nil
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

func importServerLabel(result *operation.Imported) string {
	label := result.Product
	if result.CoreVersion != "" {
		label += " " + result.CoreVersion
	}
	return label + " for Minecraft " + result.Minecraft
}
