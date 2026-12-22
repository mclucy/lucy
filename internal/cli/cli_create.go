package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/app"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/cli/completion"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/javainstall"
	"github.com/mclucy/lucy/operation"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/upstream/routing"
	"github.com/mclucy/lucy/version"
	"github.com/spf13/cobra"
)

const (
	flagServerForceName       = "force"
	flagServerCoreName        = "core"
	flagServerCoreVersionName = "core-version"
	flagServerMinecraftName   = "minecraft"
	flagServerMCDRVersionName = "mcdr-version"
	flagServerNameName        = "name"
	flagCreateDirectoryName   = "directory"
	flagCreateInstallName     = "install"
	flagCreateNoInstallName   = "no-install"
	flagCreateJavaName        = "java"
	flagCreateJavaRepoName    = "add-java-repository"
	createProductMinecraft    = "minecraft"
)

// Keywords accepted for the Minecraft version of a new server. Release and
// snapshot name Mojang's channels; latest asks the chosen product which
// version it serves.
const (
	createMinecraftLatest   = "latest"
	createMinecraftRelease  = "release"
	createMinecraftSnapshot = "snapshot"
)

// serverRecordText holds the help text of the flags that name a server and
// the versions it records. Create selects a new server; init and import
// expect one that already exists.
type serverRecordText struct {
	Force       string
	Name        string
	Core        string
	CoreVersion string
	Minecraft   string
	MCDRVersion string
}

var createRecordText = serverRecordText{
	Force:       "Replace an existing manifest in the target directory",
	Name:        "Server name to record (default: the target directory name)",
	Core:        "Server software, optionally with a version (e.g. paper@232, fabric@0.16.9)",
	CoreVersion: "Server software version or version rule",
	Minecraft:   "Target Minecraft version (e.g. 1.21.4), release, snapshot, or latest",
	MCDRVersion: "Record this MCDReforged version",
}

var initRecordText = serverRecordText{
	Force:       "Overwrite an existing manifest without asking",
	Name:        "Server name to record (default: the directory name, or the existing name with --force)",
	Core:        "Expect this server product; no match fails and lists the observed runtimes",
	CoreVersion: "Expect this exact server product version",
	Minecraft:   "Expect this exact Minecraft version",
	MCDRVersion: "MCDReforged version to record",
}

var importRecordText = serverRecordText{
	Name:        "Server name (default: the archived name for Lucy projects, otherwise the target directory name)",
	Core:        initRecordText.Core,
	CoreVersion: initRecordText.CoreVersion,
	Minecraft:   initRecordText.Minecraft,
	MCDRVersion: "MCDReforged version to record",
}

// addServerRecordFlags declares the flags that name a server and the versions
// it records, including the force switch that replaces an existing manifest.
func addServerRecordFlags(cmd *cobra.Command, text serverRecordText) {
	addServerRecordFlagAliases(cmd, text, "", "")
}

// addServerRecordFlagAliases declares the server record flags and gives the
// core and Minecraft flags the shorthands an established command interface
// carries.
func addServerRecordFlagAliases(
	cmd *cobra.Command,
	text serverRecordText,
	coreAlias string,
	minecraftAlias string,
) {
	cmd.Flags().BoolP(flagServerForceName, "f", false, text.Force)
	addServerExpectationFlagAliases(cmd, text, coreAlias, minecraftAlias)
}

// addServerExpectationFlags declares the flags that narrow which server a
// command adopts.
func addServerExpectationFlags(cmd *cobra.Command, text serverRecordText) {
	addServerExpectationFlagAliases(cmd, text, "", "")
}

func addServerExpectationFlagAliases(
	cmd *cobra.Command,
	text serverRecordText,
	coreAlias string,
	minecraftAlias string,
) {
	flags := cmd.Flags()
	flags.String(flagServerNameName, "", text.Name)
	flags.StringP(flagServerCoreName, coreAlias, "", text.Core)
	flags.String(flagServerCoreVersionName, "", text.CoreVersion)
	flags.StringP(flagServerMinecraftName, minecraftAlias, "", text.Minecraft)
	flags.String(flagServerMCDRVersionName, "", text.MCDRVersion)
}

