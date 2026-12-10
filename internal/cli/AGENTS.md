# Package `internal/cli`

Translates parsed commands into operation and service calls, then renders human or machine results.

## Wiring

- `cmd/cmd_root.go` owns the command tree. It registers the root persistent flags and calls each `New<X>Command(contracts, invocation, services)`.
- `Invocation` carries one run's absolute directory, streams, theme, and telemetry enablement. Commands never read the process working directory.
- `AppProvider` is a lazy `func() (*app.App, error)`. `app.App` is the machine scope: operations, file tracking, routing, network cache, registry, and Java host. The root assembles it on first use; a command that never calls the provider pays nothing, so documentation, schema, and completion stay service-free.
- `Command[R]` binds one Go result type to the Cobra action, text renderer, and generated JSON contract. Regenerate with `task schema:gen`.

## Command Shape

- A command group lives in `cli_<command>.go` or `cli_<command>_*.go`. Subcommand groups live in `internal/cli/<group>/`: `file`, `info`, `search`, `compile`, `docs`, `telemetry`.
- Shared help strings live in `internal/cli/help`. Reuse them instead of repeating a description.
- Return the result from `Command[R].Run`. The pipeline selects the renderer. Do not write the result directly from the action.

## Completion

Completion belongs to the command boundary. Candidate builders live in the standalone `internal/cli/completion` package; commands register hooks and backend packages return results, never completion. The subpackage must not import `internal/cli`; pass the workspace root and logger explicitly.

- Complete locally and fail fast. Do not use the network, write files, or run subprocesses, except bounded local Java discovery (750 ms). An unreadable manifest, lock, registry, config, or history returns no candidates, not an error. Tab must never fail or hang.
- Set the root default directive to `ShellCompDirectiveNoFileComp`. Opt back in to `ShellCompDirectiveDefault` only for arguments and flags whose value is genuinely a path. For mixed grammars (`info package|file`, `import path|provider reference`), return candidates and keep file fallback.
- Command groups keep Cobra's subcommand completion; do not set a `ValidArgsFunction` on a group.
- `docs`, `schema`, and `agent-report` deliberately offer no value completion. The root default keeps file names out of their arguments.
- Offer package names from the lock for `add` and `info`, and from enabled direct manifest roots for `remove` and `upgrade`. Offer a bare project alias only when lookup resolves it unambiguously to the offered reference. Offer version selectors only after an existing reference, without resolving it; `remove` and `upgrade` offer no versions.
- Honor `--server` during completion through `CompletionDirectory`: `ResolveServer` does not run for `__complete`. Registered server names skip duplicate names that `Registry.Resolve` rejects.
- File commands complete against tracked declarations, not the working tree. `file track` keeps filesystem completion for literal paths and suppresses it for glob tokens.
- Centralize static enums and workspace-derived candidates in the completion helpers; commands must not duplicate candidate logic.

Helper inventory: `CompletionDirectory`, `RegisteredServerCandidates`, `LockPackageCandidates`, `ManifestRootCandidates`, `CompletePackageToken`, `PackageRegistryPrefixCandidates`, `StaticPackageEcosystemCandidates`, `StaticLogLevelCandidates`, `ProductCandidates`, `MinecraftVersionCandidates`, `CoreVersionCandidates`, `MCDRVersionCandidates`, `JavaVersionCandidates`, `JavaDistributionCandidates`, `ConfigKeyCandidates`, `ConfigValueCandidates`, `DeclaredFileCandidates`, `FileHistoryCandidates`, `AcceptedHashCandidates`, `RevisionSequenceCandidates`, `DisableFileCompletionByDefault`, `PathCompletion`, `RegisterPathFlag`, `CompleteNoFiles`, `CompleteFiles`, `CompleteNothing`, `StaticCandidateProvider`, `RegisterFlagCandidates`.

Verify completion with `lucy __complete <command> ...` against a disposable workspace. Do not add unit tests for candidate lists unless requested.

## Presentation

- Use `Query` for human results on stdout and `Operation` for progress or summaries on stderr. Machine results use stdout.
- `Output.Warn` records a warning for the result document. `Output.Info` and `Output.Error` are human-only notices; machine results carry the same facts in their document.
- Render long human documents through `Output.Document` so human output and pipes see the same bytes; machine mode writes nothing there.
- Register every result type with `Command[R]` so `task schema:gen` emits its schema. Union variants encode with a `kind` discriminator.
- Return errors to the command boundary. The runner classifies them as `Failure` variants and writes the JSON failure to stderr.

## Tests

- `go test ./internal/cli/...`
- Command tests live beside their command in `cli_<command>_test.go`; document fixtures live in `internal/cli/testdata`. Cross-command behavior belongs in `e2e/`.
