package operation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
	members     map[string]discovery.FileRole
	files       []install.AdoptedRuntimeFile
}

func captureRuntimeObservation(
	installation *discovery.Installation,
) (*runtimeObservation, error) {
	if installation == nil {
		return nil, nil
	}
	files, err := adoptedRuntimeFiles(installation)
	if err != nil {
		return nil, err
	}
	members := make(map[string]discovery.FileRole, len(installation.Files))
	for _, file := range installation.Files {
		members[file.Path] = file.Role
	}
	return &runtimeObservation{
		product:     installation.Identity.Product(),
		minecraft:   installation.Identity.MinecraftVersion(),
		coreVersion: installation.Identity.PrimaryRef().Version,
		members:     members,
		files:       files,
	}, nil
}

// verify rejects a change to the selected runtime's identity or membership.
func (o *runtimeObservation) verify(installation *discovery.Installation) error {
	if o == nil {
		if installation != nil {
			return errors.New("a runtime appeared after observation; rerun lucy init")
		}
		return nil
	}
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

// adoptedRuntimeFiles records the bytes of every regular file of a selected
// installation. A launcher alias stays unowned; discovery selects the canonical
// target when one exists.
func adoptedRuntimeFiles(
	installation *discovery.Installation,
) ([]install.AdoptedRuntimeFile, error) {
	if installation == nil {
		return nil, nil
	}
	files := make([]install.AdoptedRuntimeFile, 0, len(installation.Files))
	for _, f := range installation.Files {
		info, err := os.Lstat(f.Path)
		if err != nil {
			return nil, fmt.Errorf("inspect runtime file %s: %w", f.Path, err)
		}
		if !info.Mode().IsRegular() {
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			return nil, fmt.Errorf("runtime file %s is not a regular file", f.Path)
		}
		hashes, err := install.DigestFile(f.Path, map[string]string{"sha1": ""})
		if err != nil {
			return nil, fmt.Errorf("digest runtime file %s: %w", f.Path, err)
		}
		files = append(files, install.AdoptedRuntimeFile{
			Path:           f.Path,
			Role:           f.Role,
			ExpectedSHA256: hashes["sha256"],
			ExpectedHashes: hashes,
			ExpectedMode:   workspacewrite.EffectiveInstallMode(info.Mode().Perm()),
		})
	}
	return files, nil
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

// paperLineageProducts identify an installed build by the digest of the core
// jar. Every other product reports its build in its identity.
var paperLineageProducts = map[serverpkg.Product]string{
	serverpkg.ProductPaper:  "sha256",
	serverpkg.ProductPurpur: "md5",
	serverpkg.ProductFolia:  "sha256",
}

func paperLineageProduct(product serverpkg.Product) bool {
	_, ok := paperLineageProducts[product]
	return ok
}

// identifyInstalledCoreBuild asks the source which build the installed Paper
// or Purpur jar is, using the digest that source identifies builds by.
func (s *Service) identifyInstalledCoreBuild(
	ctx context.Context,
	root string,
	installation *discovery.Installation,
	product serverpkg.Product,
) (version.Version, bool, error) {
	if installation == nil || installation.CorePath == "" {
		return "", false, nil
	}
	algorithm, known := paperLineageProducts[product]
	if !known {
		return "", false, fmt.Errorf("product %s has no build digest", product)
	}
	path := installation.CorePath
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	hashes, err := install.DigestFile(path, map[string]string{algorithm: ""})
	if err != nil {
		return "", false, fmt.Errorf("read %s jar: %w", product, err)
	}
	build, found, err := s.source.IdentifyBuild(
		ctx,
		product,
		installation.Identity.MinecraftVersion(),
		hashes[algorithm],
	)
	if err != nil {
		return "", false, fmt.Errorf("identify installed %s build: %w", product, err)
	}
	return build, found, nil
}
