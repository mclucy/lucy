package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mclucy/lucy/internal/shell"
	serverpkg "github.com/mclucy/lucy/server"
	versionpkg "github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace"
	"github.com/mclucy/lucy/workspace/discovery"
)

// reportObservationFindings renders each consumed observation once.
func reportObservationFindings(observed *workspace.Workspace, output *Output) {
	if observed == nil {
		return
	}
	for _, warning := range observed.Warnings {
		output.Warn(warning)
	}
	reportDiscoveryFindings(&observed.Discovery, output)
}

// reportDiscoveryFindings presents one discovery result. A resolved layout
// never reports a failure: automatic choices are warnings, and unmanaged or
// alternative entry points stay informational. Machine output keeps one entry
// per finding; human output summarizes repeated per-file findings.
func reportDiscoveryFindings(observed *discovery.Result, output *Output) {
	if observed == nil {
		return
	}
	selection := observed.Selected()
	resolved := selection != nil
	automatic := selection != nil &&
		(selection.Source == discovery.SourcePreferred ||
			selection.Source == discovery.SourceCoverage)
	unresolvedReported := false
	unreadableReported := map[string]bool{}
	modified := make([]string, 0, 4)
	ownership := newOwnershipFailures()

	findings := append(
		append([]discovery.Finding(nil), observed.Diagnostics...),
		observed.SelectionFindings()...,
	)
	for _, finding := range findings {
		switch finding := finding.(type) {
		case discovery.AutomaticSelection:
			output.Warn(automaticSelectionMessage(finding))
		case discovery.UnreadableFile:
			key := unreadableFindingKey(finding)
			if unreadableReported[key] {
				continue
			}
			unreadableReported[key] = true
			output.Warn(unreadableFindingError(finding))
		case discovery.UnmanagedInstallation:
			message := installationFindingMessage(finding)
			if output.JSON() {
				output.Warn(errors.New(message))
			} else {
				output.Info(message)
			}
		case discovery.MissingDeclaredInstallation:
			output.Warn(errors.New(
				"the declared server installation is missing; run lucy install --locked",
			))
		case discovery.OwnershipError:
			if output.JSON() {
				output.Warn(ownershipFindingError(finding))
			} else {
				ownership.add(finding)
			}
		case discovery.ModifiedFile:
			if output.JSON() {
				output.Warn(modifiedFilesWarning([]string{finding.Path}))
			} else {
				modified = append(modified, finding.Path)
			}
		case discovery.ReceiptError:
			if finding.Cause != nil {
				output.Warn(fmt.Errorf(
					"cannot verify the files Lucy installed: %w",
					finding.Cause,
				))
			} else {
				output.Warn(errors.New("cannot verify the files Lucy installed"))
			}
		case discovery.InvalidIdentity:
			output.Warn(fmt.Errorf(
				"cannot identify the server in %s",
				finding.Path,
			))
		case discovery.ConflictingIdentities:
			if resolved || automatic || unresolvedReported {
				continue
			}
			message := unresolvedRuntimeMessage(finding.Identities)
			if output.JSON() {
				output.Warn(message)
			} else {
				output.Error(message)
			}
			unresolvedReported = true
		case discovery.AmbiguousInstallations:
			if resolved || automatic || unresolvedReported {
				continue
			}
			message := unresolvedRuntimeMessage(finding.Identities)
			if output.JSON() {
				output.Warn(message)
			} else {
				output.Error(message)
			}
			unresolvedReported = true
		case discovery.UnmatchedInstallations:
			if resolved || automatic || unresolvedReported {
				continue
			}
			message := unresolvedRuntimeMessage(finding.Identities)
			if output.JSON() {
				output.Warn(message)
			} else {
				output.Error(message)
			}
			unresolvedReported = true
		case discovery.UnknownArtifact:
		}
	}
	ownership.report(output)
	if warning := modifiedFilesWarning(modified); warning != nil {
		output.Warn(warning)
	}
}

