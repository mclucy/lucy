package artifact

import (
	"archive/zip"

	"github.com/mclucy/lucy/catalog"
)

// descriptorView selects what a descriptor read reports.
type descriptorView uint8

const (
	moduleDescriptors descriptorView = iota
	packageDescriptors
)

// descriptorRead carries the archive context of one descriptor read.
type descriptorRead struct {
	member    string
	minecraft string
	view      descriptorView
	inputs    *descriptorInputs
}

// descriptorDecoder decodes one loader descriptor in the requested view.
type descriptorDecoder func(*zip.Reader, descriptorRead) (*decodedDescriptor, error)

// descriptorEntry decodes one loader descriptor in either view.
type descriptorEntry struct {
	// ecosystem scopes the entry to the loader that reads its descriptor. A
	// package-only entry names its ecosystem as well, and its decoder reports
	// no module.
	ecosystem catalog.Ecosystem
	decode    descriptorDecoder
}

// descriptorEntries lists every loader descriptor in package reader priority
// order.
var descriptorEntries = []descriptorEntry{
	{catalog.EcosystemQuilt, decodeQuiltDescriptor},
	{catalog.EcosystemFabric, decodeFabricDescriptor},
	{catalog.EcosystemForge, decodeForgeDescriptor},
	{catalog.EcosystemForge, decodeForgeLegacyDescriptor},
	{catalog.EcosystemNeoForge, decodeNeoForgeDescriptor},
	{catalog.EcosystemBukkit, decodeBukkitDescriptor},
	{catalog.EcosystemVelocity, decodeVelocityDescriptor},
	{catalog.EcosystemBungeeCord, decodeBungeeCordDescriptor},
	{catalog.EcosystemSponge, decodeSpongeDescriptor},
	{catalog.EcosystemMCDR, decodeMCDRDescriptor},
}

func descriptorEntryFor(ecosystem catalog.Ecosystem) (descriptorEntry, bool) {
	for _, entry := range descriptorEntries {
		if entry.ecosystem == ecosystem {
			return entry, true
		}
	}
	return descriptorEntry{}, false
}

// readDescriptors dispatches one archive through the descriptor table. A
// package read visits every entry; a module read follows the loader's
// descriptor precedence and keeps the first descriptor it carries.
func readDescriptors(
	zipRdr *zip.Reader,
	loader catalog.Ecosystem,
	input descriptorRead,
) ([]*decodedDescriptor, error) {
	switch input.view {
	case packageDescriptors:
		var decoded []*decodedDescriptor
		for _, entry := range descriptorEntries {
			result, err := entry.decode(zipRdr, input)
			if err != nil {
				continue
			}
			if result != nil {
				decoded = append(decoded, result)
			}
		}
		return decoded, nil
	case moduleDescriptors:
		for _, ecosystem := range loader.Loads() {
			entry, ok := descriptorEntryFor(ecosystem)
			if !ok {
				continue
			}
			result, err := entry.decode(zipRdr, input)
			if err != nil {
				return nil, err
			}
			if result != nil {
				return []*decodedDescriptor{result}, nil
			}
		}
		return nil, nil
	}
	return nil, nil
}
