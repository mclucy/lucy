package artifact

import (
	"archive/zip"
	"bytes"

	"github.com/mclucy/lucy/internal/fsutil"
)

// readZipEntryBytes returns the contents of a named ZIP entry, or nil if missing.
func readZipEntryBytes(zipRdr *zip.Reader, name string) ([]byte, error) {
	data, _, err := fsutil.ReadZipEntry(
		zipRdr,
		name,
		fsutil.MaxZipEntryBytes,
	)
	return data, err
}

// nestedArchives visits each nested archive named by paths in order. An absent
// entry yields a nil archive, and an unreadable entry yields its error.
func nestedArchives(
	zipRdr *zip.Reader,
	paths []string,
	maxBytes int64,
	visit func(path string, nested *zip.Reader, err error) error,
) error {
	for _, path := range paths {
		raw, found, err := fsutil.ReadZipEntry(zipRdr, path, maxBytes)
		if err != nil || !found {
			if err := visit(path, nil, err); err != nil {
				return err
			}
			continue
		}
		nested, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err := visit(path, nested, err); err != nil {
			return err
		}
	}
	return nil
}
