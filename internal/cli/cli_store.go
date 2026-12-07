package cli

import (
	"cmp"
	"fmt"
	"io"
	"slices"

	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/cli/help"
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

// storeObject is one stored object as the command presents it.
type storeObject struct {
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

func NewStoreCommand(
	contracts *JSONContracts,
	inv *Invocation,
	apps AppProvider,
) *cobra.Command {
	storeListCmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   help.StoreListShort,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionStoreList(cmd, inv, apps, args)
		},
	}
	storeGCCmd := &cobra.Command{
		Use:   "gc",
		Short: help.StoreGCShort,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return actionStoreGC(cmd, inv, apps, args)
		},
	}
	storeCmd := &cobra.Command{
		Use:   "store",
		Short: help.StoreShort,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	MarkHelpOnly(storeCmd)
	RegisterResult[[]storeObject](contracts, storeListCmd)
	RegisterResult[artifactstore.Report](contracts, storeGCCmd)
	storeCmd.AddCommand(storeListCmd, storeGCCmd)
	return storeCmd
}

func actionStoreList(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) error {
	output := NewOutput(cmd, inv, Query)
	machine, err := apps()
	if err != nil {
		return err
	}
	store, err := machine.ArtifactStore()
	if err != nil {
		return err
	}
	objects := make([]cas.Object, 0)
	if err := store.Walk(func(object cas.Object) error {
		objects = append(objects, object)
		return nil
	}); err != nil {
		return fmt.Errorf("list artifact store: %w", err)
	}
	slices.SortFunc(objects, func(a, b cas.Object) int {
		return cmp.Compare(a.Digest.String(), b.Digest.String())
	})
	if output.JSON() {
		presented := make([]storeObject, 0, len(objects))
		for _, object := range objects {
			presented = append(presented, storeObject{
				Digest: object.Digest.String(),
				Size:   object.Size,
			})
		}
		return output.WriteJSON(presented)
	}
	if len(objects) == 0 {
		_, err := fmt.Fprintln(output.Human(), "Artifact store is empty")
		return err
	}
	var total int64
	for _, object := range objects {
		total += object.Size
	}
	var facts style.FactTable
	facts.Add(
		"Store",
		fmt.Sprintf("%d objects, %s", len(objects), style.FormatBytesBinary(total)),
	)
	for _, object := range objects {
		facts.Add(object.Digest.String(), style.FormatBytesBinary(object.Size))
	}
	return output.Document(func(out io.Writer, screen style.Terminal) error {
		_, err := fmt.Fprintln(
			out,
			facts.Render(screen.Width, inv.Theme),
		)
		return err
	})
}

func actionStoreGC(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) error {
	output := NewOutput(cmd, inv, Operation)
	machine, err := apps()
	if err != nil {
		return err
	}
	store, err := machine.ArtifactStore()
	if err != nil {
		return err
	}
	report, err := store.GC(machine.Registry)
	if err != nil {
		return err
	}
	if output.JSON() {
		return output.WriteJSON(report)
	}
	if report.Removed == 0 {
		_, err := fmt.Fprintln(output.Human(), "Artifact store has no unreferenced objects")
		return err
	}
	_, err = fmt.Fprintf(
		output.Human(),
		"removed %d objects, freed up %s of space\n",
		report.Removed,
		style.FormatBytesBinary(report.Bytes),
	)
	return err
}
