package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/log"
	"github.com/mclucy/lucy/resolve"
	"github.com/mclucy/lucy/terminal/report"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

// installOutput adapts operation traces and results to the command presenter.
type installOutput struct {
	*Output
	input io.Reader

	spool *log.ProcessSpool

	note  string
	noted bool

	phase           install.PhaseKind
	phaseCount      int
	phaseTotal      int
	resolved        int
	pending         int
	rejected        int
	rejectedProject string
	fetchedBytes    int64
	// activeFetches keeps received bytes per transfer name. Archive workers
	// may start and finish several transfers interleaved, so one current
	// transfer cannot attribute the bytes that end. Transfers that share a
	// name use a FIFO slot each; a producer that passes the logical artifact
	// path gives every slot a distinct key and exact accounting.
	activeFetches map[string][]int64
	fetchedFiles  int
}

func newInstallOutput(cmd *cobra.Command, inv *Invocation) *installOutput {
	return NewOutput(cmd, inv, Operation).installProgress()
}

func (o *Output) installProgress() *installOutput {
	o.Progress()
	return &installOutput{
		Output: o,
		input:  o.cmd.InOrStdin(),
		spool:  log.NewProcessSpool(o.cmd.Name(), o.inv.Logger),
	}
}

// Trace returns the hooks the operation reports through.
func (o *installOutput) Trace() *install.Trace {
	trace := &install.Trace{
		PhaseStarted:  o.phaseStarted,
		PhaseProgress: o.phaseProgress,
		PhaseDone:     o.phaseDone,
		FetchStarted:  o.fetchStarted,
		FetchProgress: o.fetchProgress,
		FetchDone:     o.fetchDone,
		ProcessOutput: processTee{area: processLog{o}, spool: o.spool},
		Resolve: resolve.Trace{
			State:    o.resolveState,
			Rejected: o.resolveRejected,
		},
	}
	return trace
}

func (o *installOutput) phaseStarted(name install.PhaseKind) {
	o.phase = name
	o.phaseCount = 0
	o.phaseTotal = 0
	o.resolved = 0
	o.pending = 0
	o.rejected = 0
	o.rejectedProject = ""
	o.fetchedFiles = 0
	o.renderer.PhaseStarted(phaseLabel(name))
}

// phaseProgress reports bounded work inside the active phase. A late update
// from a phase that already ended is dropped, so a status line can never
// outlive the completion that replaced it.
func (o *installOutput) phaseProgress(name install.PhaseKind, count, total int) {
	if name != o.phase {
		return
	}
	o.phaseCount = count
	o.phaseTotal = total
	o.updateStatus()
}

func (o *installOutput) phaseDone(phase install.PhaseInfo) {
	o.phase = install.PhaseNone
	o.phaseCount = 0
	o.phaseTotal = 0
	// An empty text ends the phase without printing: a phase whose outcome
	// has no prose must still clear the live area.
	o.renderer.PhaseDone(phaseText(phase), phase.Elapsed)
}

func (o *installOutput) fetchStarted(name string, size int64) {
	if o.activeFetches == nil {
		o.activeFetches = map[string][]int64{}
	}
	o.activeFetches[name] = append(o.activeFetches[name], 0)
	o.renderer.Download(name, 0, size)
	o.updateStatus()
}

func (o *installOutput) fetchProgress(name string, read, total int64) {
	if o.activeFetches == nil {
		o.activeFetches = map[string][]int64{}
	}
	slots := o.activeFetches[name]
	if len(slots) == 0 {
		slots = []int64{read}
	} else {
		slots[len(slots)-1] = read
	}
	o.activeFetches[name] = slots
	o.renderer.Download(name, read, total)
	o.updateStatus()
}

func (o *installOutput) fetchDone(name string, _ bool) {
	if slots := o.activeFetches[name]; len(slots) > 0 {
		o.fetchedBytes += slots[0]
		slots = slots[1:]
		if len(slots) == 0 {
			delete(o.activeFetches, name)
		} else {
			o.activeFetches[name] = slots
		}
	}
	o.fetchedFiles++
	o.renderer.DownloadDone()
	o.updateStatus()
}

