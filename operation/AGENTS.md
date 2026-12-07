# Package `operation`

`operation` orchestrates workspace lifecycle commands (`Create`, `Initialize`, `Sync`, `Add`, `Downgrade`, `Remove`, `Upgrade`, `Deinitialize`, `RenameServer`, `SetJava`).

## Responsibilities & Boundaries

- Coordinates multi-step workspace workflows across `install.Service`, routing `Source`, `serverregistry.Registry`, and document models.
- Prepares documents, evaluates server runtime environments, and plans upgrades without owning low-level file transactions.

## Invariants & Behavior

- **Explicit Dependency Injection**: `Service` never accesses global singletons. Dependencies (`install.Service`, `Source`, `serverregistry.Registry`, `log.Logger`) must be passed explicitly into `NewService`.
- **Workspace Locking & Recovery**: Mutating operations serialize through the workspace writer lock (`workspacewrite.Lock` on `.lucy/writer.lock`) and run journal recovery (`filetrack.RecoverLocked`) before applying mutations. Read-heavy workflows (e.g. `PlanUpgrade` preflight or target inspection) may inspect documents or paths prior to acquiring the lock.
- **Retention Leases & Registry**: Candidate-resolving workflows (`Create`, `Initialize`, `PlanUpgrade`, `Downgrade`) acquire an artifact store lease (`Store.AcquireLease`) to shield staged files from retention sweeps. Workspaces are recorded in `serverregistry.Registry` only after their lock is visible; initialization registers after its manifest/lock/receipt transaction commits and before the operation lease closes, because the registry reads the manifest and the sweep must never trace a workspace whose documents were never published.
- **Document Pinning**: Workflows capture manifest and lock fingerprints (`pinWorkspaceDocuments`) before passing options to `install.Service`, rejecting concurrent external workspace edits.
- **Downgrade Selection**: `Downgrade` requires a current lock and freezes its server and MCDReforged runtime. Requested direct roots move to older package labels; each chosen build is its project's only candidate. `--force` accepts package conflicts, not runtime violations or overwrites. Locked and offline modes are rejected before workspace acquisition. Selection and resolution failures publish nothing; application retains normal transaction and post-commit provisioning semantics.
- **Upgrade Selection**: `PlanUpgrade` requires a current lock and freezes its server and MCDReforged runtime. With no targets it chooses every enabled root; named targets must be enabled direct roots. Chosen roots drop their previous package and filter candidate listings to the locked version as a floor, so the newest compatible build wins without ever moving below the lock. Other roots are pinned by exact selector. Floating target selectors stay floating, and exact target pins are repinned to the selected version. `ApplyUpgrade` uses the ordinary installation transaction.
- **Phased Error Recovery**: `CreateFailure` is a sealed union whose `CreateResolveFailure`, `CreatePublishFailure`, `CreateRegistrationFailure`, and `CreateInstallFailure` variants distinguish pre-publish aborts from post-publish installation failures where declared files remain intact for retry.

## Targeted Tests

- Workspace initialization & selection: `go test ./operation -run TestInitializeWritesDeclarationForVanillaLayout`
- File tracking and runtime pins: `go test ./operation -run TestFileCommandsPreserveRuntimePinsAndReceipt`
- Server rename safety: `go test ./operation -run TestRenameServerChangesOnlyManifestName`
- Upgrade base verification: `go test ./operation -run TestVerifyRecoveredBaseRejectsRename`
