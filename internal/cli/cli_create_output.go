package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/shell"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/operation"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/mclucy/lucy/version"
)

// createFailure adds the state that a create failure leaves behind. The
// shared install presenter explains the operation error itself.
func createFailure(output *installOutput, err error) error {
	if err == nil {
		return nil
	}
	var failure operation.CreateFailure
	if errors.As(err, &failure) {
		switch failure := failure.(type) {
		case *operation.CreateResolveFailure:
			return createResolveFailure(output, failure, err)
		case *operation.CreatePublishFailure:
			return createPublishFailure(output, failure, err)
		case *operation.CreateRegistrationFailure:
			return createRegistrationFailure(output, failure, err)
		case *operation.CreateInstallFailure:
			return createInstallFailure(output, failure, err)
		}
	}
	if interrupted(err) {
		return creationCancelled(err)
	}
	return output.Failure(err)
}

func interrupted(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func creationCancelled(err error) error {
	return &report.Detail{
		Title: "creation cancelled",
		Lines: []string{"No manifest was written."},
		Cause: err,
	}
}

// createResolveFailure explains a creation that stopped before writing
// documents.
func createResolveFailure(output *installOutput, failure *operation.CreateResolveFailure, err error) error {
	if interrupted(err) {
		return creationCancelled(err)
	}
	detail := &report.Detail{
		Title: "could not create the " + createProductTitle(string(failure.Product)) + " server",
		Lines: []string{
			"Directory: " + displayCreateLocation(failure.Workspace, output.inv.Directory),
			"Minecraft: " + versionLabel(failure.Minecraft),
			"Server version: " + versionLabel(failure.Selector),
		},
		Cause: err,
	}
	if inner := createErrorDetail(output, failure.Err); inner != nil {
		detail.Lines = append(detail.Lines, inner.Lines...)
		detail.Hint = inner.Hint
	} else {
		detail.Lines = append(detail.Lines, failure.Err.Error())
	}
	if detail.Hint == "" {
		switch failure.Product {
		case serverpkg.ProductPaper:
			detail.Hint = "Paper versions are build numbers; try 232, stable, or any."
		case serverpkg.ProductPurpur:
			detail.Hint = "Purpur versions are build numbers or latest."
		case serverpkg.ProductUnknown, serverpkg.ProductMinecraft,
			serverpkg.ProductFabric, serverpkg.ProductQuilt,
			serverpkg.ProductForge, serverpkg.ProductNeoForge,
			serverpkg.ProductMCDReforged, serverpkg.ProductCraftBukkit,
			serverpkg.ProductSpigot, serverpkg.ProductFolia,
			serverpkg.ProductLeaves, serverpkg.ProductArclight,
			serverpkg.ProductArclightForge, serverpkg.ProductArclightNeoForge,
			serverpkg.ProductArclightFabric, serverpkg.ProductCatServer,
			serverpkg.ProductYouer, serverpkg.ProductSpongeVanilla,
			serverpkg.ProductSpongeForge, serverpkg.ProductSpongeNeo,
			serverpkg.ProductBungeeCord, serverpkg.ProductVelocity,
			serverpkg.ProductWaterfall, serverpkg.ProductReaper,
			serverpkg.ProductLeaf, serverpkg.ProductDivine,
			serverpkg.ProductPufferfish:
			detail.Hint = "Check the server software version and the Minecraft version, then retry."
		default:
			detail.Hint = "Check the server software version and the Minecraft version, then retry."
		}
	}
	return detail
}

// createPublishFailure explains a creation that could not write its documents.
func createPublishFailure(output *installOutput, failure *operation.CreatePublishFailure, err error) error {
	detail := &report.Detail{
		Title: "could not write the server directory",
		Lines: []string{"Directory: " + displayCreatePath(failure.Workspace, output.inv.Directory)},
		Cause: err,
	}
	if failure.ManifestWritten {
		detail.Lines = append(detail.Lines, "lucy.yaml was written, but lucy-lock.yaml was not.")
		detail.Hint = "Run " + createInstallCommand(failure.Workspace, output.inv.Directory) + " to finish resolving the lock."
	} else {
		detail.Lines = append(detail.Lines, "No manifest or lock was written.")
		detail.Hint = "Check that the directory is writable and try again."
	}
	detail.Lines = append(detail.Lines, failure.Err.Error())
	return detail
}

// createRegistrationFailure explains a published workspace that the registry
// did not accept.
func createRegistrationFailure(output *installOutput, failure *operation.CreateRegistrationFailure, err error) error {
	return &report.Detail{
		Title: "the server directory was created but it was not registered",
		Lines: []string{
			"Directory: " + displayCreateLocation(failure.Workspace, output.inv.Directory),
			"lucy.yaml and lucy-lock.yaml were written.",
			failure.Err.Error(),
		},
		Hint:  "Fix the server registry or the workspace name, then run lucy install again.",
		Cause: err,
	}
}

// createInstallFailure explains a published workspace whose installation
// failed.
func createInstallFailure(output *installOutput, failure *operation.CreateInstallFailure, err error) error {
	detail := &report.Detail{
		Title: "the server directory was created but installation failed",
		Lines: []string{
			"Directory: " + displayCreateLocation(failure.Workspace, output.inv.Directory),
			"lucy.yaml and lucy-lock.yaml were written.",
		},
		Cause: err,
	}
	if interrupted(err) {
		detail.Title = "installation interrupted"
		detail.Lines = append(detail.Lines, "The server directory was created; installation did not finish.")
	}
	if _, committed := errors.AsType[*install.CommittedError](failure.Err); committed {
		detail.Title = "the server directory was created but provisioning was interrupted"
		detail.Lines = append(detail.Lines, "The installation was committed; file provisioning did not finish.")
	}
	if inner := createErrorDetail(output, failure.Err); inner != nil {
		detail.Lines = append(detail.Lines, inner.Lines...)
		detail.Hint = inner.Hint
	} else {
		detail.Lines = detailLines(output.processLogNote(), append(detail.Lines, failure.Err.Error())...)
	}
	if detail.Hint == "" {
		detail.Hint = "Run " + createInstallCommand(failure.Workspace, output.inv.Directory) + " to finish."
	}
	message := failure.Err.Error()
	switch {
	case errors.Is(failure.Err, bootstrap.ErrNoJava):
		detail.Hint = "Run " + createInstallCommand(failure.Workspace, output.inv.Directory) +
			" --java to install the Java runtime the server asks for."
	case strings.Contains(message, "unowned or modified output conflict"):
		detail.Hint = "Move the existing file out of the way, or run lucy init to adopt the existing server."
	case strings.Contains(message, "stop the running Minecraft server"):
		detail.Hint = "Stop the server, then run " + createInstallCommand(failure.Workspace, output.inv.Directory) + "."
	}
	return detail
}

func createSummaryLines(result *operation.CreateResult, theme style.Theme, base string) []string {
	path := displayCreateLocation(result.Workspace, base)
	title := createProductTitle(string(result.Server.Product))
	minecraft := string(result.Server.Minecraft)
	coreVersion := string(result.Server.Version)
	if coreVersion == "" {
		coreVersion = minecraft
	}
	var headline string
	custom := result.Manifest != nil && result.Manifest.Server.Core.Repository != ""
	switch {
	case result.Server.Product == serverpkg.ProductMinecraft:
		headline = theme.Success("✓") + " Created a Minecraft " + minecraft + " server"
	case custom:
		headline = theme.Success("✓") + " Created " + title + " " +
			coreVersion + " for Minecraft " + minecraft
	default:
		headline = theme.Success("✓") + " Created " + title + " " + coreVersion +
			" for Minecraft " + minecraft
	}
	if path != "" {
		headline += " in " + path
	}
	written := "Wrote lucy.yaml"
	if result.ReplacedManifest {
		written = "Replaced lucy.yaml"
	}
	if result.PublishedLock {
		written += " and lucy-lock.yaml"
	} else {
		written += " (lucy-lock.yaml unchanged)"
	}
	lines := []string{headline, theme.Muted("  " + written)}
	if result.Installed {
		switch files := result.Files.Created + result.Files.Replaced; files {
		case 0:
			lines = append(lines, theme.Muted("  Server files are current"))
		default:
			lines = append(lines, theme.Muted("  Installed "+countLabel(files, "file")))
		}
		if result.Files.Removed > 0 {
			lines = append(lines, theme.Muted("  Removed "+countLabel(result.Files.Removed, "file")))
		}
		if line := displacedFilesLine(len(result.Files.Displaced)); line != "" {
			lines = append(lines, theme.Muted(line))
		}
	} else {
		lines = append(lines, "  "+theme.Note("Next:")+" "+createInstallCommand(result.Workspace, base))
	}
	return lines
}

func createInstallCommand(workspace, base string) string {
	path := displayCreatePath(workspace, base)
	if path == "." || path == "" {
		return "lucy install"
	}
	if !filepath.IsAbs(path) {
		path = "./" + path
	}
	return "cd " + shell.Quote(path) + " && lucy install"
}

func displacedFilesLine(count int) string {
	if count == 0 {
		return ""
	}
	noun := "files"
	if count == 1 {
		noun = "file"
	}
	return fmt.Sprintf("  Kept %d replaced %s in %s/", count, noun, workspacewrite.DisplacedRoot)
}

func versionLabel(value version.Version) string {
	if text := strings.TrimSpace(value.String()); text != "" {
		return text
	}
	return "any"
}

// createErrorDetail uses the install presenter's richer failure mapping, then
// falls back to the generic resolution detail.
func createErrorDetail(output *installOutput, err error) *report.Detail {
	if inner := output.Failure(err); inner != nil {
		if detail, ok := errors.AsType[*report.Detail](inner); ok {
			return detail
		}
	}
	return errorDetail(err)
}
