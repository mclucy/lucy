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
	list := Command[[]storeObject]{
		Cobra: &cobra.Command{
			Use:     "list",
			Aliases: []string{"ls"},
			Short:   help.StoreListShort,
			Args:    cobra.NoArgs,
		},
		Sink: Query,
		Run: func(cmd *cobra.Command, _ *Output, args []string) ([]storeObject, error) {
			return actionStoreList(cmd, inv, apps, args)
		},
		Text: renderStoreList,
	}
	gc := Command[artifactstore.Report]{
		Cobra: &cobra.Command{
			Use:   "gc",
			Short: help.StoreGCShort,
			Args:  cobra.NoArgs,
		},
		Sink: Operation,
		Run: func(cmd *cobra.Command, _ *Output, args []string) (artifactstore.Report, error) {
			return actionStoreGC(cmd, inv, apps, args)
		},
		Text: renderStoreGC,
	}
	storeCmd := &cobra.Command{
		Use:   "store",
		Short: help.StoreShort,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	MarkHelpOnly(storeCmd)
	storeCmd.AddCommand(list.Register(contracts, inv), gc.Register(contracts, inv))
	return storeCmd
}

func actionStoreList(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) ([]storeObject, error) {
	machine, err := apps()
	if err != nil {
		return nil, err
	}
	store, err := machine.ArtifactStore()
	if err != nil {
		return nil, err
	}
	objects := make([]cas.Object, 0)
	if err := store.Walk(func(object cas.Object) error {
		objects = append(objects, object)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list artifact store: %w", err)
	}
	slices.SortFunc(objects, func(a, b cas.Object) int {
		return cmp.Compare(a.Digest.String(), b.Digest.String())
	})
	presented := make([]storeObject, 0, len(objects))
	for _, object := range objects {
		presented = append(presented, storeObject{
			Digest: object.Digest.String(),
			Size:   object.Size,
		})
	}
	return presented, nil
}

func renderStoreList(
	_ *cobra.Command,
	out *Output,
	_ []string,
	objects []storeObject,
) error {
	if len(objects) == 0 {
		_, err := fmt.Fprintln(out.Human(), "Artifact store is empty")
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
		facts.Add(object.Digest, style.FormatBytesBinary(object.Size))
	}
	return out.Document(func(writer io.Writer, screen style.Terminal) error {
		_, err := fmt.Fprintln(writer, facts.Render(screen.Width, out.inv.Theme))
		return err
	})
}

func actionStoreGC(
	cmd *cobra.Command,
	inv *Invocation,
	apps AppProvider,
	_ []string,
) (artifactstore.Report, error) {
	machine, err := apps()
	if err != nil {
		return artifactstore.Report{}, err
	}
	store, err := machine.ArtifactStore()
	if err != nil {
		return artifactstore.Report{}, err
	}
	return store.GC(machine.Registry)
}

func renderStoreGC(
	_ *cobra.Command,
	out *Output,
	_ []string,
	result artifactstore.Report,
) error {
	if result.Removed == 0 {
		_, err := fmt.Fprintln(out.Human(), "Artifact store has no unreferenced objects")
		return err
	}
	_, err := fmt.Fprintf(
		out.Human(),
		"removed %d objects, freed up %s of space\n",
		result.Removed,
		style.FormatBytesBinary(result.Bytes),
	)
	return err
}
