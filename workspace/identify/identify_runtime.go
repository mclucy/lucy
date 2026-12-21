package identify

import (
	"context"
	"fmt"

	"github.com/mclucy/lucy/server"
	"github.com/mclucy/lucy/upstream"
	"github.com/mclucy/lucy/version"
	"github.com/mclucy/lucy/workspace/discovery"
)

type BuildSource interface {
	BuildRecognizer(server.Product) upstream.BuildRecognizer
}

// RuntimeBuild separates the local evidence needed at capture time from the
// upstream lookup that can run only after adoption has pinned the files.
type RuntimeBuild struct {
	Product    server.Product
	Minecraft  version.Version
	local      version.Version
	recognizer upstream.BuildRecognizer
}

func Runtime(identity discovery.Identity, source BuildSource) RuntimeBuild {
	primary := identity.PrimaryRef()
	build := RuntimeBuild{
		Product:   identity.Product(),
		Minecraft: identity.MinecraftVersion(),
		local:     primary.Version,
	}
	if build.Product == server.ProductUnknown {
		build.Product = server.Product(primary.Name.String())
	}
	if build.local == version.Unknown && build.Minecraft != version.Unknown {
		build.recognizer = source.BuildRecognizer(build.Product)
	}
	return build
}

func (b RuntimeBuild) DigestAlgorithm() string { return b.recognizer.Algorithm }

// Version returns an empty version when the product has no recognition
// capability. A supported product without a matching build returns Unknown.
func (b RuntimeBuild) Version(ctx context.Context, hashes map[string]string) (version.Version, error) {
	if b.local != version.Unknown {
		return b.local, nil
	}
	if b.recognizer.Match == nil {
		return "", nil
	}
	digest := hashes[b.recognizer.Algorithm]
	if digest == "" {
		return version.Unknown, nil
	}
	build, found, err := b.recognizer.Match(ctx, b.Minecraft, digest)
	if err != nil {
		return "", fmt.Errorf("identify installed %s build: %w", b.Product, err)
	}
	if !found || build == "" || build.IsInvalid() || build.CanInfer() {
		return version.Unknown, nil
	}
	return build, nil
}
