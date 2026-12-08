//go:build ignore

// The fixture is shared by all variants of the offline install benchmark.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mclucy/lucy/app"
	"github.com/mclucy/lucy/artifactstore"
	"github.com/mclucy/lucy/catalog"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/receipt"
	"github.com/mclucy/lucy/server"
)

const (
	gameVersion = "1.21.4"
	modVersion  = "1.0.0"
	modCount    = 24
)

func seed(root string) (resultErr error) {
	// The store lives under the data root the benchmarked binary resolves, so
	// that root is named explicitly instead of the store picking a default.
	paths, err := (app.Paths{}).Resolve()
	if err != nil {
		return err
	}
	store, err := artifactstore.OpenAt(filepath.Join(paths.Data, artifactstore.DirectoryName))
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, store.Close()) }()

	mods := make(map[string]document.Requirement, modCount)
	manifest := document.Manifest{
		SchemaVersion: document.ManifestSchemaVersion,
		Name:          "perf-offline-install",
		Server: document.ManifestServer{
			Directory: "server",
			Minecraft: gameVersion,
			Core: document.ManifestCore{
				Product:        server.ProductMinecraft,
				ProductVersion: gameVersion,
			},
			Packages: map[catalog.Ecosystem]map[string]document.Requirement{catalog.EcosystemFabric: mods},
		},
	}

	// Replay provisions artifacts by digest and does not run the server or mods.
	core, err := store.Put(bytes.NewReader([]byte("offline benchmark server\n")), nil)
	if err != nil {
		return fmt.Errorf("seed server artifact: %w", err)
	}
	lock := document.Lock{
		SchemaVersion: document.LockSchemaVersion,
		Server: document.LockedServer{
			Directory:   manifest.Server.Directory,
			Minecraft:   gameVersion,
			Product:     manifest.Server.Core.Product,
			CoreVersion: gameVersion,
			Artifact: catalog.Artifact{
				Provider:  catalog.ProviderMojang,
				ProjectID: "minecraft",
				Version:   gameVersion,
				Filename:  "server.jar",
				Hashes:    map[string]string{"sha256": core.Digest.Hex()},
			},
			Bootstrap: server.BootstrapMethodVanilla,
			Java:      document.LockedJava{Advisory: 21},
		},
		Packages: make([]document.Package, 0, modCount),
	}

	payload := make([]byte, 256<<10)
	for i := range modCount {
		project := fmt.Sprintf("perf-mod-%02d", i)
		ref := "modrinth:" + project
		mods[ref] = document.Requirement{Selector: modVersion}
		payload[0] = byte(i)
		artifact, err := store.Put(bytes.NewReader(payload), nil)
		if err != nil {
			return fmt.Errorf("seed %s: %w", project, err)
		}
		lock.Packages = append(lock.Packages, document.Package{
			Environment: server.EnvironmentServer,
			Ecosystem:   catalog.EcosystemFabric,
			Artifact: catalog.Artifact{
				Provider:  catalog.ProviderModrinth,
				ProjectID: project,
				Version:   modVersion,
				Filename:  project + ".jar",
				Hashes:    map[string]string{"sha256": artifact.Digest.Hex()},
			},
			Binding: document.BindPackage([]document.RequirementBinding{{
				Reference:   ref,
				Requirement: document.Requirement{Selector: modVersion},
			}}, nil, document.DependencyDormant),
		})
	}
	lock.ManifestFingerprint, err = manifest.Fingerprint()
	if err != nil {
		return fmt.Errorf("fingerprint fixture manifest: %w", err)
	}
	if err := document.ManifestFile(root).Write(&manifest); err != nil {
		return fmt.Errorf("write fixture manifest: %w", err)
	}
	return document.LockFile(root).Write(&lock)
}

func check(seedRoot string) error {
	lock, err := document.LockFile(seedRoot).Read()
	if err != nil {
		return err
	}
	want := map[string]string{
		filepath.Join(lock.Server.Directory, lock.Server.Filename): lock.Server.Hashes["sha256"],
	}
	for i := range lock.Packages {
		pkg := &lock.Packages[i]
		dir, err := lock.PackageDirectory(pkg)
		if err != nil {
			return err
		}
		want[filepath.Join(dir, pkg.Filename)] = pkg.Hashes["sha256"]
	}

	installed, err := receipt.Read(".")
	if err != nil {
		return fmt.Errorf("read installed receipt: %w", err)
	}
	if len(installed.Entries) != len(want) {
		return fmt.Errorf("receipt has %d managed entries, want %d", len(installed.Entries), len(want))
	}
	for _, entry := range installed.Entries {
		expected, ok := want[entry.Path]
		if !ok || entry.SHA256 != expected {
			return fmt.Errorf("unexpected receipt entry: %s", entry.Path)
		}
		data, err := os.ReadFile(entry.Path)
		if err != nil {
			return fmt.Errorf("read installed %s: %w", entry.Path, err)
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != expected {
			return fmt.Errorf("unexpected contents of installed %s", entry.Path)
		}
	}
	return nil
}
