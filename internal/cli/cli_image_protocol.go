package cli

import (
	"github.com/mclucy/lucy/terminal/style"
	"github.com/spf13/cobra"
)

// AddImageProtocolFlag registers the image protocol on the root command. The
// default detects it from the terminal; embedded images render only with a
// protocol.
func AddImageProtocolFlag(root *cobra.Command, inv *Invocation) {
	root.PersistentFlags().Var(
		imageProtocolValue{protocol: &inv.Images},
		FlagImageProtocol,
		"Render Markdown images inline: auto, off, kitty, or sixel; a protocol draws images embedded in descriptions",
	)
	_ = root.RegisterFlagCompletionFunc(
		FlagImageProtocol,
		func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return []string{"auto", "off", "kitty", "sixel"}, cobra.ShellCompDirectiveNoFileComp
		},
	)
}

type imageProtocolValue struct {
	protocol *style.ImageProtocol
}

func (v imageProtocolValue) String() string {
	if v.protocol == nil {
		return style.ImagesAuto.String()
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
