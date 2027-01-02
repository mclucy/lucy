// Package script plans workspace commands and server launches. The caller
// owns execution, terminal I/O, and the lifetime of the resulting process.
// Plan only trusted workspaces: Java selection can run a probe executable
// specified by the workspace, even for a preview.
package script

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspaceguard"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/javaruntime"
)

const runName = "run"

// NameError reports a missing or undeclared script name.
type NameError struct {
	message string
}

func (e *NameError) Error() string { return e.message }

// Service plans scripts using the machine's Java selection policy.
type Service struct {
	checkJava func(context.Context, string, *document.Lock) (javaruntime.Check, error)
}

// NewService binds the installer's Java check, which never provisions a runtime.
func NewService(checkJava func(context.Context, string, *document.Lock) (javaruntime.Check, error)) *Service {
	return &Service{checkJava: checkJava}
}

// RunOptions controls how PlanRun chooses the launch command.
type RunOptions struct {
	// Default ignores scripts.run without bypassing inactivity or Java checks.
	Default bool
}

// Plan prepares a named script in the workspace root. The reserved name run
// uses PlanRun, even when the manifest declares no scripts.
func (s *Service) Plan(ctx context.Context, root, name string) (*Plan, error) {
	if name == runName {
		return s.PlanRun(ctx, root, RunOptions{})
	}
	return s.plan(ctx, root, name, RunOptions{})
}

// PlanRun prepares the server launch. The inactivity check observes the world
// session lock but does not reserve the workspace against another start.
func (s *Service) PlanRun(ctx context.Context, root string, options RunOptions) (*Plan, error) {
	return s.plan(ctx, root, runName, options)
}

func (s *Service) plan(ctx context.Context, root, name string, options RunOptions) (*Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace directory: %w", err)
	}
	isRun := name == runName
	if isRun {
		_, err := os.Lstat(filepath.Join(root, workspacewrite.JournalName))
		if err == nil {
			return nil, errors.New("unfinished workspace transaction; run lucy install before starting the server")
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("check for an unfinished workspace transaction: %w", err)
		}
	}
	// A lock-only installation can still launch its default server.
	manifest, err := document.ManifestFile(root).Read()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", document.ManifestFilename, err)
	}
	var declared document.Script
	if manifest != nil && !options.Default {
		declared = manifest.Scripts[name]
	}
	if !isRun && declared.Command == "" {
		problem := "a script name is required"
		if name != "" {
			problem = fmt.Sprintf("unknown script %q", name)
		}
		switch {
		case manifest == nil:
			problem += fmt.Sprintf(": no %s in %s", document.ManifestFilename, root)
		case len(manifest.Scripts) == 0:
			problem += ": no scripts declared in " + document.ManifestFilename
		default:
			names := slices.Sorted(maps.Keys(manifest.Scripts))
			problem += "; declared scripts: " + strings.Join(names, ", ")
		}
		return nil, &NameError{message: problem}
	}
	if isRun || declared.Offline {
		action := "starting the server"
		if !isRun {
			action = "running script " + name
		}
		if err := workspaceguard.CheckInactive(root, action); err != nil {
			return nil, err
		}
	}
	locked, java, err := s.runtime(ctx, root, manifest)
	if err != nil && (isRun || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return nil, err
	}
	var plan *Plan
	if declared.Command != "" {
		plan, err = shellPlan(root, declared.Command)
	} else {
		plan, err = defaultPlan(root, locked, java)
	}
	if err != nil {
		return nil, err
	}
	if java.Home != "" {
		plan.Env = Environment{
			Set:         map[string]string{"JAVA_HOME": java.Home},
			PrependPath: []string{filepath.Join(java.Home, "bin")},
		}
	}
	return plan, nil
}
