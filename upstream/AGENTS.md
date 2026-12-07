# Upstream

Defines provider-neutral capability interfaces and normalized data conversion contracts for package discovery, resolution, and acquisition.

## Responsibilities & Invariants

- **Boundary**: `catalog` describes packages; `upstream` obtains remote metadata and artifacts. `upstream` never mutates workspace files or installs state.
- **Capability contracts**: `Registry` supplies search, project metadata, repository builds, and candidates. `HashLookup` identifies artifact content and reports project side labels. Server-pack resolution is a routing-level capability. Concrete server-product operations live in `upstream/routing`.
- **Provider neutrality**: Callers consume capability interfaces; concrete provider clients remain package-private under `internal/providers/` and are bound via `upstream/routing`.
- **Runtime inputs**: Server-product metadata operations receive the requested Minecraft version explicitly. Upstream must not depend on workspace discovery mechanics or filesystem state. Providers must never prompt for missing inputs; interactive input belongs to the command boundary.
- **Failure semantics**: Partial failures wrap as `ProviderError`. A `Lookup` outcome is `Resolved`, `Miss`, or `Failed`; `Failed` lists every provider attempt that did not identify the artifact, so it is an incomplete lookup rather than a clean miss. `Resolved` keeps the failures that preceded its match.

## Relevant Tests

- Provider conversion and response translation: `upstream/internal/providers/<provider>/*_test.go`.
