// Package cas stores immutable contents independently of consumer metadata.
package cas

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

// Digest is an SHA-256 address. Its serialized form includes the algorithm name.
type Digest [sha256.Size]byte

// DigestFile returns the SHA-256 address of the file at path.
func DigestFile(path string) (Digest, error) {
	file, err := os.Open(path)
	if err != nil {
		return Digest{}, err
	}
	defer file.Close()
	return DigestReader(file)
}

// DigestReader returns the SHA-256 address of the bytes reader produces.
func DigestReader(reader io.Reader) (Digest, error) {
	hasher := sha256.New()
	if _, err := io.Copy(hasher, reader); err != nil {
		return Digest{}, err
	}
	var digest Digest
	hasher.Sum(digest[:0])
	return digest, nil
}

// ParseDigest accepts only the canonical sha256:<lowercase-hex> representation.
func ParseDigest(value string) (Digest, error) {
	var digest Digest
	raw, ok := strings.CutPrefix(value, "sha256:")
	if !ok || len(raw) != sha256.Size*2 || strings.ToLower(raw) != raw {
		return digest, fmt.Errorf("expected sha256:<64 lowercase hexadecimal characters>")
	}
	if _, err := hex.Decode(digest[:], []byte(raw)); err != nil {
		return Digest{}, fmt.Errorf("invalid sha256 digest")
	}
	return digest, nil
}

func (d Digest) String() string {
	text, _ := d.MarshalText()
	return string(text)
}

// Hex is the filename-safe digest without its algorithm prefix.
func (d Digest) Hex() string {
	return hex.EncodeToString(d[:])
}

func (d Digest) MarshalText() ([]byte, error) {
	text := make([]byte, 7+sha256.Size*2)
	copy(text, "sha256:")
	hex.Encode(text[7:], d[:])
	return text, nil
}

func (d *Digest) UnmarshalText(text []byte) error {
	parsed, err := ParseDigest(string(text))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// Object records storage facts alone; filenames and retention policies belong to consumers.
type Object struct {
	Digest Digest `json:"digest"`
	Size   int64  `json:"size"`
}