func (o *installOutput) resolveState(resolved, pending int) {
	o.resolved = resolved
	o.pending = pending
	o.updateStatus()
}

func (o *installOutput) resolveRejected(project, _, _ string) {
	o.rejected++
	o.rejectedProject = project
	o.updateStatus()
}

func (o *installOutput) updateStatus() {
	if o.phase == install.PhaseNone {
		return
	}
	o.renderer.Status(o.statusText())
}

// activeBytes sums the transfers still running. Completed transfers move into
// fetchedBytes, so interleaved archive workers never double count.
func (o *installOutput) activeBytes() int64 {
	var bytes int64
	for _, slots := range o.activeFetches {
		for _, read := range slots {
			bytes += read
		}
	}
	return bytes
}

func (o *installOutput) statusText() string {
	var parts []string
	if o.phase == install.PhaseResolvePackages {
		parts = append(
			parts,
			fmt.Sprintf("%d resolved", o.resolved),
			fmt.Sprintf("%d pending", o.pending),
		)
	}
	if o.phase == install.PhaseWriteFiles && o.fetchedFiles > 0 {
		label := fmt.Sprintf("%d files", o.fetchedFiles)
		if o.fetchedFiles == 1 {
			label = "1 file"
		}
		parts = append(parts, label)
	}
	if o.phaseTotal > 0 {
		switch o.phase {
		case install.PhaseClassify:
			parts = append(parts, fmt.Sprintf("%d of %d mod files", o.phaseCount, o.phaseTotal))
		case install.PhaseStagePackages:
			parts = append(parts, fmt.Sprintf("%d of %d packages", o.phaseCount, o.phaseTotal))
		case install.PhaseProcessors:
			parts = append(parts, fmt.Sprintf("%d of %d processors", o.phaseCount, o.phaseTotal))
		case install.PhaseNone, install.PhaseResolveServer,
			install.PhaseResolvePackages, install.PhaseIdentify,
			install.PhaseAdopt, install.PhaseRestoreBootstrap,
			install.PhaseInstall, install.PhaseDownloadPack,
			install.PhaseDownloadArchive, install.PhaseWriteFiles,
			install.PhasePrepareLoader, install.PhaseRunLoader,
			install.PhaseRuntimeImage:
		}
	}
	if fetched := o.fetchedBytes + o.activeBytes(); fetched > 0 {
		parts = append(parts, style.FormatBytesDecimal(fetched)+" fetched")
	}
	if o.rejectedProject != "" {
		parts = append(parts, fmt.Sprintf("%d builds of %s rejected", o.rejected, o.rejectedProject))
	}
	return strings.Join(parts, ", ")
}

func (o *installOutput) prepareResult(result *install.Result) *install.Result {
	if result != nil {
		result.Warnings = append(result.Warnings, warningMessages(javaWarnings(result.Java))...)
		if o.JSON() {
			result.Warnings = append(result.Warnings, o.Warnings()...)
		}
	}
	return result
}

func (o *installOutput) Render(result *install.Result) error {
	return o.Output.Render(o.prepareResult(result), nil, func() error {
		return renderInstallResult(o.cmd, o.Output, nil, result)
	})
}

func renderInstallResult(_ *cobra.Command, o *Output, _ []string, result *install.Result) error {
	if result == nil {
		return nil
	}
	o.Progress()
	if !result.Changed() {
		if !result.PublishedManifest && !result.PublishedLock {
			line := o.inv.Theme.Success("✓") + " Already up to date"
			if result.TotalPackages > 0 {
				line = o.inv.Theme.Success("✓") + " " +
					packageCountLabel(result.TotalPackages) + " already up to date"
			}
			o.renderer.Println(line)
		}
	} else {
		var changes []string
		if _, upgraded := result.Server.Change.(install.Upgraded); upgraded {
			changes = append(changes, serverChangeLine(result.Server, o.inv.Theme))
		}
		changes = append(changes, packageChangeLines(result.Packages, o.inv.Theme)...)
		if len(changes) > 0 {
			o.renderer.Println(append([]string{""}, changes...)...)
		}
	}
	if line := displacedFilesLine(len(result.Files.Displaced)); line != "" {
		o.renderer.Println(o.inv.Theme.Muted(line))
	}
	if trailer := publicationLine(result, o.inv.Theme); trailer != "" {
		o.renderer.Println("", trailer)
	}
	// Flush the summary before warnings so the two surfaces cannot interleave.
	o.renderer.Close()
	for _, warning := range result.Warnings {
		o.warn(errors.New(warning))
	}
	for _, diagnostic := range result.Diagnostics {
		o.warn(fmt.Errorf("%s: %s", diagnostic.Path, diagnostic.Message))
	}
	return nil
}

