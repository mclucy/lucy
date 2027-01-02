# document

Package `document` owns the persisted server specification files: the manifest declaration (`lucy.yaml`), the lock resolution (`lucy-lock.yaml`), and their YAML codec.

## Responsibilities

- **Manifest Declaration (`lucy.yaml`)**: Records user intent, version selectors, server product definitions, tracked file policies, and package requirements grouped by ecosystem.
- **Lock Resolution (`lucy-lock.yaml`)**: Records fully resolved server inputs, the selected bootstrap method, pinned artifacts, requirement bindings, bootstrap inputs, and the `manifest_fingerprint` linking back to the declaration.
- **State Boundary**: Owns declarative intent and resolution only. Committed installation state belongs in `receipt` (`.lucy/install.yaml`), while live runtime observation belongs in `workspace`.

## Canonicalization & Codec Boundaries

- **Semantic Fingerprints**: Document `Fingerprint()` methods produce a `sha256:<hex>` digest over deterministic JSON of normalized content.
  - The manifest fingerprint excludes the server name and workspace scripts. Editing either preserves the locked resolution.
  - Lock fingerprint normalizes declaration order and canonical forms so formatting variations do not change identity.
- **Comment-Preserving Codec**: `MergeYAML` rewrites an existing YAML tree in place and keeps every comment it carries; fresh documents are plain `yaml.Dump` output. Union-typed fields (`JavaSelection`, `Binding`, `FilePolicy`) decode at this boundary through their custom YAML hooks, so the persisted document stays human-readable.
- **YAML Types**: Codecs and custom hooks use `go.yaml.in/yaml/v4`. Every `yaml.Node` hook must use that package's type; mixing major-version node types causes a migration error rather than invoking the hook.
- **Path Safety**: Normalization and validation enforce safe relative paths and reject path traversal before persistence.

## Relevant Tests

- `document/document_manifest_test.go`: Manifest decoding, normalization, and fuzzing.
- `document/document_lock_test.go`: Lock replay persistence and requirement binding fuzzing.
- `document/document_lock_fingerprint_test.go`: Deterministic canonical lock fingerprinting.
- `document/document_manifest_java_test.go`: Java version and distribution normalization.
