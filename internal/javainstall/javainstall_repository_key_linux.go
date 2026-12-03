//go:build linux

package javainstall

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
)

// repositoryKeyMaxBytes is the largest key file Lucy accepts. A vendor key is
// a few kilobytes.
const repositoryKeyMaxBytes = 1 << 20

func addRepositoryKey(
	ctx context.Context,
	key *RepositoryKey,
	policy Policy,
	host *Host,
	input io.Reader,
	out io.Writer,
) error {
	entity, err := fetchRepositoryKey(ctx, key, host)
	if err != nil {
		return err
	}
	data, err := serializeRepositoryKey(entity, key.Armored)
	if err != nil {
		return err
	}
	return writeRootFile(ctx, key.Path, data, policy, host, input, out)
}

// fetchRepositoryKey downloads and verifies the pinned key. A key URL must
// use HTTPS, because the pin protects only the key that arrives.
func fetchRepositoryKey(
	ctx context.Context,
	key *RepositoryKey,
	host *Host,
) (*openpgp.Entity, error) {
	address, err := url.Parse(key.URL)
	if err != nil {
		return nil, fmt.Errorf("parse repository key URL: %w", err)
	}
	if !strings.EqualFold(address.Scheme, "https") || address.Host == "" {
		return nil, fmt.Errorf(
			"repository key URL must use HTTPS: %s",
			key.URL,
		)
	}
	host.logger.Debug("fetching repository key", "url", key.URL)
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	response, err := host.request(probeCtx, key.URL)
	if err != nil {
		return nil, fmt.Errorf("fetch repository key: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(
			"fetch repository key: status %s",
			response.Status,
		)
	}
	data, err := io.ReadAll(
		io.LimitReader(response.Body, repositoryKeyMaxBytes+1),
	)
	if err != nil {
		return nil, fmt.Errorf("read repository key: %w", err)
	}
	if int64(len(data)) > repositoryKeyMaxBytes {
		return nil, errors.New("repository key exceeds 1 MiB")
	}
	entity, err := verifyRepositoryKey(data, key.Fingerprint)
	if err != nil {
		return nil, err
	}
	return entity, nil
}

// verifyRepositoryKey returns the key whose primary fingerprint matches pin.
// The comparison ignores case and whitespace.
func verifyRepositoryKey(data []byte, pin string) (*openpgp.Entity, error) {
	keys, err := repositoryKeys(data)
	if err != nil {
		return nil, err
	}
	want := normalizeFingerprint(pin)
	if want == "" {
		return nil, errors.New("repository key has no pinned fingerprint")
	}
	for _, key := range keys {
		fingerprint := strings.ToUpper(hex.EncodeToString(key.PrimaryKey.Fingerprint))
		if fingerprint == want {
			return key, nil
		}
	}
	return nil, fmt.Errorf(
		"repository key fingerprint mismatch: want %s",
		pin,
	)
}

func repositoryKeys(data []byte) (openpgp.EntityList, error) {
	armored, armorErr := openpgp.ReadArmoredKeyRing(bytes.NewReader(data))
	if armorErr == nil {
		return armored, nil
	}
	ring, binaryErr := openpgp.ReadKeyRing(bytes.NewReader(data))
	if binaryErr != nil {
		return nil, fmt.Errorf(
			"parse OpenPGP key: %w",
			errors.Join(armorErr, binaryErr),
		)
	}
	return ring, nil
}

func normalizeFingerprint(fingerprint string) string {
	return strings.ToUpper(strings.Join(strings.Fields(fingerprint), ""))
}

func serializeRepositoryKey(
	key *openpgp.Entity,
	armored bool,
) ([]byte, error) {
	var buffer bytes.Buffer
	if armored {
		writer, err := armor.Encode(&buffer, "PGP PUBLIC KEY BLOCK", nil)
		if err != nil {
			return nil, fmt.Errorf("armor repository key: %w", err)
		}
		if err := key.Serialize(writer); err != nil {
			return nil, fmt.Errorf("serialize repository key: %w", err)
		}
		if err := writer.Close(); err != nil {
			return nil, fmt.Errorf("armor repository key: %w", err)
		}
		return buffer.Bytes(), nil
	}
	if err := key.Serialize(&buffer); err != nil {
		return nil, fmt.Errorf("serialize repository key: %w", err)
	}
	return buffer.Bytes(), nil
}
