package operation

import (
	"errors"
	"fmt"
	"os"

	"github.com/mclucy/lucy/install"
	"github.com/mclucy/lucy/internal/workspacewrite"
	serverpkg "github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace"
	"github.com/mclucy/lucy/workspace/discovery"
)

// runtimeObservation binds the selected runtime identity, membership, and
// regular-file bytes observed before identification performs network work.
// Adoption may only publish these bytes.
type runtimeObservation struct {
	product     serverpkg.Product
	minecraft   version.Version
	coreVersion version.Version
	coreHashes  map[string]string
	members     map[string]discovery.FileRole
	files       []install.AdoptedRuntimeFile
}

func (o *runtimeObservation) needsBuildLookup() bool {
	return o.coreVersion == version.Unknown && o.minecraft != version.Unknown
}

func captureRuntimeObservation(installation *discovery.Installation) (*runtimeObservation, error) {
	observation := &runtimeObservation{
		product:     installation.Identity.Product(),
		minecraft:   installation.Identity.MinecraftVersion(),
		coreVersion: installation.Identity.PrimaryRef().Version,
		members:     make(map[string]discovery.FileRole, len(installation.Files)),
		files:       make([]install.AdoptedRuntimeFile, 0, len(installation.Files)),
	}
	for _, f := range installation.Files {
		observation.members[f.Path] = f.Role
		info, err := os.Lstat(f.Path)
		if err != nil {
			return nil, fmt.Errorf("inspect runtime file %s: %w", f.Path, err)
		}
		if !info.Mode().IsRegular() {
			// A launcher alias stays unowned. Discovery records the canonical target.
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			return nil, fmt.Errorf("runtime file %s is not a regular file", f.Path)
		}
		algorithms := map[string]string{"sha1": ""}
		if f.Path == installation.CorePath && observation.needsBuildLookup() {
			// Purpur publishes only MD5. DigestFile already computes SHA-256.
			algorithms["md5"] = ""
		}
		hashes, err := install.DigestFile(f.Path, algorithms)
		if err != nil {
			return nil, fmt.Errorf("digest runtime file %s: %w", f.Path, err)
		}
		if f.Path == installation.CorePath {
			observation.coreHashes = hashes
		}
		observation.files = append(observation.files, install.AdoptedRuntimeFile{
			Path:           f.Path,
			Role:           f.Role,
			ExpectedSHA256: hashes["sha256"],
			ExpectedHashes: hashes,
			ExpectedMode:   workspacewrite.EffectiveInstallMode(info.Mode().Perm()),
		})
	}
	return observation, nil
}

// verify rejects a change to the selected runtime's identity or membership.
func (o *runtimeObservation) verify(installation *discovery.Installation) error {
	if installation == nil {
		return errors.New("the observed runtime disappeared during initialization")
	}
	if installation.Identity.Product() != o.product ||
		installation.Identity.MinecraftVersion() != o.minecraft ||
		installation.Identity.PrimaryRef().Version != o.coreVersion {
		return errors.New("the observed runtime identity changed during initialization")
	}
	if len(installation.Files) != len(o.members) {
		return errors.New("the observed runtime membership changed during initialization")
	}
	for _, file := range installation.Files {
		if role, ok := o.members[file.Path]; !ok || role != file.Role {
			return errors.New("the observed runtime membership changed during initialization")
		}
	}
	return nil
}

// initResult carries the observations of a failed initialization so the
// command boundary can present them alongside the failure.
func initResult(observed *workspace.Workspace) *InitResult {
	if observed == nil {
		return nil
	}
	return &InitResult{
		Warnings:  observed.Warnings,
		Discovery: observed.Discovery,
	}
}

func concreteVersion(v version.Version) bool {
	return v != "" && !v.IsInvalid() && !v.CanInfer()
}
