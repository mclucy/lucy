# Upstream Routing

Applies provider selection policy, parallel execution strategies, and server product resolution across configured upstream providers.

## Responsibilities & Policy

- **Provider composition**: `Router` instantiates and wires private provider implementations over a shared network cache and optional credentials (such as CurseForge API key). Callers interact through capability interfaces.
- **Candidate selection**: `ResolveSearchProviders` and `ResolveInfoProviders` map an ecosystem to ordered `upstream.Registry` entries. Unspecified platforms use the default auto list (Modrinth, optional CurseForge, MCDR). Static capability tables define ecosystem support. Builds and candidates dispatch through the registry entry rather than per-provider switches.

## Execution & Provenance

- **Parallel fan-out**: `SearchMany` queries providers concurrently, returning all successful result sets while accumulating non-fatal `ProviderError` entries.
- **Project lookup**: `LookupInfo` consumes concurrent answers in `providersInPriorityOrder`. Only a clean miss advances to the next provider. Once a project wins, do not wait for another answer or change sources to find compatible builds.
- **Batched hash lookup**: `ResolveArtifactsByHash` sends input-aligned fingerprints through `LookupArtifacts`, giving each provider its unresolved inputs in order. Duplicate digests share one upstream lookup, but every input keeps its result. Lookups run in priority order (Modrinth, then optional CurseForge). An unknown hash is a `Miss`; an input whose only attempts failed is `Failed` with the provider errors. `ResolveArtifactByHash` remains the single-artifact path.
- **Server product resolution**: `ResolveServerProduct` resolves vanilla and loader server runtimes (Mojang, Forge, NeoForge, Fabric, Quilt, Paperclip, Purpur, GitHub forks) through a table keyed by `server.Product`, enforcing trusted Maven sidecar checksums or API digest manifests before staging. Server inputs and loader checksums arrive through a bounded worker pool with a per-host limit; results keep input order and the first failure in that order is reported. `Router.IdentifyBuild` matches captured core digests against the product's published builds.
- **Loader meta**: `New` binds one `loadermeta.Provider` per Fabric-style loader. `loaderRuntimes` maps each server product to that provider's definition, ecosystem, and bootstrap method. Fabric and Quilt share one profile library path, pin the loader core and every profile library to the repository `.sha256` sidecar, and record the loader's descriptor modules at resolution.

## Architecture Invariants

- **IoC boundary**: Retain operation-specific capability interfaces at the execution boundary. The internal provider catalog is compiled plumbing, not a dynamic dependency-injection container.
- **Policy authority**: Maintain selection and ecosystem rules as centralized authoritative data tables rather than ad-hoc switch statements in callers.

