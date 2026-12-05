package cli

import (
	"fmt"
	"strings"
)

// unmanagedWarningLimit bounds the per-file adoption notices shown in human
// output. A large incoming modpack otherwise prints one line per file.
const unmanagedWarningLimit = 3

// reportSetupWarnings renders the warnings of one workspace setup. Machine
// output keeps every entry; human output collapses repeated per-file adoption
// notices and counts the rest.
func reportSetupWarnings(output *Output, warnings []error) {
	if output.JSON() {
		for _, warning := range warnings {
			output.Warn(warning)
		}
		return
	}
	unmanaged := 0
	hidden := 0
	for _, warning := range warnings {
		if isUnmanagedWarning(warning) {
			unmanaged++
			if unmanaged > unmanagedWarningLimit {
				hidden++
				continue
			}
		}
		output.Warn(warning)
	}
	if hidden > 0 {
		output.Warn(fmt.Errorf(
			"%d more files are not managed by Lucy; run with --json to list them",
			hidden,
		))
	}
}

func isUnmanagedWarning(err error) bool {
	return err != nil && strings.Contains(err.Error(), "is not managed by Lucy:")
}
