package script

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/java"
	"github.com/mclucy/lucy/javaruntime"
)

// runtime uses the same lock and Java check as installation. Ordinary scripts
// keep their inherited environment when there is no current, compatible Java.
func (s *Service) runtime(
	ctx context.Context,
	root string,
	manifest *document.Manifest,
	required bool,
) (*document.Lock, javaruntime.Runtime, error) {
	locked, err := document.LockFile(root).Read()
	if errors.Is(err, os.ErrNotExist) {
		if !required {
			return nil, javaruntime.Runtime{}, nil
		}
		if manifest == nil {
			return nil, javaruntime.Runtime{}, fmt.Errorf(
				"no %s or %s in %s; run lucy init to adopt this server, or use lucy --server <name> run for a registered one",
				document.ManifestFilename, document.LockFilename, root,
			)
		}
		return nil, javaruntime.Runtime{}, fmt.Errorf(
			"missing %s; run lucy install before starting the server", document.LockFilename,
		)
	}
	if err != nil {
		return nil, javaruntime.Runtime{}, fmt.Errorf("read %s: %w", document.LockFilename, err)
	}
	if manifest != nil {
		// The resolution fingerprint includes package requirements that may
		// constrain Java, but excludes script commands and workspace names.
		fingerprint, err := manifest.Fingerprint()
		if err != nil {
			return nil, javaruntime.Runtime{}, err
		}
		if fingerprint != locked.ManifestFingerprint {
			if required {
				return nil, javaruntime.Runtime{}, fmt.Errorf(
					"%s is out of date; run lucy install before starting the server", document.LockFilename,
				)
			}
			return nil, javaruntime.Runtime{}, nil
		}
	}
	check, err := s.checkJava(ctx, root, locked)
	if ctx.Err() != nil {
		return nil, javaruntime.Runtime{}, ctx.Err()
	}
	if err != nil {
		if !required && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return nil, javaruntime.Runtime{}, nil
		}
		return nil, javaruntime.Runtime{}, fmt.Errorf("select Java: %w", err)
	}
	if !check.Satisfied() {
		if required {
			return nil, javaruntime.Runtime{}, javaError(locked, check)
		}
		return nil, javaruntime.Runtime{}, nil
	}
	selected, _ := check.Selected()
	return locked, selected, nil
}

// javaError names the unmet requirements and the change that meets them. No
// runtime satisfies conflicting requirements, so only a manifest change helps.
func javaError(locked *document.Lock, check javaruntime.Check) error {
	requirement := javaruntime.RequirementOf(locked, nil)
	if _, compatible := requirement.Lowest(); !compatible {
		if requirement.Version != 0 && requirement.Version < requirement.Advisory {
			return fmt.Errorf(
				"cannot start the server: Minecraft %s requires Java %d or newer, but lucy.yaml pins Java %d; "+
					"run lucy java use auto, then lucy install",
				locked.Server.Minecraft, requirement.Advisory, requirement.Version,
			)
		}
		sources := make([]string, len(requirement.Constraints))
		for i, constraint := range requirement.Constraints {
			sources[i] = constraint.Source() + " (" + constraint.Expression() + ")"
		}
		return fmt.Errorf(
			"cannot start the server: no Java version meets every requirement: %s; "+
				"resolve the conflicting requirements in lucy.yaml, then run lucy install",
			strings.Join(sources, ", "),
		)
	}
	target := check.Target()
	build := fmt.Sprintf("Java %d", target.Major)
	if target.Distribution != java.DistributionAny {
		build += " (" + target.Distribution.Title() + ")"
	}
	hint := "run lucy install --java to install " + build +
		", or select an installed one with lucy config set java.home <home>"
	if _, configured := check.(javaruntime.Configured); configured {
		hint = "select a compatible " + build + " home with lucy config set java.home <home> " +
			"or clear the override with lucy config set java.home ''"
	}
	return fmt.Errorf("cannot start the server: %s; %s", strings.Join(check.Problems(), "; "), hint)
}
