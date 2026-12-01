# Package `input`

Parses package request syntax and provides the name and path spellings shared by the command, upstream, artifact, and file-tracking layers.

## Responsibilities & Boundaries

- `Parse` reads `provider:name@version`. Provider and version are optional; an omitted provider lets routing choose, and an omitted version becomes `version.Any`. It trims surrounding whitespace and rejects an empty name, an empty or `none` version, and a second `@`.
- `Parse` preserves the written name. Normalization is explicit, so a literal upstream identifier is never changed before a provider tries it.
- `ProjectNameCandidates` returns the spellings a provider tries, most literal first: the written name, its slug form, then the slug form with underscores instead of hyphens. An ASCII letters-and-digits name is an opaque ID and stays verbatim.
- `ToProjectName` lowercases a project name and collapses each run of spaces or underscores to one hyphen. Other punctuation is preserved because names may be Maven coordinates or provider paths.
- `Slug` produces one lowercase path segment from ASCII letter and digit runs.
- `TrackedPath` validates a workspace-relative tracked file path and rejects reserved state (`.lucy`, `.git`, `lucy.yaml`, `lucy-lock.yaml`).
- The package performs no network access and selects no ecosystem. `catalog` owns the domain types; callers choose the ecosystem and the provider.

## Testing

- `go test ./input`
