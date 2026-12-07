package install

import (
	"context"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/javaruntime"
)

// selectJava selects the Java runtime of the locked server. When the
// selection misses the requirement and the caller can provision a runtime,
// the caller runs first and the runtime is selected again.
func (s *Service) selectJava(
	ctx context.Context,
	root string,
	resolved *document.Lock,
	provisionJava func(context.Context, javaruntime.Requirement, javaruntime.Check) (string, error),
) (javaruntime.Check, error) {
	requirement := javaruntime.RequirementOf(resolved, s.logger)
	configured, err := s.configuredJava(root)
	if err != nil {
		return nil, err
	}
	check, err := javaruntime.Select(ctx, configured, requirement, s.logger)
	if err != nil {
		return nil, err
	}
	if provisionJava == nil || check.Satisfied() {
		return check, nil
	}
	home, err := provisionJava(ctx, requirement, check)
	if err != nil {
		return nil, err
	}
	return javaruntime.Select(ctx, configured, requirement, s.logger, home)
}

// configuredJava reads the Java selection for root from machine configuration.
func (s *Service) configuredJava(root string) (javaruntime.Config, error) {
	if s.settings == nil {
		return javaruntime.Config{}, nil
	}
	settings, err := s.settings(root)
	if err != nil {
		return javaruntime.Config{}, err
	}
	home, sourcePath, err := settings.JavaHome()
	if err != nil {
		return javaruntime.Config{}, err
	}
	return javaruntime.Config{Home: home, ConfigPath: sourcePath}, nil
}
