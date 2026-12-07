package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/workspaceguard"
	"github.com/mclucy/lucy/internal/workspacewrite"
)

func (s *Service) lock(scope Scope) (*fsutil.FileLock, error) {
	switch scope {
	case WorkspaceScope:
		if err := workspacewrite.SafePath(s.root, WorkspaceFilename); err != nil {
			return nil, err
		}
		writer, err := workspacewrite.Lock(s.root, s.logger)
		if err != nil {
			return nil, err
		}
		if err := workspaceguard.RecoverInstall(s.root, s.logger); err != nil {
			return nil, errors.Join(err, writer.Close())
		}
		return writer, nil
	case GlobalScope:
		if s.global.pathErr != nil {
			return nil, s.global.pathErr
		}
		directory := filepath.Dir(s.global.path)
		if err := fsutil.MkdirAllPrivate(directory); err != nil {
			return nil, err
		}
		return fsutil.TryLockFile(filepath.Join(directory, "writer.lock"))
	}
	return nil, fmt.Errorf("unknown config scope")
}

// scopeWriter holds the lock and the confined root of one write. A workspace
// write runs through the root handle so a replaced parent cannot redirect it;
// the global configuration lives in a directory only this user can change, so
// it writes through its path.
type scopeWriter struct {
	lock *fsutil.FileLock
	root *os.Root
	file document.Service[Values]
}

func (s *Service) writer(scope Scope) (*scopeWriter, error) {
	lock, err := s.lock(scope)
	if err != nil {
		return nil, err
	}
	file, err := s.file(scope)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	w := &scopeWriter{lock: lock, file: file}
	if scope == WorkspaceScope {
		w.root, err = os.OpenRoot(s.root)
		if err != nil {
			return nil, errors.Join(err, lock.Close())
		}
	}
	return w, nil
}

func (w *scopeWriter) close(err error) error {
	if w.root != nil {
		err = errors.Join(err, w.root.Close())
	}
	return errors.Join(err, w.lock.Close())
}

// exists reports whether the configuration file is present. A workspace check
// runs through its root handle, so a replaced parent cannot answer for a
// foreign file.
func (w *scopeWriter) exists() (bool, error) {
	var err error
	if w.root == nil {
		_, err = os.Lstat(w.file.Path())
	} else {
		_, err = w.root.Lstat(WorkspaceFilename)
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	}
	return false, err
}

func (w *scopeWriter) read() (*Values, error) {
	if w.root == nil {
		return w.file.Read()
	}
	return w.file.ReadRoot(w.root, WorkspaceFilename)
}

func (w *scopeWriter) merge(values *Values) error {
	if w.root == nil {
		return w.file.Write(values)
	}
	return w.file.WriteRoot(w.root, WorkspaceFilename, values)
}

func (w *scopeWriter) create(values *Values) error {
	if w.root == nil {
		return w.file.Create(values)
	}
	return w.file.CreateRoot(w.root, WorkspaceFilename, values)
}

func (w *scopeWriter) replace(values *Values) error {
	if w.root == nil {
		return w.file.Replace(values)
	}
	return w.file.ReplaceRoot(w.root, WorkspaceFilename, values)
}

// CreateWorkspace publishes a fresh workspace configuration when the file is
// absent and reports whether it wrote one. The write stays confined to the
// workspace root.
func CreateWorkspace(root string) (created bool, resultErr error) {
	files, err := os.OpenRoot(root)
	if err != nil {
		return false, err
	}
	defer func() { resultErr = errors.Join(resultErr, files.Close()) }()
	file := configFile(filepath.Join(root, filepath.FromSlash(WorkspaceFilename)))
	err = file.CreateRoot(files, WorkspaceFilename, &Values{})
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

type CreateOptions struct {
	Force bool
}

func (s *Service) Create(scope Scope, options CreateOptions) (result *WriteResult, resultErr error) {
	w, err := s.writer(scope)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = w.close(resultErr) }()
	present, err := w.exists()
	if err != nil {
		return nil, err
	}
	if present && !options.Force {
		return nil, fmt.Errorf(
			"config %s already exists; use --force to replace it with a fresh config",
			w.file.Path(),
		)
	}
	values := &Values{}
	if options.Force {
		err = w.replace(values)
	} else {
		err = w.create(values)
	}
	if err != nil {
		return nil, err
	}
	s.remember(scope, values)
	return &WriteResult{Path: w.file.Path(), Created: !present}, nil
}

func validateProxyURL(text string) error {
	if text == "" {
		return nil
	}
	parsed, err := url.Parse(text)
	if err != nil ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" ||
		parsed.RawQuery != "" ||
		parsed.Fragment != "" {
		return fmt.Errorf("config github.proxy must be an absolute HTTP(S) URL without a query or fragment")
	}
	return nil
}

func (s *Service) Set(key, text string, scope Scope) (result *WriteResult, resultErr error) {
	item, ok := settingFor(key)
	if !ok {
		return nil, fmt.Errorf("unknown config key %q", key)
	}
	if strings.ContainsRune(text, '\x00') {
		return nil, fmt.Errorf("config %s cannot contain a null character", key)
	}
	if item.validate != nil {
		if err := item.validate(text); err != nil {
			return nil, err
		}
	}
	w, err := s.writer(scope)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = w.close(resultErr) }()
	values, err := w.read()
	created := errors.Is(err, os.ErrNotExist)
	if created {
		values = &Values{}
	} else if err != nil {
		return nil, fmt.Errorf("read config %s: %w", w.file.Path(), err)
	}
	item.set(values, text)
	if created {
		err = w.create(values)
	} else {
		err = w.merge(values)
	}
	if err != nil {
		return nil, err
	}
	s.remember(scope, values)
	return &WriteResult{Path: w.file.Path(), Created: created}, nil
}