// registerServerRecordCompletions completes the server name and the versions a
// workspace records. Create restricts products to those that can install a new
// server; init and import adopt an existing workspace and accept any observed
// product.
func registerServerRecordCompletions(
	cmd *cobra.Command,
	inv *Invocation,
	create bool,
) {
	completion.RegisterFlagCandidates(cmd, flagServerNameName,
		func(_ *cobra.Command, _ []string, toComplete string) []completion.CompletionCandidate {
			return completion.FilterByPrefix(
				completion.RegisteredServerCandidates(), toComplete)
		})
	completion.RegisterFlagCandidates(cmd, flagServerCoreName,
		completion.StaticCandidateProvider(
			completion.ProductCandidates(create)))
	if !create {
		completion.RegisterFlagCandidates(cmd, flagServerCoreVersionName,
			func(cmd *cobra.Command, _ []string, toComplete string) []completion.CompletionCandidate {
				root := completion.CompletionDirectory(cmd, inv.Directory)
				return completion.FilterByPrefix(completion.CoreVersionCandidates(root), toComplete)
			})
	}
	completion.RegisterFlagCandidates(cmd, flagServerMinecraftName,
		func(cmd *cobra.Command, _ []string, toComplete string) []completion.CompletionCandidate {
			root := completion.CompletionDirectory(cmd, inv.Directory)
			channels := false
			if create {
				core, _ := cmd.Flags().GetString(flagServerCoreName)
				product, _ := parseCoreDistributionCreate(core)
				channels = createProduct(product).TracksMinecraftChannels()
			}
			return completion.FilterByPrefix(
				completion.MinecraftVersionCandidates(root, create, channels),
				toComplete,
			)
		})
	completion.RegisterFlagCandidates(cmd, flagServerMCDRVersionName,
		func(cmd *cobra.Command, _ []string, toComplete string) []completion.CompletionCandidate {
			root := completion.CompletionDirectory(cmd, inv.Directory)
			return completion.FilterByPrefix(completion.MCDRVersionCandidates(root), toComplete)
		})
}

// createInstall records how the command was told to install the new server.
//
//sumtype:decl
type createInstall interface {
	isCreateInstall()
	installs() bool
	chosen() bool
}

type (
	// createNoInstall reports that neither switch was given. Installation is
	// the default, and an interactive form may still defer it.
	createNoInstall struct{}
	// createInstallNow reports that the operator asked for installation.
	createInstallNow struct{}
	// createInstallLater reports that the operator deferred installation.
	createInstallLater struct{}
)

func (createNoInstall) isCreateInstall()    {}
func (createNoInstall) installs() bool      { return true }
func (createNoInstall) chosen() bool        { return false }
func (createInstallNow) isCreateInstall()   {}
func (createInstallNow) installs() bool     { return true }
func (createInstallNow) chosen() bool       { return true }
func (createInstallLater) isCreateInstall() {}
func (createInstallLater) installs() bool   { return false }
func (createInstallLater) chosen() bool     { return true }

// createJava records whether creation provisions the Java runtime the server
// asks for.
//
//sumtype:decl
type createJava interface {
	isCreateJava()
	provisions() bool
	repositoryAllowed() bool
}

type (
	createNoJava        struct{}
	createProvisionJava struct{ AddRepository bool }
)

func (createNoJava) isCreateJava()           {}
func (createNoJava) provisions() bool        { return false }
func (createNoJava) repositoryAllowed() bool { return false }
func (createProvisionJava) isCreateJava()    {}
func (createProvisionJava) provisions() bool { return true }
func (p createProvisionJava) repositoryAllowed() bool {
	return p.AddRepository
}

// createChoices carries the values the command has settled before the form or
// the operation. Product is the selector value.
type createChoices struct {
	Directory   string
	Name        string
	Product     string
	Minecraft   string
	CoreVersion string
	MCDRVersion string
	Force       bool
	Install     createInstall
	Java        createJava
}

func NewCreateCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create",
		Short: help.CreateShort,
		Long:  help.CreateLong,
		Example: "  lucy create\n" +
			"  lucy create --minecraft 1.21.4 --core paper\n" +
			"  lucy create --directory server --minecraft 1.21.4 --core paper --no-install",
		Args: cobra.NoArgs,
	}
	addServerRecordFlagAliases(cmd, createRecordText, "c", "m")
	cmd.Flags().StringP(flagCreateDirectoryName, "d", ".", "Directory to create the server in")
	cmd.Flags().Bool(flagCreateInstallName, false, "Install the server after writing the manifest and lock (default)")
	cmd.Flags().Bool(flagCreateNoInstallName, false, "Only write lucy.yaml and lucy-lock.yaml; install later")
	cmd.Flags().Bool(flagCreateJavaName, false, "Also install the Java runtime the server asks for when no installed runtime meets it")
	cmd.Flags().Bool(flagCreateJavaRepoName, false, "Let --java add the Java vendor's package repository to the system package manager")
	registerServerRecordCompletions(cmd, inv, true)
	completion.RegisterPathFlag(cmd, flagCreateDirectoryName)
	return (Command[*operation.CreateResult]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (*operation.CreateResult, error) {
			return actionCreate(cmd, out, inv, apps, args)
		},
		Text: renderCreateResult,
	}).Register(contracts, inv)
}