// Failure converts an operation error into the detail the command framework
// renders. When a subprocess ran, the retained process log is named once, in
// the returned error and in every detail built from it.
func (o *installOutput) Failure(err error) error {
	if err == nil {
		return nil
	}
	note := o.processLogNote()
	var failure *resolve.Failure
	if errors.As(err, &failure) {
		detail := resolutionDetail(failure)
		detail.Lines = append(detail.Lines, "Resolution did not change the manifest or lock.")
		return detail
	}
	var committed *install.CommittedError
	if errors.As(err, &committed) &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return &report.Detail{
			Title: "interrupted",
			Lines: detailLines(
				note,
				"The installation was committed, but file provisioning was interrupted.",
				"Run lucy install again to finish.",
			),
			Cause: err,
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &report.Detail{
			Title: "interrupted",
			Lines: detailLines(
				note,
				"The installation stopped before it committed; staged files were rolled back.",
			),
			Cause: err,
		}
	}
	if errors.Is(err, bootstrap.ErrNoJava) {
		return &report.Detail{
			Title: "no Java runtime",
			Lines: detailLines(note, err.Error()),
			Hint:  "Run lucy install --java to install the Java runtime the server asks for.",
			Cause: err,
		}
	}
	if note != "" {
		return fmt.Errorf("%w\n%s", err, note)
	}
	return err
}

// processLogNote retains the process log and returns the sentence that names
// it. It returns an empty string when no subprocess ran, so unrelated
// failures stay unchanged. The first call fixes the sentence, so a presenter
// that adapts the failure again names the same file. A log that dropped output
// says so instead of claiming it saved everything observed.
func (o *installOutput) processLogNote() string {
	if o.noted {
		return o.note
	}
	o.noted = true
	retained, ok := o.spool.Retain()
	if !ok {
		return ""
	}
	observed := style.FormatBytesDecimal(retained.Observed)
	if retained.Truncated {
		o.note = fmt.Sprintf(
			"Subprocess output (%s observed) is incomplete: %s holds %s",
			observed,
			retained.Path,
			style.FormatBytesDecimal(retained.Stored),
		)
		return o.note
	}
	o.note = fmt.Sprintf(
		"Subprocess output (%s) saved to %s",
		observed,
		retained.Path,
	)
	return o.note
}

// Close ends the command's output lifetime. The progress area stops and an
// unretained process log is discarded, so a surviving file is always evidence
// of a failure.
func (o *installOutput) Close() {
	o.Output.Close()
	o.spool.Discard()
}

// EndProgress closes the progress area only. A prompt or plain report owns the
// terminal while the command keeps running, and the process log is kept for
// the steps that follow.
func (o *installOutput) EndProgress() {
	o.Output.Close()
}

// detailLines appends the process log note to the fixed lines of a failure
// detail, so a human rendering and a machine document name the same evidence.
func detailLines(note string, lines ...string) []string {
	if note == "" {
		return lines
	}
	return append(lines, note)
}

// processLog forwards subprocess output to the current progress area, which
// changes when a Java installation suspends it.
type processLog struct{ o *installOutput }

func (l processLog) Write(data []byte) (int, error) {
	return l.o.renderer.LogWriter().Write(data)
}

// processTee streams subprocess output to the progress area and to the
// retained process log. Section markers reach only the log, because the
// command line they name already narrates on the terminal.
type processTee struct {
	area  io.Writer
	spool *log.ProcessSpool
}

