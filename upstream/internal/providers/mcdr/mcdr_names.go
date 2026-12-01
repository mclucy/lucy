package mcdr

import (
	"context"
	"errors"
	"strings"

	"github.com/mclucy/lucy/catalog"
)

// withPluginNameFallback reads the plugin id as written, then its Python
// package name when the catalogue does not know that id. The literal id goes
// first because consecutive and trailing underscores are part of a plugin id,
// while a hyphen or dot spelling is only an alias.
func withPluginNameFallback[T any](
	ctx context.Context,
	name string,
	read func(context.Context, string) (T, error),
) (string, T, error) {
	var zero T
	written := strings.TrimSpace(name)
	value, err := read(ctx, written)
	if err == nil {
		return written, value, nil
	}
	if !errors.Is(err, errPluginNotFound) {
		return "", zero, err
	}
	alias := catalog.Name(written).PythonName()
	if alias == written {
		return "", zero, err
	}
	value, aliasErr := read(ctx, alias)
	if aliasErr != nil {
		if !errors.Is(aliasErr, errPluginNotFound) {
			return "", zero, aliasErr
		}
		return "", zero, err
	}
	return alias, value, nil
}
