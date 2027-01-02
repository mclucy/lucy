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
	backtracking    bool
	fetchedBytes    int64
	// activeFetches keeps received bytes per transfer name. Archive workers
	// may start and finish several transfers interleaved, so one current
	// transfer cannot attribute the bytes that end. Transfers that share a
	// name use a FIFO slot each; a producer that passes the logical artifact
	// path gives every slot a distinct key and exact accounting.
	activeFetches map[string][]int64
	fetchedFiles  int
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
	return &install.Trace{
		PhaseStarted:  o.phaseStarted,
		PhaseProgress: o.phaseProgress,
		PhaseDone:     o.phaseDone,
		FetchStarted:  o.fetchStarted,
		FetchProgress: o.fetchProgress,
		FetchDone:     o.fetchDone,
		ProcessOutput: processTee{area: processLog{o}, spool: o.spool},
		Resolve: resolve.Trace{
			State:            o.resolveState,
			Rejected:         o.resolveRejected,
			ModuleRejected:   o.moduleRejected,
			SelectionChanged: o.selectionChanged,
		},
	}
}

func (o *installOutput) phaseStarted(name install.PhaseKind) {
	o.phase = name
	o.phaseCount, o.phaseTotal = 0, 0
	o.resolved, o.pending = 0, 0
	o.rejected, o.rejectedProject = 0, ""
	o.backtracking = false
	o.fetchedFiles = 0
	o.renderer.PhaseStarted(phaseStyles[name].label)
}

// phaseProgress reports bounded work inside the active phase. A late update
// from a phase that already ended is dropped, so a status line can never
// outlive the completion that replaced it.
func (o *installOutput) phaseProgress(name install.PhaseKind, count, total int) {
	if name == o.phase {
		o.phaseCount, o.phaseTotal = count, total
		o.updateStatus()
	}
}

