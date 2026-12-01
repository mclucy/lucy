# Package `internal/cli`

Translates parsed commands into operation and service calls, then renders human or machine results.

## Wiring

- `cmd/cmd_root.go` owns the command tree. It registers the root persistent flags and calls each `New<X>Command(contracts, invocation, dependencies)`.
- `Invocation` carries one run's absolute directory, streams, theme, pager mode, and telemetry projections. Commands never read the process working directory.
- `Dependencies` carries the assembled services: operations, file tracking, routing, network cache, registry, and Java host. The root fills it after server selection; a command uses only the fields its constructor receives.
- `JSONContracts` maps commands to result types. Bind a result with `JSONResult[T].Bind`; `lucy schema` reads that map.

## Command Shape

- A command group lives in `cli_<command>.go` or `cli_<command>_*.go`. Subcommand groups live in `internal/cli/<group>/`: `file`, `info`, `search`, `compile`, `docs`, `telemetry`.
- Shared help strings live in `internal/cli/help`. Reuse them instead of repeating a description.
- Read the rendering through `JSONMode(cmd)` or `Output.JSON()`. Write machine results through `JSONResult[T].Write`.

## Presentation

- `NewQueryOutput` sends human results to stdout. `NewOperationOutput` narrates work on stderr. `Output.Human()` discards output in machine mode, so one command body serves both.
- `Output.Warn` records a warning for the result document. `Output.Info` and `Output.Error` are human-only notices; machine results carry the same facts in their document.
- Render long human documents through `Output.Document` so paging, `--no-interactive`, and pipes see the same bytes.
- Return errors to the command boundary. The runner renders them through `Output.WriteError`, which adds `FailureFacts`.

## Tests

- `go test ./internal/cli/...`
- Command tests live beside their command in `cli_<command>_test.go`; document fixtures live in `internal/cli/testdata`. Cross-command behavior belongs in `e2e/`.
