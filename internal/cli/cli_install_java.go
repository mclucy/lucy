package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/mclucy/lucy/javainstall"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/terminal/report"
)

// provisionJava installs the first usable plan, most native first. A configured
// runtime is the user's choice, so the hook leaves it unchanged. Installation
// needs network access. request carries the command boundary's choices; the
// hook fills in the runtime the check asks for.
func (o *installOutput) provisionJava(
	host *javainstall.Host,
	request javainstall.Request,
	offline bool,
) func(context.Context, javaruntime.Requirement, javaruntime.Check) (string, error) {
	return func(ctx context.Context, _ javaruntime.Requirement, check javaruntime.Check) (string, error) {
		if configured, ok := check.(javaruntime.Configured); ok {
			o.inv.Logger.Info(
				"java installation skipped",
				"reason", configured.ConfigPath+" selects the Java runtime",
				"home", configured.Home,
			)
			return "", nil
		}
		if offline {
			return "", &report.Detail{
				Title: "cannot install Java while offline",
				Lines: []string{fmt.Sprintf(
					"no installed runtime meets the requirement for Java %d, and every installation method needs network access",
					check.Target().Major,
				)},
				Hint: "Run lucy install --java without --offline, or select a runtime with lucy config set java.home <home>.",
			}
		}
		target := check.Target()
		req := javainstall.Request{
			Major:           target.Major,
			Distribution:    target.Distribution,
			Interactive:     request.Interactive,
			AllowRepository: request.AllowRepository,
		}
		plans, skipped, err := host.Plans(ctx, req)
		if err != nil {
			return "", err
		}
		if len(plans) == 0 {
			return "", noJavaPlanDetail(req, skipped)
		}
		plan := plans[0]
		summary := plan.Summary()
		o.inv.Logger.Info(
			"java install plan selected",
			"method", summary.Method,
			"package", summary.Package,
			"alternatives", len(plans)-1,
			"skipped", len(skipped),
		)
		var home string
		err = o.suspend(func(w io.Writer) error {
			fmt.Fprintf(
				w,
				"%s Java %d (%s) with %s\n",
				o.inv.Theme.Accent("Installing"),
				req.Major,
				javaDistributionLabel(summary.Distribution),
				summary.Method,
			)
			for _, line := range plan.Commands() {
				fmt.Fprintln(w, "  "+o.inv.Theme.Muted(line))
			}
			if summary.Method == javainstall.MethodDownload {
				for _, s := range skipped {
					fmt.Fprintln(w, "  "+o.inv.Theme.Muted(skipText(s)))
				}
			}
			var executeErr error
			home, executeErr = host.Execute(ctx, plan, o.input, w)
			return executeErr
		})
		return home, err
	}
}

// suspend stops the progress area while run owns the terminal, so a package
// manager can prompt for a password, then starts a new progress area.
func (o *installOutput) suspend(run func(io.Writer) error) error {
	o.renderer.Close()
	defer o.RestartProgress()
	return run(o.Human())
}

func noJavaPlanDetail(request javainstall.Request, skipped []javainstall.Skipped) error {
	detail := &report.Detail{
		Title: fmt.Sprintf(
			"no way to install Java %d (%s) is available here",
			request.Major,
			javaDistributionLabel(request.Distribution),
		),
	}
	for _, s := range skipped {
		detail.Lines = append(detail.Lines, skipText(s))
	}
	if len(skipped) == 0 {
		detail.Hint = "Install the Java runtime manually, then run lucy config set java.home <home>."
	}
	return detail
}

func skipText(s javainstall.Skipped) string {
	summary := s.Plan.Summary()
	offer := fmt.Sprintf("%s offers %s", summary.Method, summary.Package)
	switch s.Reason {
	case javainstall.SkipNeedsRepositoryConsent:
		return fmt.Sprintf(
			"%s from %s (%s); rerun with --%s to add the repository",
			offer,
			s.Repository.Name,
			s.Repository.URL,
			flagInstallJavaRepoName,
		)
	case javainstall.SkipNeedsTerminal:
		return offer + ", but it asks for confirmation; rerun in an interactive terminal"
	case javainstall.SkipNeedsRoot:
		return offer + ", but it needs root; rerun as root or with sudo access"
	case javainstall.SkipNeedsInteractive:
		return offer + ", but it is offered only to interactive runs; rerun in an interactive terminal"
	case javainstall.SkipNone:
		return offer
	default:
		return offer
	}
}
