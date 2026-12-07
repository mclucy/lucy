package cli

import (
	"slices"
	"testing"

	"github.com/spf13/cobra"
)

func TestJSONContractsResolve(t *testing.T) {
	contracts := NewJSONContracts()
	root := &cobra.Command{Use: "lucy"}
	inv := newTestInvocation()
	deps := &Dependencies{}
	add := NewAddCommand(contracts, inv, deps)
	status := NewStatusCommand(contracts, inv, deps)
	config := NewConfigCommand(contracts, inv, deps)
	root.AddCommand(add, status, config)

	if !contracts.Supports(add) || !contracts.Supports(status) {
		t.Fatal("bound commands must support JSON output")
	}
	if contracts.Supports(root) {
		t.Fatal("unbound commands must not support JSON output")
	}

	paths := contracts.Paths(root)
	for _, want := range []string{
		"add",
		"status",
		"config get",
		"config set",
		"config create",
	} {
		if !slices.Contains(paths, want) {
			t.Fatalf("Paths = %v, missing %q", paths, want)
		}
	}
	if !slices.IsSorted(paths) {
		t.Fatalf("Paths must be sorted, got %v", paths)
	}
	var configGet *cobra.Command
	for _, child := range config.Commands() {
		if child.Name() == "get" {
			configGet = child
		}
	}
	if configGet == nil {
		t.Fatal("config get command not found")
	}

	contracts.Ignore(config)
	if !contracts.Ignores(configGet) {
		t.Fatal("Ignore must propagate from a parent to its child")
	}
	if contracts.Ignores(add) {
		t.Fatal("Ignore must not leak to unrelated commands")
	}
}
