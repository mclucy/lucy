package install

import (
	"context"

	"github.com/mclucy/lucy/config"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/log"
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
	configured, err := configuredJava(root, s.logger)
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
func configuredJava(root string, logger *log.Logger) (javaruntime.Config, error) {
	settings, err := config.New(root, logger)
	if err != nil {
		return javaruntime.Config{}, err
	}
	home, sourcePath, err := settings.JavaHome()
	if err != nil {
		return javaruntime.Config{}, err
	}
	return javaruntime.Config{Home: home, ConfigPath: sourcePath}, nil
}
