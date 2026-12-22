package script

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/mclucy/lucy/bootstrap"
	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/javaruntime"
	"github.com/mclucy/lucy/workspace"
)

func defaultPlan(root string, locked *document.Lock, java javaruntime.Runtime) (*Plan, error) {
	server := &locked.Server
	launch := bootstrap.LaunchFor(*server)
	if launch.File == "" {
		return nil, fmt.Errorf("no launch command for %s %s; run `lucy install`", server.Product, server.CoreVersion)
	}
	dir, err := launchDirectory(root, locked.Server.Directory)
	if err != nil {
		return nil, fmt.Errorf("locate installed server: %w; run `lucy install`", err)
	}
	launch, warnings := installedLaunch(dir, server, launch)
	var plan *Plan
	if locked.MCDR != nil {
		plan, err = mcdrPlan(root, locked.MCDR.Directory, dir)
	} else if err = launchFile(dir, launch.File); err == nil {
		args := launch.JavaArgs()
		if args[0][0] == '@' {
			err = launchFile(dir, args[0][1:])
		}
		plan = &Plan{Executable: java.Executable, Args: args, Directory: dir}
	}
	if err != nil {
		return nil, fmt.Errorf("locate %s launcher: %w; run `lucy install`", server.Product, err)
	}
	plan.Warnings = warnings
	return plan, nil
}

func launchDirectory(root, relative string) (string, error) {
	relative = filepath.FromSlash(relative)
	if err := workspacewrite.SafePath(root, relative); err != nil {
		return "", err
	}
	dir := filepath.Join(root, relative)
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return dir, nil
}

func launchFile(dir, name string) error {
	if err := workspacewrite.SafePath(dir, name); err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	return nil
}

func mcdrPlan(root, relative, serverDir string) (*Plan, error) {
	dir, err := launchDirectory(root, relative)
	if err != nil {
		return nil, fmt.Errorf("locate MCDReforged wrapper: %w", err)
	}
	if err := launchFile(dir, "config.yml"); err != nil {
		return nil, fmt.Errorf("locate MCDReforged configuration: %w", err)
	}
	if filepath.Clean(workspace.ServerDirectory(dir)) != serverDir {
		return nil, fmt.Errorf("MCDReforged working_directory in %s does not match the locked server directory %s",
			filepath.Join(dir, "config.yml"), serverDir)
	}
	executable, err := exec.LookPath("mcdreforged")
	if err != nil {
		return nil, fmt.Errorf("locate MCDReforged on PATH: %w", err)
	}
	return &Plan{Executable: executable, Args: []string{}, Directory: dir}, nil
}
