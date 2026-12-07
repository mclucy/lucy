package workspacewrite

import (
	"encoding/hex"
	"fmt"
	"os"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/fileidentity"
)

// Image describes the content state of one path.
//
//sumtype:decl
type Image interface{ isImage() }

// Absent means the path holds no entry.
type Absent struct{}

// Present names one file content and permission state.
type Present struct {
	Digest cas.Digest
	Mode   uint32
}

func (Absent) isImage()  {}
func (Present) isImage() {}

// Effect describes what a commit publishes at one path.
//
//sumtype:decl
type Effect interface{ isEffect() }

// Replace publishes After at the path.
type Replace struct{ After Present }

// Remove prunes the path.
type Remove struct{}

// Append adds Data after the before image contents.
type Append struct{ Data string }

// Keep publishes nothing; it records that the path must still hold Before.
type Keep struct{}

func (Replace) isEffect() {}
func (Remove) isEffect()  {}
func (Append) isEffect()  {}
func (Keep) isEffect()    {}

func digestFromHex(text string) (cas.Digest, error) {
	var digest cas.Digest
	if len(text) != 64 {
		return digest, fmt.Errorf("sha256 must be 64 hex characters")
	}
	if _, err := hex.Decode(digest[:], []byte(text)); err != nil {
		return digest, fmt.Errorf("sha256 is not hex: %w", err)
	}
	return digest, nil
}

// ImageOf converts an install planning image into the journal image union.
func ImageOf(image *InstallImage) (Image, error) {
	if image == nil {
		return Absent{}, nil
	}
	digest, err := digestFromHex(image.SHA256)
	if err != nil {
		return nil, err
	}
	return Present{Digest: digest, Mode: image.Mode}, nil
}

// InstallImageOf converts a journal image into the install planning form. It
// returns nil for an absent path.
func InstallImageOf(image Image) *InstallImage {
	switch value := image.(type) {
	case Absent:
		return nil
	case Present:
		return &InstallImage{SHA256: value.Digest.Hex(), Mode: value.Mode}
	}
	return nil
}

// ImageDigest reports the content digest of a present image.
func ImageDigest(image Image) (cas.Digest, bool) {
	switch value := image.(type) {
	case Absent:
		return cas.Digest{}, false
	case Present:
		return value.Digest, true
	}
	return cas.Digest{}, false
}

// ImagesEqual reports whether two journal images match exactly.
func ImagesEqual(left, right Image) bool {
	return ImagesMatch(left, right, true)
}

// ImagesMatch reports whether current matches expected.
func ImagesMatch(current, expected Image, compareMode bool) bool {
	currentPresent, currentOK := current.(Present)
	expectedPresent, expectedOK := expected.(Present)
	if !currentOK || !expectedOK {
		return currentOK == expectedOK
	}
	if currentPresent.Digest != expectedPresent.Digest {
		return false
	}
	return !compareMode || currentPresent.Mode == expectedPresent.Mode
}

// ObserveImage observes the content digest and effective permission mode of
// relative beneath files.
func ObserveImage(
	files *os.Root,
	relative string,
	memo *fileidentity.Memo,
) (Image, error) {
	observation, err := memo.ObserveRoot(files, relative, nil)
	if err != nil {
		return nil, err
	}
	if !observation.Exists {
		return Absent{}, nil
	}
	if !observation.Regular {
		return nil, fmt.Errorf("path %s is not a regular file", relative)
	}
	digest, err := digestFromHex(observation.Hashes["sha256"])
	if err != nil {
		return nil, err
	}
	return Present{
		Digest: digest,
		Mode:   EffectiveInstallMode(observation.Mode.Perm()),
	}, nil
}

// JournalName is the workspace-relative path of the transaction journal.
const JournalName = InstallJournalName