func (t processTee) Write(data []byte) (int, error) {
	written, err := t.area.Write(data)
	if err != nil {
		return written, err
	}
	return t.spool.Write(data)
}

func (t processTee) Section(label string) {
	t.spool.Section(label)
}

func warningMessages(warnings []error) []string {
	messages := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning != nil {
			messages = append(messages, warning.Error())
		}
	}
	return messages
}

func phaseLabel(name install.PhaseKind) string {
	switch name {
	case install.PhaseResolveServer:
		return "Resolving server"
	case install.PhaseResolvePackages:
		return "Resolving packages"
	case install.PhaseIdentify:
		return "Identifying the installed server"
	case install.PhaseAdopt:
		return "Adopting installed packages"
	case install.PhaseStagePackages:
		return "Staging packages"
	case install.PhaseRestoreBootstrap:
		return "Restoring the bootstrap snapshot"
	case install.PhaseInstall:
		return "Installing"
	case install.PhaseDownloadPack:
		return "Downloading the modpack"
	case install.PhaseDownloadArchive:
		return "Downloading the archive"
	case install.PhaseWriteFiles:
		return "Writing server files"
	case install.PhaseClassify:
		return "Classifying installed mods"
	case install.PhasePrepareLoader:
		return "Preparing the loader"
	case install.PhaseProcessors:
		return "Running installer processors"
	case install.PhaseRunLoader:
		return "Running the loader installer"
	case install.PhaseRuntimeImage:
		return "Runtime image"
	case install.PhaseNone:
		return ""
	}
	return ""
}

func phaseText(phase install.PhaseInfo) string {
	switch phase.Name {
	case install.PhaseResolveServer:
		if phase.Version == "" {
			return fmt.Sprintf("Resolved %s", phase.Product)
		}
		return fmt.Sprintf(
			"Resolved %s %s for Minecraft %s",
			phase.Product,
			phase.Version,
			phase.Minecraft,
		)
	case install.PhaseResolvePackages:
		if phase.Count == 0 && phase.Total == 0 {
			return ""
		}
		if phase.Total > 0 && phase.Count > phase.Total {
			return fmt.Sprintf(
				"Resolved %d packages (%d requested, %d dependencies)",
				phase.Count,
				phase.Total,
				phase.Count-phase.Total,
			)
		}
		return fmt.Sprintf("Resolved %d packages", phase.Count)
	case install.PhaseIdentify:
		return "Identified the installed server"
	case install.PhaseClassify:
		if phase.Total == 0 {
			return ""
		}
		if phase.Count == phase.Total {
			if phase.Count == 1 {
				return "Kept 1 mod file"
			}
			return fmt.Sprintf("Kept all %d mod files", phase.Count)
		}
		return fmt.Sprintf(
			"Kept %d of %d mod files",
			phase.Count,
			phase.Total,
		)
	case install.PhasePrepareLoader:
		return "Prepared the loader"
	case install.PhaseRestoreBootstrap:
		return fmt.Sprintf("Restored %d bootstrap files without running the installer", phase.Count)
	case install.PhaseProcessors:
		if phase.Count == 0 {
			return ""
		}
		if phase.Total > 0 && phase.Count < phase.Total {
			return fmt.Sprintf(
				"Ran %d of %d installer processors",
				phase.Count,
				phase.Total,
			)
		}
		if phase.Count == 1 {
			return "Ran 1 installer processor"
		}
		return fmt.Sprintf("Ran %d installer processors", phase.Count)
	case install.PhaseStagePackages:
		if phase.Count == 0 {
			return ""
		}
		if phase.Total > 0 && phase.Count < phase.Total {
			return fmt.Sprintf(
				"Staged %d of %d packages",
				phase.Count,
				phase.Total,
			)
		}
		if phase.Count == 1 {
			return "Staged 1 package"
		}
		return fmt.Sprintf("Staged %d packages", phase.Count)
	case install.PhaseDownloadPack:
		return "Downloaded the modpack"
	case install.PhaseDownloadArchive:
		return "Downloaded the archive"
	case install.PhaseWriteFiles:
		if phase.Count == 0 {
			return ""
		}
		if phase.Count == 1 {
			return "Wrote 1 server file"
		}
		return fmt.Sprintf("Wrote %d server files", phase.Count)
	case install.PhaseRunLoader:
		return "Ran the loader installer"
	case install.PhaseAdopt:
		if phase.Total == 0 {
			return ""
		}
		if phase.Count == phase.Total {
			if phase.Count == 1 {
				return "Adopted 1 installed file"
			}
			return fmt.Sprintf("Adopted %d installed files", phase.Count)
		}
		return fmt.Sprintf(
			"Adopted %d of %d installed files",
			phase.Count,
			phase.Total,
		)
	case install.PhaseInstall:
		if phase.Count == 0 {
			return ""
		}
		if phase.Count == 1 {
			return "Installed 1 file"
		}
		return fmt.Sprintf("Installed %d files", phase.Count)
	case install.PhaseRuntimeImage:
		return "Runtime image"
	case install.PhaseNone:
		return ""
	}
	return ""
}

