package cache

import (
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"hash"
	"time"

	"github.com/mclucy/lucy/cas"
	"github.com/mclucy/lucy/internal/union"
)

// EntryKind distinguishes artifact entries (large, immutable binaries like
// server JARs and mods) from metadata entries (small, frequently refreshed
// manifests and version indexes).
type EntryKind uint8

const (
	KindMetadata EntryKind = iota
	KindArtifact
)

func (k EntryKind) String() string {
	switch k {
	case KindMetadata:
		return "metadata"
	case KindArtifact:
		return "artifact"
	default:
		return "unknown"
	}
}

// HashAlgorithm identifies the hash function a caller supplies for request
// verification. Different upstream sources publish different algorithms:
// Mojang uses SHA-1, Modrinth provides SHA-1 and SHA-512, and Lucy addresses
// stored content by SHA-256.
type HashAlgorithm uint8

const (
	HashNone HashAlgorithm = iota
	HashSHA1
	HashSHA256
	HashSHA512
)

func (h HashAlgorithm) String() string {
	switch h {
	case HashNone:
		return "none"
	case HashSHA1:
		return "sha1"
	case HashSHA256:
		return "sha256"
	case HashSHA512:
		return "sha512"
	}
	return "none"
}

// Integrity is the upstream digest a cached entry was verified against.
//
//sumtype:decl
type Integrity interface {
	isIntegrity()
	// hash returns the hasher for an algorithm that is not the content
	// address. SHA-256 and unverified content need none.
	hash() hash.Hash
	// verify compares the upstream digest with the staged content. hasher is
	// the hasher for this variant, already fed the content when non-nil.
	verify(content cas.Digest, hasher hash.Hash) error
	valid() bool
}

// Unverified records content that carried no upstream digest.
type Unverified struct{}

// SHA1 records an upstream SHA-1 digest.
type SHA1 struct {
	Expected string `json:"expected"`
}

// SHA256 records an upstream SHA-256 digest.
type SHA256 struct {
	Expected string `json:"expected"`
}

// SHA512 records an upstream SHA-512 digest.
type SHA512 struct {
	Expected string `json:"expected"`
}

func (Unverified) isIntegrity() {}
func (SHA1) isIntegrity()       {}
func (SHA256) isIntegrity()     {}
func (SHA512) isIntegrity()     {}

func (Unverified) hash() hash.Hash { return nil }
func (SHA1) hash() hash.Hash       { return sha1.New() }
func (SHA256) hash() hash.Hash     { return nil }
func (SHA512) hash() hash.Hash     { return sha512.New() }

func (Unverified) verify(cas.Digest, hash.Hash) error { return nil }
func (e SHA1) verify(_ cas.Digest, hasher hash.Hash) error {
	return compareDigest("sha1", e.Expected, hasherHex(hasher))
}

func (e SHA256) verify(content cas.Digest, _ hash.Hash) error {
	return compareDigest("sha256", e.Expected, content.Hex())
}

func (e SHA512) verify(_ cas.Digest, hasher hash.Hash) error {
	return compareDigest("sha512", e.Expected, hasherHex(hasher))
}

func hasherHex(hasher hash.Hash) string {
	if hasher == nil {
		return ""
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func compareDigest(algorithm, expected, actual string) error {
	if actual != expected {
		return fmt.Errorf(
			"integrity verification failed (%s): expected %s, got %s",
			algorithm, expected, actual,
		)
	}
	return nil
}

func (Unverified) valid() bool { return true }
func (e SHA1) valid() bool     { return validDigestHex(e.Expected, sha1.Size*2) }
func (e SHA256) valid() bool   { return validDigestHex(e.Expected, sha256.Size*2) }
func (e SHA512) valid() bool   { return validDigestHex(e.Expected, sha512.Size*2) }

func validIntegrity(integrity Integrity) bool {
	return integrity != nil && integrity.valid()
}

func validDigestHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

var integrityVariants = union.New([]union.Variant[Integrity]{
	{Kind: "unverified", Zero: Unverified{}},
	{Kind: "sha1", Zero: SHA1{}},
	{Kind: "sha256", Zero: SHA256{}},
	{Kind: "sha512", Zero: SHA512{}},
}...)

func IntegrityUnion() union.Definition { return integrityVariants }

// integrityOf pairs a request's algorithm and expected digest. Without an
// expectation the content is stored unverified.
func integrityOf(algorithm HashAlgorithm, expected string) Integrity {
	if expected == "" {
		return Unverified{}
	}
	switch algorithm {
	case HashSHA1:
		return SHA1{Expected: expected}
	case HashSHA256:
		return SHA256{Expected: expected}
	case HashSHA512:
		return SHA512{Expected: expected}
	case HashNone:
	}
	return Unverified{}
}

// Entry is the metadata record for one cached blob. ContentHash (always
// SHA-256) addresses the blob in the store; Integrity carries the
// upstream-provided digest, which may use a different algorithm.
type Entry struct {
	Kind        EntryKind `json:"kind"`
	Filename    string    `json:"filename"`
	Size        int64     `json:"size"`
	ContentHash string    `json:"content_hash"`
	Integrity   Integrity `json:"integrity"`
	Expiration  time.Time `json:"expiration"`
	Key         string    `json:"key"`
	CreatedAt   time.Time `json:"created_at"`
}

type entryJSON Entry

func (e Entry) MarshalJSONTo(enc *jsontext.Encoder) error {
	if e.Integrity == nil {
		e.Integrity = Unverified{}
	}
	return json.MarshalEncode(
		enc,
		entryJSON(e),
		json.WithMarshalers(integrityVariants.Marshalers()),
	)
}

func (e *Entry) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return json.UnmarshalDecode(
		dec,
		(*entryJSON)(e),
		json.WithUnmarshalers(integrityVariants.Unmarshalers()),
	)
}
