package compile

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var githubReference = regexp.MustCompile(`^[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+$`)

func parseRemote(source string) (string, error) {
	if githubReference.MatchString(source) {
		owner, repository, _ := strings.Cut(source, "/")
		if repository == "." || repository == ".." {
			return "", fmt.Errorf("invalid repository reference %q", source)
		}
		return "https://github.com/" + owner + "/" + strings.TrimSuffix(repository, ".git") + ".git", nil
	}
	remote, err := url.Parse(source)
	if err != nil {
		return "", fmt.Errorf("parse repository url: %w", err)
	}
	if remote.RawQuery != "" || remote.Fragment != "" || remote.Opaque != "" {
		return "", fmt.Errorf("repository url must not contain a query, fragment, or opaque transport")
	}
	switch remote.Scheme {
	case "https", "http", "ssh", "git":
		if remote.Host == "" || strings.Trim(remote.Path, "/") == "" {
			return "", fmt.Errorf("repository url must identify a host and repository path")
		}
	case "file":
		if remote.Host != "" && remote.Host != "localhost" {
			return "", fmt.Errorf("file repository url must refer to the local host")
		}
		if !isAbsoluteFilePath(remote.Path) {
			return "", fmt.Errorf("file repository url must have an absolute path")
		}
	default:
		return "", fmt.Errorf("source must be a Git repository url or GitHub owner/repo reference")
	}
	return remote.String(), nil
}

// isAbsoluteFilePath reports whether a file URL path is absolute. Windows paths
// carry their drive letter after a leading slash inside the URL, and no native
// absolute-path check accepts that spelling on Windows, so recognize it directly.
// The URL is handed to git unchanged either way, only its validity is judged here.
func isAbsoluteFilePath(path string) bool {
	if len(path) >= 3 && path[0] == '/' && isDriveLetter(path[1]) && path[2] == ':' {
		return true
	}
	return filepath.IsAbs(path)
}

func isDriveLetter(c byte) bool {
	return ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z')
}

// checkout names the Git ref compile checks out before building.
//
//sumtype:decl
type checkout interface {
	isCheckout()
	// names reports the requested branch and tag for the debug log; at most one
	// is set.
	names() (string, string)
	// suffix describes the requested ref for the clone narration lines, so the
	// user can see which branch or tag the checkout landed on.
	suffix() string
}

// head checks out the remote's default branch with its submodules.
type head struct{}

// branch checks out a branch from the origin remote.
type branch struct{ name string }

// tag checks out a tag.
type tag struct{ name string }

func (head) isCheckout() {}

func (head) names() (string, string) { return "", "" }

func (head) suffix() string { return "" }

func (branch) isCheckout() {}

func (b branch) names() (string, string) { return b.name, "" }

func (b branch) suffix() string { return " (branch " + b.name + ")" }

func (tag) isCheckout() {}

func (t tag) names() (string, string) { return "", t.name }

func (t tag) suffix() string { return " (tag " + t.name + ")" }

// parseCheckout reads the mutually exclusive --branch and --tag flags. A ref
// name that starts with '-' would be read by git as an option.
func parseCheckout(branchName, tagName string) (checkout, error) {
	branchName = strings.TrimSpace(branchName)
	tagName = strings.TrimSpace(tagName)
	switch {
	case branchName != "" && tagName != "":
		return nil, errors.New("--branch and --tag are mutually exclusive")
	case strings.HasPrefix(branchName, "-") || strings.HasPrefix(tagName, "-"):
		return nil, errors.New("branch and tag names must not start with '-'")
	case branchName != "":
		return branch{name: branchName}, nil
	case tagName != "":
		return tag{name: tagName}, nil
	default:
		return head{}, nil
	}
}

// clone fetches remote into dir and checks out wanted. Its raw output goes to
// output rather than straight to the terminal, so a large checkout stays quiet
// and a rejected remote is reported with git's own reason.
func clone(ctx context.Context, remote, dir string, wanted checkout, output *processLog) error {
	git, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("find git: %w", err)
	}
	env := cloneEnvironment()
	// run labels one git invocation; a failure quotes the label along with the
	// tail of git's own output.
	run := func(label string, args []string) error {
		cmd := exec.CommandContext(ctx, git, args...)
		cmd.Env = env
		cmd.Stdout = output
		cmd.Stderr = output
		cmd.WaitDelay = 5 * time.Second
		configureProcess(cmd)
		err := cmd.Run()
		output.flush()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return reportFailure(output, fmt.Errorf("%s: %w", label, err))
		}
		return nil
	}

	// git resolves --branch under refs/heads before refs/tags, so a tag named
	// like a branch would clone the branch. When a ref is requested, clone
	// without a checkout, resolve the exact namespace, and only then check
	// out that commit and initialize the submodules.
	args := []string{"-c", "protocol.ext.allow=never", "clone"}
	switch wanted.(type) {
	case head:
		args = append(args, "--recurse-submodules")
	case branch, tag:
		args = append(args, "--no-checkout")
	}
	args = append(args, "--", remote, dir)
	if err := run("clone repository", args); err != nil {
		return err
	}
	// A clone keeps the fetched branches under the origin remote and copies the
	// tags verbatim, so branches resolve through refs/remotes/origin and tags
	// through refs/tags.
	var kind, name, ref string
	switch wanted := wanted.(type) {
	case head:
		return nil
	case branch:
		kind, name = "branch", wanted.name
		ref = "refs/remotes/origin/" + name
	case tag:
		kind, name = "tag", wanted.name
		ref = "refs/tags/" + name
	}
	if err := run(fmt.Sprintf("remote has no %s %q", kind, name),
		[]string{"-c", "protocol.ext.allow=never", "-C", dir, "show-ref", "--verify", "--quiet", ref},
	); err != nil {
		return err
	}
	if err := run(fmt.Sprintf("checkout %s %s", kind, name),
		[]string{"-c", "protocol.ext.allow=never", "-C", dir, "checkout", "--detach", ref},
	); err != nil {
		return err
	}
	return run("initialize submodules",
		[]string{"-c", "protocol.ext.allow=never", "-C", dir, "submodule", "update", "--init", "--recursive"},
	)
}

// cloneEnvironment makes every git invocation of the clone non-interactive. The
// commands run in their own process group, so a prompt waiting on the terminal
// is stopped by the kernel (SIGTTIN) with no way to answer it and the command
// hangs until Ctrl+C; prompts instead fail fast. HTTPS credentials honor
// GIT_TERMINAL_PROMPT, host-key and passphrase prompts honor batch-mode ssh,
// and a user who configured their own GIT_SSH_COMMAND or GIT_SSH keeps it.
func cloneEnvironment() []string {
	env := replaceEnvironment(os.Environ(), "GIT_TERMINAL_PROMPT", "0")
	if _, configured := os.LookupEnv("GIT_SSH_COMMAND"); !configured {
		if _, configured := os.LookupEnv("GIT_SSH"); !configured {
			env = append(env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
		}
	}
	return env
}