func actionCreate(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) (*operation.CreateResult, error) {
	ctx := cmd.Context()
	choices, err := choicesFromCreateFlags(cmd)
	if err != nil {
		return nil, err
	}
	interactive := NewPromptGate(cmd, inv).Available()
	var machine *app.App
	if interactive {
		if machine, err = apps(); err != nil {
			return nil, err
		}
		choices, err = promptCreate(ctx, cmd, machine.Router, inv.Directory, choices)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return nil, &report.Detail{
					Title: "creation cancelled",
					Lines: []string{"Nothing was written."},
					Cause: err,
				}
			}
			return nil, err
		}
	}
	if err := validateCreateChoices(choices); err != nil {
		return nil, err
	}
	if !interactive {
		if err := warnCreateTarget(cmd, inv, choices); err != nil {
			return nil, err
		}
		if machine, err = apps(); err != nil {
			return nil, err
		}
	}
	choices.Minecraft, err = resolveCreateMinecraft(ctx, machine.Router, createProduct(choices.Product), choices.Minecraft)
	if err != nil {
		return nil, err
	}
	opts := createOperationOptions(choices, inv.Directory)
	output := out.installProgress()
	defer output.spool.Discard()
	opts.Trace = output.Trace()
	if choices.Java.provisions() && choices.Install.installs() {
		opts.InstallOptions.ProvisionJava = output.provisionJava(
			machine.JavaHost,
			javainstall.Request{
				Interactive:     NewPromptGate(cmd, inv).Available(),
				AllowRepository: choices.Java.repositoryAllowed(),
			},
			false,
		)
	}
	result, err := machine.Operations.Create(ctx, opts)
	if err != nil {
		return nil, createFailure(output, err)
	}
	if out.JSON() {
		result.Warnings = append(result.Warnings, out.Warnings()...)
	}
	return result, nil
}

// renderCreateResult prints one creation outcome. Warnings and diagnostics
// follow the summary on stderr.
func renderCreateResult(
	_ *cobra.Command,
	out *Output,
	_ []string,
	result *operation.CreateResult,
) error {
	if result == nil {
		return nil
	}
	out.Progress()
	lines := createSummaryLines(result, out.inv.Theme, out.inv.Directory)
	out.renderer.Println(append([]string{""}, lines...)...)
	out.Close()
	for _, warning := range result.Warnings {
		out.Warn(errors.New(warning))
	}
	for _, diagnostic := range result.Diagnostics {
		out.Warn(fmt.Errorf("%s: %s", diagnostic.Path, diagnostic.Message))
	}
	return nil
}

