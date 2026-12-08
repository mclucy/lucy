package cli

import (
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/mclucy/lucy/internal/selfupdate"
	"github.com/spf13/cobra"
)

const (
	flagSelfUpdateCheck = "check"
	flagSelfUpdateForce = "force"
)

// BuildInfo identifies the running binary for commands that reason about
// releases. The root wiring supplies it from linker flags.
type BuildInfo struct {
	Version  string
	Commit   string
	Official bool
}

type selfUpdateDocument struct {
	Schema          int      `json:"schema"`
	Kind            string   `json:"kind"`
	CurrentVersion  string   `json:"current_version"`
	CurrentCommit   string   `json:"current_commit,omitempty"`
	LatestVersion   string   `json:"latest_version,omitempty"`
	LatestChannel   string   `json:"latest_channel,omitempty"`
	LatestCommit    string   `json:"latest_commit,omitempty"`
	UpdateAvailable bool     `json:"update_available"`
	Action          string   `json:"action"`
	Asset           string   `json:"asset,omitempty"`
	Checksum        string   `json:"checksum,omitempty"`
	Executable      string   `json:"executable,omitempty"`
	ReleaseURL      string   `json:"release_url,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

// NewSelfUpdateCommand replaces the running binary from the published release
// manifest.
func NewSelfUpdateCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
	build BuildInfo,
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "self-update",
		Short: "Update the lucy binary",
		Long: "Update the lucy binary in place from the published release manifest. " +
			"Installations managed by Homebrew, Go, Docker, or Nix update through their manager.",
		Args: cobra.NoArgs,
	}
	cmd.Flags().Bool(
		flagSelfUpdateCheck,
		false,
		"Report the available release without changing the binary",
	)
	cmd.Flags().Bool(
		flagSelfUpdateForce,
		false,
		"Reinstall the selected release over a non-release build or the same version",
	)
	return (Command[selfUpdateDocument]{
		Cobra: cmd,
		Sink:  Operation,
		Run: func(cmd *cobra.Command, out *Output, args []string) (selfUpdateDocument, error) {
			return actionSelfUpdate(cmd, out, inv, apps, build)
		},
		Text: renderSelfUpdate,
	}).Register(contracts, inv)
}

func actionSelfUpdate(
	cmd *cobra.Command,
	out *Output,
	inv *Invocation,
	apps AppProvider,
	build BuildInfo,
) (selfUpdateDocument, error) {
	check, _ := cmd.Flags().GetBool(flagSelfUpdateCheck)
	force, _ := cmd.Flags().GetBool(flagSelfUpdateForce)
	if check && force {
		return selfUpdateDocument{}, fmt.Errorf(
			"--%s cannot be combined with --%s",
			flagSelfUpdateCheck,
			flagSelfUpdateForce,
		)
	}
	ctx := cmd.Context()
	machine, err := apps()
	if err != nil {
		return selfUpdateDocument{}, err
	}
	service := selfupdate.New(
		machine.Network,
		inv.Logger,
		filepath.Join(filepath.Dir(machine.Paths.Cache), "self-update.lock"),
	)
	options := selfupdate.Options{
		Version:  build.Version,
		Commit:   build.Commit,
		Official: build.Official,
		Force:    force,
	}
	if check {
		result, err := service.Check(ctx, options)
		if err != nil {
			return selfUpdateDocument{}, err
		}
		return selfUpdateResult(result, "checked"), nil
	}
	progress := out.Progress()
	options.OnResolved = func(result *selfupdate.Result) {
		fmt.Fprintf(
			out.Human(),
			"Updating lucy %s → %s (%s/%s)\n",
			selfUpdateVersionLabel(result.CurrentVersion),
			result.LatestVersion,
			runtime.GOOS,
			runtime.GOARCH,
		)
	}
	options.Progress = progress.Download
	result, err := service.Apply(ctx, options)
	progress.DownloadDone()
	if err != nil {
		return selfUpdateDocument{}, err
	}
	action := result.Action
	if action != "updated" {
		action = "up-to-date"
	}
	return selfUpdateResult(result, action), nil
}

func selfUpdateResult(result *selfupdate.Result, action string) selfUpdateDocument {
	return selfUpdateDocument{
		Schema:          1,
		Kind:            "self-update",
		CurrentVersion:  result.CurrentVersion,
		CurrentCommit:   result.CurrentCommit,
		LatestVersion:   result.LatestVersion,
		LatestChannel:   result.LatestChannel,
		LatestCommit:    result.LatestCommit,
		UpdateAvailable: result.UpdateAvailable,
		Action:          action,
		Asset:           result.Asset,
		Checksum:        result.Checksum,
		Executable:      result.Executable,
		ReleaseURL:      result.ReleaseURL,
		Warnings:        result.Notes,
	}
}

func renderSelfUpdate(
	_ *cobra.Command,
	out *Output,
	_ []string,
	result selfUpdateDocument,
) error {
	writer := out.Human()
	switch {
	case result.Action == "updated":
		fmt.Fprintf(
			writer,
			"%s Updated lucy %s → %s\n",
			out.inv.Theme.Success("✓"),
			selfUpdateVersionLabel(result.CurrentVersion),
			result.LatestVersion,
		)
		fmt.Fprintln(writer, "  "+out.inv.Theme.Muted(result.Executable))
	case result.UpdateAvailable:
		fmt.Fprintf(
			writer,
			"lucy %s is available (current: %s).\n",
			result.LatestVersion,
			selfUpdateVersionLabel(result.CurrentVersion),
		)
	default:
		fmt.Fprintf(
			writer,
			"lucy %s is up to date.\n",
			selfUpdateVersionLabel(result.CurrentVersion),
		)
	}
	for _, note := range result.Warnings {
		out.Info(note)
	}
	return nil
}

func selfUpdateVersionLabel(version string) string {
	if version == "" {
		return "unknown"
	}
	return version
}