// ownershipFindingError names one file whose recorded digest cannot be checked.
func ownershipFindingError(finding discovery.OwnershipError) error {
	if finding.Cause != nil {
		return fmt.Errorf(
			"cannot verify the installed file %s: %w",
			finding.Path,
			finding.Cause,
		)
	}
	return fmt.Errorf("cannot verify the installed file %s", finding.Path)
}

// ownershipFailureGroup collects the files of one installation that share one
// read failure, so a single cause reports once instead of once per file.
type ownershipFailureGroup struct {
	label string
	cause string
	paths []string
}

type ownershipFailures struct {
	groups map[string]*ownershipFailureGroup
	order  []string
}

func newOwnershipFailures() *ownershipFailures {
	return &ownershipFailures{groups: map[string]*ownershipFailureGroup{}}
}

func (f *ownershipFailures) add(finding discovery.OwnershipError) {
	label := installationIdentityLabel(finding.Identity)
	if !finding.Identity.IsValid() {
		label = "the server"
	}
	cause := ""
	if finding.Cause != nil {
		cause = finding.Cause.Error()
	}
	key := label + "\x00" + cause
	group, known := f.groups[key]
	if !known {
		group = &ownershipFailureGroup{label: label, cause: cause}
		f.groups[key] = group
		f.order = append(f.order, key)
	}
	group.paths = append(group.paths, finding.Path)
}

func (f *ownershipFailures) report(output *Output) {
	for _, key := range f.order {
		group := f.groups[key]
		message := fmt.Sprintf(
			"cannot verify %d %s of %s",
			len(group.paths),
			fileNoun(len(group.paths)),
			group.label,
		)
		if group.cause != "" {
			message += ": " + group.cause
		}
		if len(group.paths) > 1 {
			message += " (" + summarizePaths(group.paths, 3) + ")"
		}
		output.Warn(errors.New(message))
	}
}

func modifiedFilesWarning(paths []string) error {
	switch len(paths) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf(
			"file %s was changed after Lucy installed it",
			paths[0],
		)
	default:
		return fmt.Errorf(
			"%d files were changed after Lucy installed them: %s",
			len(paths),
			summarizePaths(paths, 3),
		)
	}
}

func fileNoun(count int) string {
	if count == 1 {
		return "file"
	}
	return "files"
}

