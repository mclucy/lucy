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
	default:
		return nil, fmt.Errorf("unknown config scope")
	}
}

// workspaceRoot opens the workspace directory that confines configuration IO.
// Global configuration has no such root because only this user can change its
// private directory.
func (s *Service) workspaceRoot(scope Scope) (*os.Root, error) {
	if scope != WorkspaceScope {
		return nil, nil
	}
	return os.OpenRoot(s.root)
}

// absent reports whether the configuration file is free. A workspace check runs
// through its root handle, so a replaced parent cannot answer for a foreign
// file.
func absent(file document.Service[Values], root *os.Root) (bool, error) {
	var err error
	if root == nil {
		_, err = os.Lstat(file.Path())
	} else {
		_, err = root.Lstat(WorkspaceFilename)
	}
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, os.ErrNotExist):
		return true, nil
	default:
		return false, err
	}
}

// readValues reads through root when the scope has one, so a replaced parent
// cannot feed a write with a foreign document.
func readValues(file document.Service[Values], root *os.Root) (*Values, error) {
	if root == nil {
		return file.Read()
	}
	return file.ReadRoot(root, WorkspaceFilename)
}

// mergeFile keeps the document the file already holds while writing values.
func mergeFile(file document.Service[Values], root *os.Root, values *Values) error {
	if root == nil {
		return file.Write(values)
	}
	return file.WriteRoot(root, WorkspaceFilename, values)
}

// createFile publishes values only while the file is absent.
func createFile(file document.Service[Values], root *os.Root, values *Values) error {
	if root == nil {
		return file.Create(values)
	}
	return file.CreateRoot(root, WorkspaceFilename, values)
}

// replaceFile publishes values without merging the previous document.
func replaceFile(file document.Service[Values], root *os.Root, values *Values) error {
	if root == nil {
		return file.WithoutMerge().Write(values)
	}
	return file.WithoutMerge().WriteRoot(root, WorkspaceFilename, values)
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
	err = createFile(file, files, &Values{})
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
	writer, err := s.lock(scope)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, writer.Close()) }()
	file, err := s.file(scope)
	if err != nil {
		return nil, err
	}
	root, err := s.workspaceRoot(scope)
	if err != nil {
		return nil, err
	}
	if root != nil {
		defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	}
	created, err := absent(file, root)
	if err != nil {
		return nil, err
	}
	if !created && !options.Force {
		return nil, fmt.Errorf(
			"config %s already exists; use --force to replace it with a fresh config",
			file.Path(),
		)
	}
	values := &Values{}
	if options.Force {
		err = replaceFile(file, root, values)
	} else {
		err = createFile(file, root, values)
	}
	if err != nil {
		return nil, err
	}
	s.remember(scope, values)
	return &WriteResult{Path: file.Path(), Created: created}, nil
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
	writer, err := s.lock(scope)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, writer.Close()) }()
	file, err := s.file(scope)
	if err != nil {
		return nil, err
	}
	root, err := s.workspaceRoot(scope)
	if err != nil {
		return nil, err
	}
	if root != nil {
		defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	}
	values, err := readValues(file, root)
	created := errors.Is(err, os.ErrNotExist)
	if created {
		values = &Values{}
	} else if err != nil {
		return nil, fmt.Errorf("read config %s: %w", file.Path(), err)
	}
	item.set(values, text)
	if created {
		err = createFile(file, root, values)
	} else {
		err = mergeFile(file, root, values)
	}
	if err != nil {
		return nil, err
	}
	s.remember(scope, values)
	return &WriteResult{Path: file.Path(), Created: created}, nil
}
