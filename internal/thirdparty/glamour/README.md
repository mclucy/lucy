# glamour

Generated from `charm.land/glamour` by `task glamour:vendor`. Do not edit these
files by hand.

Lucy renders Markdown package descriptions and documentation with glamour.
Upstream imports chroma's complete lexer registry for fenced code, which adds
about 4 MB to the binary. This copy registers only the languages listed in the
generator and colors them with the style's Chroma section.

The differences from upstream are `ansi/codeblock.go` and `ansi/highlight.go`
from `scripts/vendorglamour/patch`, plus the embedded lexer subset. Named
Chroma themes and custom Chroma formatters are not supported.

Update glamour: change `glamourVersion` in
`scripts/vendorglamour/vendorglamour.go`, then run `task glamour:vendor`.

Add a language: add its chroma XML name to the generator's lexer list, then run
`task glamour:vendor`. Run `task glamour:check` to verify the copy.