func choicesFromCreateFlags(cmd *cobra.Command) (createChoices, error) {
	install, err := createInstallFromFlags(cmd)
	if err != nil {
		return createChoices{}, err
	}
	java, err := createJavaFromFlags(cmd)
	if err != nil {
		return createChoices{}, err
	}
	name, _ := cmd.Flags().GetString(flagServerNameName)
	name = strings.TrimSpace(name)
	if cmd.Flags().Changed(flagServerNameName) {
		if _, err := document.NormalizeName(name); err != nil {
			return createChoices{}, fmt.Errorf("--%s: %w", flagServerNameName, err)
		}
	}
	coreRaw, _ := cmd.Flags().GetString(flagServerCoreName)
	productName, inlineVersion := parseCoreDistributionCreate(coreRaw)
	explicitVersion, _ := cmd.Flags().GetString(flagServerCoreVersionName)
	if explicitVersion != "" {
		if inlineVersion != "" && inlineVersion != explicitVersion {
			return createChoices{}, fmt.Errorf(
				"--core includes @%s but --core-version is %s; use one version",
				inlineVersion, explicitVersion)
		}
		inlineVersion = explicitVersion
	}
	directory, _ := cmd.Flags().GetString(flagCreateDirectoryName)
	minecraft, _ := cmd.Flags().GetString(flagServerMinecraftName)
	mcdrVersion, _ := cmd.Flags().GetString(flagServerMCDRVersionName)
	force, _ := cmd.Flags().GetBool(flagServerForceName)
	choices := createChoices{
		Directory:   directory,
		Name:        name,
		Minecraft:   strings.TrimSpace(minecraft),
		CoreVersion: strings.TrimSpace(inlineVersion),
		MCDRVersion: strings.TrimSpace(mcdrVersion),
		Force:       force,
		Install:     install,
		Java:        java,
	}
	productName = strings.TrimSpace(productName)
	if productName == "" {
		if choices.CoreVersion != "" {
			return createChoices{}, fmt.Errorf("--%s needs --%s", flagServerCoreVersionName, flagServerCoreName)
		}
		choices.Product = createProductMinecraft
		return choices, nil
	}
	product, known := serverpkg.ParseProduct(productName)
	if !known || !product.SupportsCreate() {
		return createChoices{}, fmt.Errorf(
			"server software %q is not supported by create; choose minecraft, paper, purpur, fabric, quilt, forge, or neoforge",
			productName)
	}
	if product == serverpkg.ProductMinecraft {
		if choices.CoreVersion != "" && choices.CoreVersion != choices.Minecraft {
			return createChoices{}, fmt.Errorf(
				"--%s does not apply to the Minecraft core; the Minecraft version is the server version",
				flagServerCoreVersionName)
		}
		choices.CoreVersion = ""
	}
	choices.Product = string(product)
	return choices, nil
}

// installChoice turns an interactive confirm answer into a chosen variant.
func installChoice(now bool) createInstall {
	if now {
		return createInstallNow{}
	}
	return createInstallLater{}
}

// createInstallFromFlags maps the two install switches onto one choice. The
// flags keep their names; contradictory boolean assignments fail.
func createInstallFromFlags(cmd *cobra.Command) (createInstall, error) {
	installSet := cmd.Flags().Changed(flagCreateInstallName)
	noInstallSet := cmd.Flags().Changed(flagCreateNoInstallName)
	install, _ := cmd.Flags().GetBool(flagCreateInstallName)
	noInstall, _ := cmd.Flags().GetBool(flagCreateNoInstallName)
	if installSet && noInstallSet && install == noInstall {
		return nil, errors.New("--install and --no-install contradict each other")
	}
	switch {
	case installSet:
		return installChoice(install), nil
	case noInstallSet:
		return installChoice(!noInstall), nil
	default:
		return createNoInstall{}, nil
	}
}

func createJavaFromFlags(cmd *cobra.Command) (createJava, error) {
	java, _ := cmd.Flags().GetBool(flagCreateJavaName)
	repository, _ := cmd.Flags().GetBool(flagCreateJavaRepoName)
	if repository && !java {
		return nil, fmt.Errorf("--%s needs --%s", flagCreateJavaRepoName, flagCreateJavaName)
	}
	if !java {
		return createNoJava{}, nil
	}
	return createProvisionJava{AddRepository: repository}, nil
}

func validateCreateChoices(choices createChoices) error {
	if strings.TrimSpace(choices.Directory) == "" {
		return errors.New("choose a directory with --directory")
	}
	if choices.Name != "" {
		if _, err := document.NormalizeName(choices.Name); err != nil {
			return fmt.Errorf("--%s: %w", flagServerNameName, err)
		}
	}
	if err := validateCreateMinecraft(choices.Minecraft, createProduct(choices.Product)); err != nil {
		return fmt.Errorf("--%s: %w", flagServerMinecraftName, err)
	}
	if choices.Java.provisions() && !choices.Install.installs() {
		return errors.New("--java needs installation; omit --no-install or choose Install")
	}
	return nil
}

func createOperationOptions(choices createChoices, base string) operation.CreateOptions {
	product := choices.Product
	if product == "" {
		product = createProductMinecraft
	}
	return operation.CreateOptions{
		Directory:      resolveInvocationPath(base, choices.Directory),
		Name:           choices.Name,
		Minecraft:      choices.Minecraft,
		Product:        product,
		ProductVersion: choices.CoreVersion,
		MCDRVersion:    choices.MCDRVersion,
		Force:          choices.Force,
		Install:        choices.Install.installs(),
	}
}