func serverChangeLine(change install.ServerChange, theme style.Theme) string {
	version := string(change.Version)
	if upgraded, ok := change.Change.(install.Upgraded); ok {
		version = fmt.Sprintf("%s → %s", upgraded.Previous, change.Version)
	}
	return fmt.Sprintf(
		"  %s %s %s",
		changeGlyph(change.Change, theme),
		change.Product,
		version,
	)
}

func packageChangeLines(changes []install.PackageChange, theme style.Theme) []string {
	width := 0
	for _, change := range changes {
		width = max(width, len(change.Name))
	}
	lines := make([]string, 0, len(changes))
	for _, change := range changes {
		version := string(change.Version)
		switch value := change.Change.(type) {
		case install.Added, install.Removed, install.Unchanged:
		case install.Upgraded:
			version = fmt.Sprintf("%s → %s", value.Previous, change.Version)
		case install.Downgraded:
			version = fmt.Sprintf("%s → %s", value.Previous, change.Version)
		case install.Changed:
			version = fmt.Sprintf("%s → %s", value.Previous, change.Version)
		case install.Rebuilt:
			if value.PreviousReleaseID != "" && change.ReleaseID != "" && value.PreviousReleaseID != change.ReleaseID {
				version = fmt.Sprintf("%s (build %s → %s)", change.Version, value.PreviousReleaseID, change.ReleaseID)
			} else {
				version = fmt.Sprintf("%s (build changed)", change.Version)
			}
		}
		line := fmt.Sprintf(
			"  %s %-*s  %s",
			changeGlyph(change.Change, theme),
			width,
			change.Name,
			version,
		)
		if _, added := change.Change.(install.Added); added && !change.Direct && len(change.RequiredBy) > 0 {
			line += "   " + theme.Muted("dependency of "+joinLimited(change.RequiredBy, 2))
		}
		lines = append(lines, line)
	}
	return lines
}

func changeGlyph(change install.Change, theme style.Theme) string {
	switch change.(type) {
	case install.Added:
		return theme.Success("+")
	case install.Removed:
		return theme.Failure("-")
	case install.Upgraded:
		return theme.Warning("~")
	case install.Downgraded:
		return theme.Failure("v")
	case install.Rebuilt:
		return theme.Warning("r")
	case install.Changed:
		return theme.Warning("!")
	case install.Unchanged:
		return " "
	}
	return " "
}

