package javainstall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mclucy/lucy/internal/shell"
)

// errChildUnconfirmed reports that a step process ended from a signal other
// than the SIGINT expected after a relayed cancellation. Such a process could
// not have waited for the child it started, so a later restore must not
// assume that child has stopped.
var errChildUnconfirmed = errors.New("process exited from an unexpected signal; a child it started may still be running")

// Execute runs plan, using input for interactive steps and out for output. It
// returns the installed Java home for a managed download.
func (h *Host) Execute(ctx context.Context, plan Plan, input io.Reader, out io.Writer) (string, error) {
	if plan.download == nil && len(plan.steps) == 0 {
		return "", errors.New("unsupported java install plan: no steps or managed download")
	}
	h.logInstall(plan.summary)
	if plan.download != nil {
		return h.executeManaged(ctx, plan, out)
	}
	if plan.repository != nil {
		if err := addRepository(ctx, plan.repository, h, input, out); err != nil {
			return "", fmt.Errorf("add %s: %w", plan.repository.Name, err)
		}
		h.logger.Info(
			"java repository added",
			"repository", plan.repository.Name,
			"url", plan.repository.URL,
		)
	}
	err := h.executeSteps(ctx, plan.steps, plan.keepDefault, input, out)
	h.logInstalled(plan.summary, err)
	return "", err
}

func (h *Host) executeManaged(ctx context.Context, plan Plan, out io.Writer) (string, error) {
	if err := runDownload(ctx, h, plan.download, plan.downloadRoot, out); err != nil {
		return "", err
	}
	h.logInstalled(plan.summary, nil)
	home := filepath.Join(plan.downloadRoot, plan.download.destination)
	if info, err := os.Stat(filepath.Join(home, "Contents", "Home")); err == nil && info.IsDir() {
		home = filepath.Join(home, "Contents", "Home")
	}
	return home, nil
}

// executeSteps runs the steps of a plan. A canceled step waits for its child
// only when a restore gates on it, so the restore cannot race an elevated
// child.
func (h *Host) executeSteps(ctx context.Context, steps []Step, keepDefault bool, input io.Reader, out io.Writer) error {
	previous := ""
	if keepDefault {
		previous = systemDefaultJava(h)
	}
	interrupt := keepDefault && previous != ""
	var installErr error
	// A step that ended from an unexpected signal may still have a child
	// running; do not restore over it.
	restoreSafe := true
	for _, step := range steps {
		if err := runStep(ctx, step, h, input, out, interrupt); err != nil {
			installErr = err
			restoreSafe = !errors.Is(err, errChildUnconfirmed)
			break
		}
	}
	if keepDefault && previous != "" && len(steps) > 0 {
		if !restoreSafe {
			return errors.Join(installErr, fmt.Errorf(
				"system default Java %s was not restored because an install process exited from an unexpected signal and its child could not be confirmed stopped",
				previous,
			))
		}
		if err := restoreSystemDefault(ctx, previous, h, input, out); err != nil {
			restoreErr := fmt.Errorf("restore the system default Java %s: %w", previous, err)
			return errors.Join(installErr, restoreErr)
		}
	}
	return installErr
}

func (h *Host) logInstall(summary PlanSummary) {
	h.logger.Info("installing java", "method", summary.Method, "package", summary.Package,
		"major", summary.Major, "distribution", summary.Distribution.String())
}

func (h *Host) logInstalled(summary PlanSummary, err error) {
	if err != nil {
		return
	}
	h.logger.Info("java installed", "method", summary.Method, "package", summary.Package)
}

// command renders the step as a command line a user can run. root reports
// whether the plan was made as root.
func (s Step) command(root bool) string {
	args := s.Args
	if s.Elevation == ElevationRoot && !root {
		args = append([]string{"sudo"}, args...)
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shell.Quote(arg)
	}
	return strings.Join(quoted, " ")
}

func rootPrefix(root bool) string {
	if root {
		return ""
	}
	return "sudo "
}

// runStep runs one step. A step whose completion gates a restore interrupts
// its process on cancellation and waits for it to exit.
func runStep(
	ctx context.Context,
	step Step,
	host *Host,
	input io.Reader,
	out io.Writer,
	interruptOnCancel bool,
) error {
	if len(step.Args) == 0 {
		return errors.New("empty install step")
	}
	args := append([]string(nil), step.Args...)
	path, err := exec.LookPath(args[0])
	if err != nil {
		return fmt.Errorf("%s: %w", step.command(host.isRoot()), err)
	}
	args[0] = path
	root := host.isRoot()
	if step.Elevation == ElevationRoot && !root {
		sudo, err := exec.LookPath("sudo")
		if err != nil {
			return fmt.Errorf("%s: %w", step.command(root), err)
		}
		args = append([]string{sudo, "--"}, args...)
	}
	host.logger.Info("running java install step", "command", strings.Join(args, " "))
	stdin := input
	if step.Input != "" {
		stdin = strings.NewReader(step.Input)
	}
	if err := runCommand(ctx, command{
		args:              args,
		stdin:             stdin,
		stdout:            out,
		stderr:            out,
		interruptOnCancel: interruptOnCancel,
	}); err != nil {
		return fmt.Errorf("%s: %w", step.command(root), err)
	}
	return nil
}

// writeRootFile writes data at path as root. A non-root process stages the
// bytes in a temporary file and copies them with install(1) through sudo.
func writeRootFile(
	ctx context.Context,
	path string,
	data []byte,
	host *Host,
	input io.Reader,
	out io.Writer,
) error {
	if host.isRoot() {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o644)
	}
	staged, err := os.CreateTemp("", "lucy-java-*")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	if _, err := staged.Write(data); err != nil {
		return errors.Join(err, staged.Close())
	}
	if err := staged.Close(); err != nil {
		return err
	}
	return runStep(ctx, Step{
		Args:      []string{"install", "-D", "-m", "0644", staged.Name(), path},
		Elevation: ElevationRoot,
	}, host, input, out, false)
}

// restoreTimeout bounds a best-effort restore. Package execution may have ended
// in failure or cancellation, so restoration detaches from that cancellation;
// the bound keeps a stuck credential prompt from blocking exit.
const restoreTimeout = 30 * time.Second

// systemDefaultJava returns the resolved target of /usr/bin/java, or an empty
// string when the host has no default Java.
func systemDefaultJava(host *Host) string {
	if host.goos != "linux" {
		return ""
	}
	target, err := filepath.EvalSymlinks("/usr/bin/java")
	if err != nil {
		return ""
	}
	return target
}

// restoreSystemDefault points the java alternative back at previous when a
// package moved it. It does nothing when the default did not change.
func restoreSystemDefault(ctx context.Context, previous string, host *Host, input io.Reader, out io.Writer) error {
	if host.goos != "linux" || previous == "" {
		return nil
	}
	if filepath.Clean(systemDefaultJava(host)) == filepath.Clean(previous) {
		return nil
	}
	host.logger.Info("restoring system default java", "path", previous)
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreTimeout)
	defer cancel()
	return runStep(
		restoreCtx,
		Step{
			Args:      []string{"update-alternatives", "--set", "java", previous},
			Elevation: ElevationRoot,
		},
		host, input, out, false,
	)
}