func warnCreateTarget(cmd *cobra.Command, inv *Invocation, choices createChoices) error {
	target, err := operation.InspectCreateTarget(resolveInvocationPath(inv.Directory, choices.Directory))
	if err != nil {
		return err
	}
	if target.ManifestExists && !choices.Force {
		return fmt.Errorf("lucy.yaml exists in %s; pass --force to replace declared intent", target.Path)
	}
	if !target.NonEmpty {
		return nil
	}
	location := displayCreatePath(target.Path, inv.Directory)
	message := "the current directory is not empty"
	if location != "." {
		message = "directory " + location + " is not empty"
	}
	if len(target.Entries) > 0 {
		message += " (" + strings.Join(target.Entries, ", ") + ")"
	}
	message += "; existing files are left in place"
	if target.ManifestExists {
		message += ", and lucy.yaml will be replaced"
		if target.DeclaredPackages > 0 {
			message += " (" + createPackageCountLabel(target.DeclaredPackages) +
				" declared; installation may remove their files)"
		}
	}
	if JSONMode(cmd) == JSONNone {
		report.New(cmd.ErrOrStderr(), inv.Theme).Warn(errors.New(message))
	}
	return nil
}

func parseCoreDistributionCreate(raw string) (distribution, coreVersion string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if dist, ver, found := strings.Cut(raw, "@"); found {
		return dist, ver
	}
	return raw, ""
}

// createProduct names the server product a choice selects, defaulting to
// vanilla.
func createProduct(name string) serverpkg.Product {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return serverpkg.ProductMinecraft
	}
	if parsed, known := serverpkg.ParseProduct(trimmed); known {
		return parsed
	}
	return serverpkg.Product(strings.ToLower(trimmed))
}

// createMinecraftKeyword maps a floating game version request, including the
// loader channel spellings, to its canonical keyword.
func createMinecraftKeyword(value string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case createMinecraftLatest:
		return createMinecraftLatest, true
	case createMinecraftRelease, string(version.Stable):
		return createMinecraftRelease, true
	case createMinecraftSnapshot, string(version.Beta):
		return createMinecraftSnapshot, true
	default:
		return "", false
	}
}

func validateCreateMinecraft(value string, product serverpkg.Product) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("enter a Minecraft version")
	}
	if keyword, ok := createMinecraftKeyword(value); ok {
		if keyword != createMinecraftLatest && !product.TracksMinecraftChannels() {
			return fmt.Errorf(
				"%s builds for Minecraft releases only and lags behind them; name an exact version or use latest",
				product)
		}
		return nil
	}
	parsed := version.Version(value)
	if parsed.CanInfer() || parsed.IsInvalid() {
		return errors.New("enter a Minecraft version, e.g. 1.21.4, release, snapshot, or latest")
	}
	return nil
}

// resolveCreateMinecraft turns a floating keyword into the version the
// manifest records. The interactive form and the flags share this step.
func resolveCreateMinecraft(
	ctx context.Context,
	router *routing.Router,
	product serverpkg.Product,
	value string,
) (string, error) {
	keyword, ok := createMinecraftKeyword(value)
	if !ok {
		return strings.TrimSpace(value), nil
	}
	var (
		resolved version.Version
		err      error
	)
	switch keyword {
	case createMinecraftLatest:
		resolved, err = router.LatestMinecraftVersion(ctx, product)
	case createMinecraftRelease:
		resolved, err = router.LatestMojangMinecraft(ctx, false)
	case createMinecraftSnapshot:
		resolved, err = router.LatestMojangMinecraft(ctx, true)
	}
	if err != nil {
		return "", fmt.Errorf("--%s: %w", flagServerMinecraftName, err)
	}
	return resolved.String(), nil
}

// displayCreatePath keeps the form and the final summary short when the
// target is below the current directory.
func displayCreatePath(path, base string) string {
	absolute := resolveInvocationPath(base, path)
	relative, err := filepath.Rel(base, absolute)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return absolute
	}
	return relative
}

// resolveInvocationPath anchors a user-supplied path at the invocation
// directory. Handlers never rely on the process working directory.
func resolveInvocationPath(base, path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return filepath.Clean(base)
	}
	path = expandUserPath(path)
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

// expandUserPath resolves a leading home marker. Interactive forms cannot rely
// on a shell to do it.
func expandUserPath(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~/"))
}

func displayCreateLocation(path, base string) string {
	if display := displayCreatePath(path, base); display != "." {
		return display
	}
	return "the current directory"
}
