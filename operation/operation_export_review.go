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

func (p *ExportPlan) reviewFile(root *os.Root, entry *exportEntry, serverDir string) error {
	name := entry.path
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
		data, err := entry.readSettings(root)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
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

func (e *exportEntry) readSettings(root *os.Root) ([]byte, error) {
	if e.source == "" {
		return e.data, nil
	}
	file, err := openExportEntry(root, *e)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, e.size())
	_, readErr := io.ReadFull(file, buf)
	checkErr := e.checkFile(file.Stat())
	if err := cmp.Or(readErr, checkErr, file.Close()); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(buf)
	hash := hex.EncodeToString(sum[:])
	if e.hash != "" && hash != e.hash {
		return nil, fmt.Errorf("%q changed since selection", e.path)
	}
	e.hash = hash
	return buf, nil
}
