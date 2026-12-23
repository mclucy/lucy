# Package `resolve`

Selects artifacts for a manifest and checks their effective module graph against the target loader's preflight rules.

## Responsibilities & Boundaries

- **Runtime dependency rule**: Only the target runtime and the descriptors it reads from verified bytes establish module identities, versions, requirements and conflicts. Complete records derived from those bytes can substitute for rereading them. Do not compensate for undeclared dependencies or predict behavior after startup.
- `Packages` searches candidate selections. `EvaluateModules` checks a supplied selection for both search and adoption without mutating the input descriptors. Recompute bindings for that selection, including dependencies between direct roots. Never copy bindings from a previous graph.
- Callers inject candidate listing (`CandidateSource`) and artifact materialization (`Materialize`). The package performs no network access and does not own routing, the network cache, or provider clients.
- `AnalysisCache` reuses verified descriptor analysis by artifact identity, filename, loader and Minecraft version. Incoming hash expectations must agree. Without an injected cache, reuse ends with the current search. The cache is safe for concurrent use and is seeded from `Previous` only when `PreviousTarget` has the same Minecraft version and descriptor loader as `Target`, because a descriptor reader selects its files by both: a pinned package whose recorded key and hashes match then needs no materialization. A package with `ModuleCoverageFiltered` is never seeded, because finalization removed modules from its recorded list.

## Search

- **Order**: Keep decisions deterministic. Prefetch only active requests. Consume results in search order, discard unused speculative errors, and cancel outstanding work when the search closes.
- **Identity**: Keep the written reference separate from the provider's project ID. Merge bindings only for the same environment, ecosystem, provider and established project ID. Never turn a module ID, title, or filename into a project lookup.
- **Discovery**: A missing mandatory module or an incompatible bundled copy can trigger acquisition. Try the requester's unambiguous lock edges and listed required projects. If the first inspected build declares none of the needed IDs, stop trying that project for this request. A release hint can order builds but cannot pin one. Prefer useful implicit pins over bundled replacements. Keep only packages reached by required loader edges from enabled roots.
- **User intent**: Declared-only mode checks the supplied set without expansion. Optional discovery explicitly requests provider-listed optional projects and keeps existing direct rules. A required module can keep a package active despite a disabled direct binding.
- **Lock replay**: `Previous` supplies project identity and the locked file variant. `PinPreserve` keeps an unpublished pin selectable on an unchanged target. `PinPrefer` tries an eligible pin before listing alternatives. Optional discovery requires listings.
- **Backtracking**: Undo branch-local selections, demands and hints together. Skip decisions only when the proven blockers exclude them. A rejection for one graph is not a permanent file rejection. Never infer exhaustion from repeated failures.
- **Operational abort**: `backtrackLimit` bounds work. Preserve `SearchLimitError` and the aborted rejection ledger on exhaustion. Neither an abort nor a failed acquisition proves incompatibility. Preserve cancellation and typed operational causes.

## Validation

- **Module identity**: Use `Target.ModuleIdentity` to scope an ID by environment, loader namespace and normalized spelling. Runtime modules (Minecraft, loader, MCDR, `Target.CoreModules`) answer before package modules. Namespace and descriptor precedence come from the catalog (`Ecosystem.Loads`, `ModuleNamespace`).
- **Precedence**: Select primary modules before exposing aliases or group-qualified identities. A native module outranks a bundled copy. Bundled variants in one package prefer the one the target satisfies. Copies from different packages compare versions. Two native modules with one identity in different packages are an error.
- **Evidence**: `ModuleProblem.Missing` names absent mandatory alternatives, not mismatched versions or guessed projects. Keep the requester, constraint, selected version and underlying cause available to callers. Report distinct rejections and consequential selection changes through the trace.
- **Acceptance**: Package-conflict acceptance allows package module problems as warnings, not runtime violations. Broken-graph acceptance prefers a clean graph. If later acquisition fails or the retry budget runs out, return the already accepted graph with an incomplete-search warning. Cancellation still aborts. Never waive filters or acquisition failures for the selected files.

## Targeted Tests

- Candidate decision & ordering: `go test ./resolve -run 'Test(DecideCandidate|OrderCandidatesNewestFirst)'`
- Selection and backtracking fuzzers: `go test ./resolve -run 'FuzzPackages(ProjectSelection|BacktrackDemand|ModuleGraph)'`
