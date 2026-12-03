package cli

import (
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

// AddImagesFlag registers the image protocol on the root command. Choosing a
// protocol also permits image URLs in Markdown to be fetched.
func AddImagesFlag(root *cobra.Command, inv *Invocation) {
	root.PersistentFlags().Var(
		imageProtocolValue{protocol: &inv.Images},
		FlagImages,
		"Render Markdown images inline: off, kitty, or sixel; a protocol permits remote images",
	)
	_ = root.RegisterFlagCompletionFunc(
		FlagImages,
		func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return []string{"off", "kitty", "sixel"}, cobra.ShellCompDirectiveNoFileComp
		},
	)
}

type imageProtocolValue struct {
	protocol *style.ImageProtocol
}

func (v imageProtocolValue) String() string {
	if v.protocol == nil {
		return style.ImagesOff.String()
	}
	return v.protocol.String()
}

func (v imageProtocolValue) Set(raw string) error {
	protocol, err := style.ParseImageProtocol(raw)
	if err != nil {
		return err
	}
	*v.protocol = protocol
	return nil
}

func (imageProtocolValue) Type() string { return "protocol" }
