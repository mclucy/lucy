package operation

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mclucy/lucy/internal/javaproperties"
)

type ExportWarning struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

func (p *ExportPlan) reviewFile(root *os.Root, entry *exportEntry, serverDir, name string) error {
	rel := name
	if serverDir != "." {
		var ok bool
		rel, ok = strings.CutPrefix(name, serverDir+"/")
		if !ok {
			return nil
		}
	}
	var reason string
	switch rel {
	case "server.properties":
		// Inspect the selected revision or replacement, not the working copy.
		if entry.size() > projectMaxMetadataBytes {
			return nil
		}
		data := entry.data
		if entry.source != "" {
			var err error
			data, err = readReviewedEntry(root, *entry, nil)
			if err != nil {
				return fmt.Errorf("read %s: %w", name, err)
			}
			if entry.hash == "" {
				entry.hash = reviewDigest(data)
			}
		}
		properties, err := javaproperties.Parse(string(data))
		if err != nil || (properties["rcon.password"] == "" && properties["management-server-secret"] == "") {
			return nil
		}
		reason = "contains an RCON password or management server secret"
	case "config/paper-global.yml":
		reason = "may contain a proxy forwarding secret"
	case "plugins/DiscordSRV/config.yml":
		reason = "may contain a Discord bot token"
	case "plugins/floodgate/key.pem":
		reason = "contains the Floodgate key"
	case "banned-ips.json":
		reason = "may contain player IP addresses"
	default:
		return nil
	}
	p.Sensitive = append(p.Sensitive, ExportWarning{Path: name, Reason: reason})
	return nil
}

func reviewDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Check small files before sending any of their bytes to a caller-owned stream.
func readReviewedEntry(root *os.Root, entry exportEntry, buf []byte) ([]byte, error) {
	file, err := openExportEntry(root, entry)
	if err != nil {
		return nil, err
	}
	size := entry.size()
	if int64(cap(buf)) < size {
		buf = make([]byte, size)
	}
	buf = buf[:size]
	_, readErr := io.ReadFull(file, buf)
	checkErr := entry.checkFile(file.Stat())
	if err := cmp.Or(readErr, checkErr, file.Close()); err != nil {
		return nil, err
	}
	if entry.hash != "" && reviewDigest(buf) != entry.hash {
		return nil, fmt.Errorf("%q changed since selection", entry.path)
	}
	return buf, nil
}
