// Package cipher provides runtime decryption for embedded secrets. It deters
// casual extraction, not a determined attacker.
//
// Build-time material is split into four linker fragments and optionally bound
// to a release identity (version + commit) via AEAD associated data.
package cipher

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
)

// Linker-injected material. Set only via -X at build time; never set in source.
var (
	keyA        string
	keyB        string
	ciphertextA string
	ciphertextB string

	// Public release identity used as AEAD associated data. Both empty means
	// local unbound material; both set means a tagged release.
	releaseVersion string
	releaseCommit  string
)

// adDomain separates ciphertexts of this format. Bump it if the AD format
// changes.
const adDomain = "lucy-cipher-v1"

// Decode decrypts the embedded ciphertext and returns the plaintext API key.
// Empty embedding returns ("", nil); partial material, bad hex, wrong key
// length, incomplete identity, or short ciphertext returns an error.
func Decode() (string, error) {
	if keyA == "" && keyB == "" && ciphertextA == "" && ciphertextB == "" {
		return "", nil
	}
	if keyA == "" || keyB == "" || ciphertextA == "" || ciphertextB == "" {
		return "", errors.New("cipher: partial embedded material")
	}
	keyBytes, err := hex.DecodeString(keyA + keyB)
	if err != nil {
		return "", fmt.Errorf("cipher: malformed key hex: %w", err)
	}
	if len(keyBytes) != chacha20poly1305.KeySize {
		return "", errors.New("cipher: incorrect key length")
	}
	data, err := hex.DecodeString(ciphertextA + ciphertextB)
	if err != nil {
		return "", fmt.Errorf("cipher: malformed ciphertext hex: %w", err)
	}
	ad, err := associatedData(releaseVersion, releaseCommit)
	if err != nil {
		return "", err
	}
	aead, err := chacha20poly1305.NewX(keyBytes)
	if err != nil {
		return "", err
	}
	if len(data) < aead.NonceSize() {
		return "", errors.New("cipher: ciphertext too short")
	}
	plaintext, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], ad)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// GenerateKey returns a fresh 32-byte key from crypto/rand.
func GenerateKey() ([]byte, error) {
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("cipher: generate key: %w", err)
	}
	return key, nil
}

// Encrypt encrypts plaintext with key, binding associated data for version and
// commit. Both identity fields must be empty or both nonempty. It returns
// hex(nonce || ciphertext).
func Encrypt(key []byte, plaintext, version, commit string) (string, error) {
	if len(key) != chacha20poly1305.KeySize {
		return "", errors.New("cipher: incorrect key length")
	}
	ad, err := associatedData(version, commit)
	if err != nil {
		return "", err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("cipher: read nonce: %w", err)
	}
	out := aead.Seal(nonce, nonce, []byte(plaintext), ad)
	return hex.EncodeToString(out), nil
}

// associatedData builds the canonical AD sequence:
// lucy-cipher-v1 \0 <version> \0 <commit>.
func associatedData(version, commit string) ([]byte, error) {
	if (version == "") != (commit == "") {
		return nil, errors.New("cipher: incomplete release identity")
	}
	ad := make([]byte, 0, len(adDomain)+len(version)+len(commit)+2)
	ad = append(ad, adDomain...)
	ad = append(ad, 0)
	ad = append(ad, version...)
	ad = append(ad, 0)
	ad = append(ad, commit...)
	return ad, nil
}