// summarizePaths names at most limit paths and counts the rest.
func summarizePaths(paths []string, limit int) string {
	if len(paths) <= limit {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf(
		"%s, and %d more",
		strings.Join(paths[:limit], ", "),
		len(paths)-limit,
	)
}

// unreadableFindingKey identifies one underlying read failure. Recognizers
// can inspect the same artifact, so identical path and cause pairs collapse.
func unreadableFindingKey(finding discovery.UnreadableFile) string {
	cause := ""
	if finding.Cause != nil {
		cause = finding.Cause.Error()
	}
	return finding.Path + "\x00" + cause
}

func unreadableFindingError(finding discovery.UnreadableFile) error {
	if finding.Cause != nil {
		return fmt.Errorf("cannot read %s: %w", finding.Path, finding.Cause)
	}
	return fmt.Errorf("cannot read %s", finding.Path)
}

// unreadableFindingLines presents each underlying read failure once for a
// command failure detail.
func unreadableFindingLines(result *discovery.Result) []string {
	if result == nil {
		return nil
	}
	var lines []string
	seen := map[string]bool{}
	for _, diagnostic := range result.Diagnostics {
		finding, ok := diagnostic.(discovery.UnreadableFile)
		if !ok {
			continue
		}
		key := unreadableFindingKey(finding)
		if seen[key] {
			continue
		}
		seen[key] = true
		if finding.Cause != nil {
			lines = append(
				lines,
				fmt.Sprintf("%s: %v", finding.Path, finding.Cause),
			)
		} else {
			lines = append(lines, finding.Path)
		}
	}
	return lines
}

func installationFindingMessage(
	finding discovery.UnmanagedInstallation,
) string {
	label := "server Lucy does not manage"
	switch finding.Ownership {
	case discovery.OwnershipModified:
		label = "server Lucy manages, but its files changed"
	case discovery.OwnershipUnreadable, discovery.OwnershipUnknown:
		label = "server Lucy cannot read"
	case discovery.OwnershipUnmanaged, discovery.OwnershipManaged:
	}
	return fmt.Sprintf(
		"%s: %s; left unchanged",
		label,
		installationIdentityLabel(finding.Identity),
	)
}

// automaticSelectionMessage names the chosen installation and every competing
// installation. The choice is read-only; the message suggests an explicit
// selection command.
func automaticSelectionMessage(
	finding discovery.AutomaticSelection,
) error {
	selected := installationIdentityLabel(finding.Identity)
	message := fmt.Sprintf(
		"multiple server runtimes found; using %s automatically",
		selected,
	)
	if len(finding.Competitors) > 0 {
		competitors := make([]string, 0, len(finding.Competitors))
		for _, identity := range finding.Competitors {
			competitors = append(competitors, installationIdentityLabel(identity))
		}
		message += "; also present: " + strings.Join(competitors, ", ")
	}
	if command := identitySelectionCommand(finding.Identity); command != "" {
		message += "; run " + command + " to select one"
	}
	return errors.New(message)
}

func unresolvedRuntimeMessage(identities []discovery.Identity) error {
	if len(identities) == 0 {
		return errors.New("no unambiguous server runtime was found")
	}
	commands := make([]string, 0, len(identities))
	seen := map[string]bool{}
	for _, identity := range identities {
		command := identitySelectionCommand(identity)
		if command == "" || seen[command] {
			continue
		}
		seen[command] = true
		commands = append(commands, command)
	}
	if len(commands) == 0 {
		return errors.New("no unambiguous server runtime was found")
	}
	return fmt.Errorf(
		"cannot choose between server runtimes; select one with %s",
		strings.Join(commands, " or "),
	)
}

// installationIdentityLabel renders one installation identity for prompts and
// diagnostics.
func installationIdentityLabel(identity discovery.Identity) string {
	primary := identity.PrimaryRef()
	name := primary.Name.String()
	if product := identity.Product(); product != serverpkg.ProductUnknown {
		name = product.Title()
	}
	parts := make([]string, 0, 2)
	if name = strings.TrimSpace(name); name != "" {
		parts = append(parts, name)
	}
	if version := primary.Version.String(); strings.TrimSpace(version) != "" {
		parts = append(parts, version)
	}
	label := strings.Join(parts, " ")
	if minecraft := identity.MinecraftVersion(); concreteIdentityVersion(minecraft) &&
		identity.Product() != serverpkg.ProductMinecraft {
		label += " / Minecraft " + minecraft.String()
	}
	if label == "" {
		return "unknown server"
	}
	return label
}

// identitySelectionCommand renders a non-interactive selection for one
// installation identity.
func identitySelectionCommand(identity discovery.Identity) string {
	primary := identity.PrimaryRef()
	parts := []string{"lucy", "init"}
	switch product := identity.Product(); {
	case product != serverpkg.ProductUnknown:
		parts = append(parts, "--core", shell.Quote(product.String()))
	case primary.Name.String() != "":
		parts = append(parts, "--core", shell.Quote(primary.Name.String()))
	default:
		return ""
	}
	if version := primary.Version; concreteIdentityVersion(version) {
		parts = append(parts, "--core-version", shell.Quote(version.String()))
	}
	if minecraft := identity.MinecraftVersion(); concreteIdentityVersion(minecraft) {
		parts = append(parts, "--minecraft", shell.Quote(minecraft.String()))
	}
	return strings.Join(parts, " ")
}

func concreteIdentityVersion(value versionpkg.Version) bool {
	return value != "" && !value.IsInvalid() && !value.CanInfer()
}