func joinLimited(values []string, limit int) string {
	if len(values) <= limit {
		return strings.Join(values, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(values[:limit], ", "), len(values)-limit)
}

func pluralBuilds(count int) string {
	if count == 1 {
		return "1 build"
	}
	return fmt.Sprintf("%d builds", count)
}

func packageCountLabel(count int) string {
	if count == 1 {
		return "1 package"
	}
	return fmt.Sprintf("%d packages", count)
}

func publicationLine(result *install.Result, theme style.Theme) string {
	switch {
	case result.PublishedManifest && result.PublishedLock:
		return theme.Muted("Updated lucy.yaml and lucy-lock.yaml")
	case result.PublishedManifest:
		return theme.Muted("Updated lucy.yaml")
	case result.PublishedLock:
		return theme.Muted("Updated lucy-lock.yaml")
	default:
		return ""
	}
}

func resolutionDetail(failure *resolve.Failure) *report.Detail {
	detail := &report.Detail{Cause: failure}
	if failure.Aborted {
		detail.Title = failure.Error()
		if failure.Project != "" {
			detail.Lines = append(detail.Lines, fmt.Sprintf(
				"%s rejected %d builds for Minecraft %s on %s before the search stopped",
				failure.Project,
				failure.Candidates,
				failure.Minecraft,
				failure.Ecosystem,
			))
			appendRejectionGroups(detail, failure)
		}
		return detail
	}
	versionOnly := len(failure.Groups) == 1
	var mismatch resolve.RejectedVersionMismatch
	if versionOnly {
		mismatch, versionOnly = failure.Groups[0].Rejection.(resolve.RejectedVersionMismatch)
	}
	if versionOnly {
		group := failure.Groups[0]
		detail.Title = fmt.Sprintf("%s has no build matching %q", failure.Project, mismatch.Selector)
		if failure.Candidates > 0 {
			detail.Lines = append(detail.Lines, fmt.Sprintf(
				"%d builds exist for Minecraft %s on %s",
				failure.Candidates,
				failure.Minecraft,
				failure.Ecosystem,
			))
		}
		if group.FirstVersion != "" && group.LastVersion != "" && group.FirstVersion != group.LastVersion {
			detail.Lines = append(detail.Lines, group.FirstVersion+" … "+group.LastVersion)
		}
		if group.FirstVersion != "" {
			detail.Hint = fmt.Sprintf("lucy add %s@%s", failure.Project, group.FirstVersion)
		}
		return detail
	}
	if constraint, ok := serverConstraint(failure.Groups); ok {
		detail.Title = fmt.Sprintf(
			"%s requires %s %s, but this server runs %s",
			constraint.RequiredBy,
			constraint.Dependency,
			constraint.Constraint,
			constraint.Selected,
		)
		detail.Lines = append(detail.Lines, fmt.Sprintf(
			"no build of %s for Minecraft %s on %s can change it",
			failure.Project,
			failure.Minecraft,
			failure.Ecosystem,
		))
		appendRejectionGroups(detail, failure)
		return detail
	}
	detail.Title = fmt.Sprintf("no build of %s works on this server", failure.Project)
	if failure.Candidates > 0 {
		detail.Lines = append(detail.Lines, fmt.Sprintf(
			"checked %d builds for Minecraft %s on %s",
			failure.Candidates,
			failure.Minecraft,
			failure.Ecosystem,
		))
	}
	appendRejectionGroups(detail, failure)
	return detail
}

// serverConstraint returns the requirement the server itself fails to satisfy.
// No candidate can change it, so it is the cause of the failure.
func serverConstraint(groups []resolve.RejectionGroup) (resolve.ModuleProblem, bool) {
	for _, group := range groups {
		if server, ok := group.Rejection.(resolve.RejectedServer); ok {
			return server.Problem, true
		}
	}
	return resolve.ModuleProblem{}, false
}

// appendRejectionGroups reports each aggregated rejection on its own line.
func appendRejectionGroups(detail *report.Detail, failure *resolve.Failure) {
	for _, group := range failure.Groups {
		text := group.Rejection.Describe()
		_, empty := group.Rejection.(resolve.RejectedEmpty)
		_, modules := group.Rejection.(resolve.ModuleRejection)
		switch {
		case empty:
			detail.Lines = append(detail.Lines, text)
		case modules:
			prefix := pluralBuilds(group.Count)
			if group.Count == failure.Candidates {
				prefix = fmt.Sprintf("all %d", group.Count)
			}
			detail.Lines = append(detail.Lines, prefix+": "+text)
		default:
			detail.Lines = append(detail.Lines, pluralBuilds(group.Count)+": "+text)
		}
	}
}
