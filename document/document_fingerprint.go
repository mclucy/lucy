package document

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
)

func fingerprint(value any) (string, error) {
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
