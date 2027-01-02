# Package `input`

Parses package request syntax and provides path spellings for the command, upstream, and file-tracking layers.

## Responsibilities & Boundaries

- `Parse` reads `provider:name@version`. Provider and version are optional; an omitted provider lets routing choose, and an omitted version becomes `version.Any`. It trims surrounding whitespace and rejects an empty name, an empty or `none` version, and a second `@`.
- `Parse` preserves the written name. Slugs are for paths, not package or module identity.
- `Slug` produces one lowercase path segment from ASCII letter and digit runs.
- `TrackedPath` validates a workspace-relative tracked file path and rejects reserved state (`.lucy`, `.git`, `lucy.yaml`, `lucy-lock.yaml`).
- The package performs no network access and selects no ecosystem. `catalog` owns the domain types; callers choose the ecosystem and the provider.

## Testing

- `go test ./input`