func (o *installOutput) phaseDone(phase install.PhaseInfo) {
	o.phase = install.PhaseNone
	o.phaseCount, o.phaseTotal = 0, 0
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
		if slots = slots[1:]; len(slots) == 0 {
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
	o.resolved, o.pending = resolved, pending
	o.updateStatus()
}

func (o *installOutput) resolveRejected(project string, _, _ string) {
	o.rejected++
	o.rejectedProject = project
	o.updateStatus()
}

func (o *installOutput) moduleRejected(project, version string, problem resolve.ModuleProblem) {
	// Status updates are throttled. Print the first reason immediately, even
	// if the search completes before the first status line is due.
	if o.JSON() {
		return
	}
	o.resolveRejected(project, version, problem.Message)
	if o.backtracking {
		return
	}
	o.backtracking = true
	o.renderer.Println("  Backtracking from " + project + "@" + version + ": " + problem.Message)
}

func (o *installOutput) selectionChanged(
	project, rejectedVersion, selectedVersion string,
	problem resolve.ModuleProblem,
) {
	message := fmt.Sprintf(
		"Selected %s@%s instead of %s: %s",
		project,
		selectedVersion,
		rejectedVersion,
		problem.Message,
	)
	if o.JSON() {
		o.Warn(errors.New(message))
		return
	}
	o.renderer.Println("  " + message)
}

func (o *installOutput) updateStatus() {
	if o.phase != install.PhaseNone {
		o.renderer.Status(o.statusText())
	}
}

// statusText describes the active phase. Fetch bytes count completed
// transfers plus running ones, so interleaved archive workers never double
// count.
func (o *installOutput) statusText() string {
	var parts []string
	switch o.phase {
	case install.PhaseResolvePackages:
		parts = append(parts,
			fmt.Sprintf("%d resolved", o.resolved),
			fmt.Sprintf("%d pending", o.pending))
	case install.PhaseWriteFiles:
		if o.fetchedFiles > 0 {
			parts = append(parts, countLabel(o.fetchedFiles, "file"))
		}
	case install.PhaseNone, install.PhaseResolveServer, install.PhaseIdentify,
		install.PhaseAdopt, install.PhaseStagePackages,
		install.PhaseRestoreBootstrap, install.PhaseInstall,
		install.PhaseDownloadPack, install.PhaseDownloadArchive,
		install.PhaseClassify, install.PhasePrepareLoader,
		install.PhaseProcessors, install.PhaseRunLoader,
		install.PhaseRuntimeImage:
	}
	if label := phaseCounts[o.phase]; label != nil && o.phaseTotal > 0 {
		parts = append(parts, label(o.phaseCount, o.phaseTotal))
	}
	if fetched := o.fetchedBytes + o.activeBytes(); fetched > 0 {
		parts = append(parts, style.FormatBytesDecimal(fetched)+" fetched")
	}
	if o.rejectedProject != "" {
		parts = append(parts, countLabel(o.rejected, "rejection")+", last: "+o.rejectedProject)
	}
	return strings.Join(parts, ", ")
}

func (o *installOutput) activeBytes() int64 {
	var bytes int64
	for _, slots := range o.activeFetches {
		for _, read := range slots {
			bytes += read
		}
	}
	return bytes
}

func (o *installOutput) prepareResult(result *install.Result) *install.Result {
	if result != nil {
		result.Warnings = append(result.Warnings, javaWarnings(result.Java)...)
		if o.JSON() {
			result.Warnings = append(result.Warnings, o.warnings...)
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
					countLabel(result.TotalPackages, "package") + " already up to date"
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
		o.Warn(warning)
	}
	for _, diagnostic := range result.Diagnostics {
		o.Warn(fmt.Errorf("%s: %s", diagnostic.Path, diagnostic.Message))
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
	interrupted := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
	if failure, ok := errors.AsType[*resolve.Failure](err); ok && !interrupted {
		detail := resolutionDetail(failure)
		detail.Cause = err
		detail.Lines = append(detail.Lines, "Resolution did not change the manifest or lock.")
		return detail
	}
	var committed *install.CommittedError
	if interrupted {
		lines := []string{"The installation stopped before it committed; staged files were rolled back."}
		title := "interrupted"
		if errors.As(err, &committed) {
			title = "interrupted"
			lines = []string{"The installation was committed, but file provisioning was interrupted.", "Run lucy install again to finish."}
		}
		return &report.Detail{Title: title, Lines: detailLines(note, lines...), Cause: err}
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
			observed, retained.Path, style.FormatBytesDecimal(retained.Stored))
		return o.note
	}
	o.note = fmt.Sprintf("Subprocess output (%s) saved to %s", observed, retained.Path)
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
func (o *installOutput) EndProgress() { o.Output.Close() }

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

func (t processTee) Section(label string) { t.spool.Section(label) }

func warningMessages(warnings []error) []string {
	messages := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if warning != nil {
			messages = append(messages, warning.Error())
		}
	}
	return messages
}

// phaseStyle names each phase for the live line and renders its outcome.
type phaseStyle struct {
	label string
	done  string
	verb  string
	noun  string
	style countStyle
}

type countStyle uint8

const (
	// countNone renders the fixed done text.
	countNone countStyle = iota
	// countAll renders "verb N noun" or "verb N of M noun".
	countAll
	// countBounded omits a zero count and renders "always/all" totals.
	countBounded
	// countFile always names a count, singular or plural.
	countFile
)

var phaseStyles = map[install.PhaseKind]phaseStyle{
	install.PhaseResolveServer:    {label: "Resolving server"},
	install.PhaseResolvePackages:  {label: "Resolving packages"},
	install.PhaseIdentify:         {label: "Identifying the installed server", done: "Identified the installed server"},
	install.PhaseAdopt:            {label: "Adopting installed packages", verb: "Adopted", noun: "installed file", style: countAll},
	install.PhaseStagePackages:    {label: "Staging packages", verb: "Staged", noun: "package", style: countAll},
	install.PhaseRestoreBootstrap: {label: "Restoring the bootstrap snapshot"},
	install.PhaseInstall:          {label: "Installing", verb: "Installed", noun: "file", style: countBounded},
	install.PhaseDownloadPack:     {label: "Downloading the modpack", done: "Downloaded the modpack"},
	install.PhaseDownloadArchive:  {label: "Downloading the archive", done: "Downloaded the archive"},
	install.PhaseWriteFiles:       {label: "Writing server files", verb: "Wrote", noun: "server file", style: countFile},
	install.PhaseClassify:         {label: "Classifying installed mods", verb: "Kept", noun: "mod file", style: countBounded},
	install.PhasePrepareLoader:    {label: "Preparing the loader", done: "Prepared the loader"},
	install.PhaseProcessors:       {label: "Running installer processors", verb: "Ran", noun: "installer processor", style: countAll},
	install.PhaseRunLoader:        {label: "Running the loader installer", done: "Ran the loader installer"},
	install.PhaseRuntimeImage:     {label: "Runtime image", done: "Runtime image"},
}

func phaseText(info install.PhaseInfo) string {
	prose := phaseStyles[info.Name]
	switch {
	case info.Name == install.PhaseResolveServer:
		if info.Version == "" {
			return fmt.Sprintf("Resolved %s", info.Product)
		}
		return fmt.Sprintf("Resolved %s %s for Minecraft %s", info.Product, info.Version, info.Minecraft)
	case info.Name == install.PhaseResolvePackages:
		switch {
		case info.Count == 0 && info.Total == 0:
			return ""
		case info.Total > 0 && info.Count > info.Total:
			return fmt.Sprintf("Resolved %d packages (%d requested, %d dependencies)",
				info.Count, info.Total, info.Count-info.Total)
		default:
			return fmt.Sprintf("Resolved %d packages", info.Count)
		}
	case info.Name == install.PhaseRestoreBootstrap:
		return fmt.Sprintf("Restored %d bootstrap files without running the installer", info.Count)
	case info.Name == install.PhaseAdopt || info.Name == install.PhaseClassify:
		if info.Total == 0 {
			return ""
		}
		if info.Count == 0 {
			return fmt.Sprintf("%s 0 of %d %ss", prose.verb, info.Total, prose.noun)
		}
	}
	switch prose.style {
	case countNone:
	case countAll:
		return countedChange(prose.verb, info.Count, info.Total, prose.noun)
	case countBounded:
		switch {
		case info.Count == 0:
			return ""
		case info.Total > 0 && info.Count < info.Total:
			return fmt.Sprintf("%s %d of %d %ss", prose.verb, info.Count, info.Total, prose.noun)
		case info.Count == 1:
			return prose.verb + " 1 " + prose.noun
		case info.Name == install.PhaseClassify:
			return fmt.Sprintf("%s all %d %ss", prose.verb, info.Count, prose.noun)
		default:
			return fmt.Sprintf("%s %d %ss", prose.verb, info.Count, prose.noun)
		}
	case countFile:
		if info.Count == 0 {
			return ""
		}
		return prose.verb + " " + countLabel(info.Count, prose.noun)
	}
	return prose.done
}

// phaseCounts names bounded progress inside a phase.
var phaseCounts = map[install.PhaseKind]func(count, total int) string{
	install.PhaseClassify: func(c, t int) string {
		return fmt.Sprintf("%d of %d mod files", c, t)
	},
	install.PhaseStagePackages: func(c, t int) string {
		return fmt.Sprintf("%d of %d packages", c, t)
	},
	install.PhaseProcessors: func(c, t int) string {
		return fmt.Sprintf("%d of %d processors", c, t)
	},
}

// countedChange renders "Staged 1 package", "Staged 2 of 3 packages", or ""
// for no work.
func countedChange(verb string, count, total int, noun string) string {
	switch {
	case count == 0:
		return ""
	case total > 0 && count < total:
		return fmt.Sprintf("%s %d of %d %ss", verb, count, total, noun)
	case count == 1:
		return verb + " 1 " + noun
	default:
		return fmt.Sprintf("%s %d %ss", verb, count, noun)
	}
}

func serverChangeLine(change install.ServerChange, theme style.Theme) string {
	version := string(change.Version)
	if upgraded, ok := change.Change.(install.Upgraded); ok {
		version = fmt.Sprintf("%s → %s", upgraded.Previous, change.Version)
	}
	return fmt.Sprintf("  %s %s %s", changeGlyph(change.Change, theme), change.Product, version)
}

func packageChangeLines(changes []install.PackageChange, theme style.Theme) []string {
	width := 0
	for _, change := range changes {
		width = max(width, len(change.Name))
	}
	lines := make([]string, 0, len(changes))
	for _, change := range changes {
		line := fmt.Sprintf("  %s %-*s  %s",
			changeGlyph(change.Change, theme), width, change.Name,
			changeVersion(change))
		_, added := change.Change.(install.Added)
		switch {
		case len(change.RetainedBy) > 0:
			line += "   " + theme.Muted("still installed as a dependency of "+joinLimited(change.RetainedBy, 2))
		case added && !change.Direct && len(change.RequiredBy) > 0:
			line += "   " + theme.Muted("dependency of "+joinLimited(change.RequiredBy, 2))
		}
		lines = append(lines, line)
	}
	return lines
}

func changeVersion(change install.PackageChange) string {
	version := string(change.Version)
	previous := func() string { return fmt.Sprintf("%s → %s", previousVersion(change.Change), change.Version) }
	switch value := change.Change.(type) {
	case install.Upgraded:
		return previous()
	case install.Downgraded:
		return previous()
	case install.Changed:
		return previous()
	case install.Rebuilt:
		if value.PreviousReleaseID != "" && change.ReleaseID != "" && value.PreviousReleaseID != change.ReleaseID {
			return fmt.Sprintf("%s (build %s → %s)", change.Version, value.PreviousReleaseID, change.ReleaseID)
		}
		return fmt.Sprintf("%s (build changed)", change.Version)
	case install.Added, install.Removed, install.Unchanged:
	}
	return version
}

func previousVersion(change install.Change) string {
	switch value := change.(type) {
	case install.Upgraded:
		return string(value.Previous)
	case install.Downgraded:
		return string(value.Previous)
	case install.Changed:
		return string(value.Previous)
	case install.Added, install.Rebuilt, install.Removed, install.Unchanged:
	}
	return ""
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

func pluralBuilds(count int) string { return countLabel(count, "build") }

func packageCountLabel(count int) string { return countLabel(count, "package") }

// countLabel renders one counted noun with the plural rule the CLI uses.
func countLabel(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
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
		if len(failure.Groups) > 0 {
			detail.Lines = append(detail.Lines, fmt.Sprintf(
				"Earlier rejections for %s on Minecraft %s (%s):",
				failure.Project,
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
				failure.Candidates, failure.Minecraft, failure.Ecosystem))
		}
		if group.FirstVersion != "" && group.LastVersion != "" && group.FirstVersion != group.LastVersion {
			detail.Lines = append(detail.Lines, group.FirstVersion+" … "+group.LastVersion)
		}
		if group.FirstVersion != "" {
			detail.Hint = fmt.Sprintf("lucy add %s@%s", failure.Project, group.FirstVersion)
		}
		return detail
	}
	detail.Title = fmt.Sprintf("no build of %s works on this server", failure.Project)
	if failure.Candidates > 0 {
		detail.Lines = append(detail.Lines, fmt.Sprintf(
			"checked %s for Minecraft %s on %s",
			pluralBuilds(failure.Candidates), failure.Minecraft, failure.Ecosystem))
	}
	appendRejectionGroups(detail, failure)
	return detail
}

// appendRejectionGroups reports each aggregated rejection on its own line.
func appendRejectionGroups(detail *report.Detail, failure *resolve.Failure) {
	for i, group := range failure.Groups {
		text := group.Rejection.Reason()
		prefix := pluralBuilds(group.Count) + ": "
		var conflict *resolve.SupplierConflict
		switch rejection := group.Rejection.(type) {
		case resolve.RejectedEmpty:
			prefix = ""
		case resolve.RejectedModules:
			if failure.Aborted {
				break
			}
			conflict = rejection.Problem.SupplierConflict
			if rejection.Problem.Optional && detail.Hint == "" {
				detail.Hint = "Retry without --with-optional."
			}
			duplicate := rejection.Problem.Duplicate
			if i == 0 && duplicate != nil && len(duplicate.Roots) > 1 {
				detail.Title = "conflicting packages: " + strings.Join(duplicate.Roots, ", ")
				detail.Hint = "Remove or disable conflicting packages in lucy.yaml so only one provides " +
					duplicate.ID + "."
				text = "duplicate native module " + duplicate.ID
			}
			if missing := rejection.Problem.Missing; len(missing) > 0 && detail.Hint == "" {
				detail.Title = "cannot resolve " + failure.Project
				detail.Hint = "Run lucy add <provider>:<project> with a compatible project that provides " +
					strings.Join(missing, " or ") + "."
			}
			if group.Count == failure.Candidates {
				prefix = ""
				if group.Count > 1 {
					prefix = fmt.Sprintf("all %d: ", group.Count)
				}
			}
		case resolve.RejectedChannel, resolve.RejectedFilePattern,
			resolve.RejectedNested, resolve.RejectedPrimaryFile, resolve.RejectedVersionMismatch:
		}
		detail.Lines = append(detail.Lines, prefix+text)
		if conflict != nil {
			detail.Lines = append(detail.Lines, "Tried "+conflict.Supplier+"; its build conflicts with "+conflict.Root+".")
		}
	}
}
