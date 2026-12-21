package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/mclucy/lucy/cmd"
	"github.com/mclucy/lucy/internal/cli"
)

func main() {
	ctx, stop := signalContext()
	directory, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "determine invocation directory: %v\n", err)
		stop()
		os.Exit(1)
	}
	runner := cmd.NewRunner(os.Args[1:], cmd.RunnerOptions{
		Directory: directory,
		Stdin:     os.Stdin,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
	})
	code := run(ctx, runner)
	stop()
	if code != 0 {
		os.Exit(code)
	}
	plan := runner.ScriptPlan()
	if plan == nil {
		return
	}
	if errors.Is(context.Cause(ctx), signalCancelCause{}) {
		os.Exit(130)
	}
	code, err = execScript(plan)
	if err != nil {
		runner.WriteError(fmt.Errorf("start script: %w", err))
		os.Exit(1)
	}
	os.Exit(code)
}

// signalCancelCause marks a cancellation that came from the operating system.
// It implements Is(context.Canceled) so existing exit handling is unchanged.
type signalCancelCause struct{}

func (signalCancelCause) Error() string {
	return "signal received"
}

func (signalCancelCause) Is(target error) bool {
	return target == context.Canceled
}

// signalContext owns signal handling at the process boundary. The returned
// context carries a typed cause for an actual signal.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		if _, received := <-signals; received {
			cancel(signalCancelCause{})
			return
		}
		cancel(nil)
	}()
	return ctx, sync.OnceFunc(func() {
		signal.Stop(signals)
		// Account for a signal queued during cleanup before starting a script.
		close(signals)
		<-ctx.Done()
	})
}

func run(ctx context.Context, runner *cmd.Runner) int {
	executeErr := runner.Execute(ctx)
	closeErr := runner.Close()
	if executeErr == nil && closeErr == nil {
		executeErr = runner.FlushOutput()
	}
	if exitErr, ok := errors.AsType[*cli.ExitError](executeErr); ok {
		if closeErr != nil {
			if runner.JSONSelected() {
				runner.WriteError(errors.Join(exitErr.Err, closeErr))
			} else {
				runner.WriteError(closeErr)
			}
			return 1
		}
		if exitErr.Silent {
			if flushErr := runner.FlushOutput(); flushErr != nil {
				runner.WriteError(flushErr)
				return 2
			}
			return exitErr.Code
		}
		if runner.JSONSelected() {
			runner.WriteError(exitErr.Err)
		}
		return exitErr.Code
	}
	switch {
	case runner.JSONSelected():
		// A close failure joins the action failure so stderr carries one document
		// and the error survives.
		if err := errors.Join(executeErr, closeErr); err != nil {
			runner.WriteError(err)
		}
	case closeErr != nil:
		runner.WriteError(closeErr)
	}
	switch {
	case executeErr == nil && closeErr == nil:
		return 0
	case errors.Is(executeErr, context.Canceled):
		return 130
	default:
		return 1
	}
}
