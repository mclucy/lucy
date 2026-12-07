package cache

import (
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"time"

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
type Integrity interface{ isIntegrity() }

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
	case HashNone:
		return Unverified{}
	case HashSHA1:
		return SHA1{Expected: expected}
	case HashSHA256:
		return SHA256{Expected: expected}
	case HashSHA512:
		return SHA512{Expected: expected}
	}
	return Unverified{}
}

func validIntegrity(integrity Integrity) bool {
	switch integrity := integrity.(type) {
	case Unverified:
		return true
	case SHA1:
		return validDigestHex(integrity.Expected, sha1.Size*2)
	case SHA256:
		return validDigestHex(integrity.Expected, sha256.Size*2)
	case SHA512:
		return validDigestHex(integrity.Expected, sha512.Size*2)
	}
	return false
}

func validDigestHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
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
