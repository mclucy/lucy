package install

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/version"
)

// MCDRNotFoundError reports the pinned MCDReforged version missing from PATH.
type MCDRNotFoundError struct {
	PinnedVersion version.Version
}

func (e *MCDRNotFoundError) Error() string {
	pinned := mcdrShellWord("mcdreforged==" + string(e.PinnedVersion))
	return fmt.Sprintf(
		"the lock requires MCDReforged %s, but mcdreforged was not found on PATH; "+
			"run `pipx install %s` or `pip install --user %s`, "+
			"put the directory that contains mcdreforged on PATH, and rerun `lucy install`",
		e.PinnedVersion, pinned, pinned,
	)
}

// MCDRVersionMismatchError reports a PATH executable that disagrees with the lock.
type MCDRVersionMismatchError struct {
	Path          string
	FoundVersion  version.Version
	PinnedVersion version.Version
}

func (e *MCDRVersionMismatchError) Error() string {
	pinned := mcdrShellWord("mcdreforged==" + string(e.PinnedVersion))
	return fmt.Sprintf(
		"mcdreforged at %s is version %s, but the lock pins %s; run "+
			"`pipx install --force %s` and rerun `lucy install`, "+
			"or set `mcdr.version` to %s in `lucy.yaml` and run `lucy install` to update the lock",
		e.Path, e.FoundVersion, e.PinnedVersion, pinned, e.FoundVersion,
	)
}

// MCDRPythonPackagesError reports plugin requirements absent from MCDR's Python.
type MCDRPythonPackagesError struct {
	Interpreter string
	// Args carries the interpreter arguments the probe used, so the repair
	// command checks the same environment.
	Args []string
	// Packages lists requirements that are missing or unsatisfied.
	Packages []string
	// Invalid lists requirements the probe could not parse. They have no
	// install command because an option-shaped value must not reach pip.
	Invalid []string
}

func (e *MCDRPythonPackagesError) Error() string {
	var message strings.Builder
	if len(e.Invalid) > 0 {
		fmt.Fprintf(
			&message,
			"MCDReforged's Python at %s cannot verify requirements declared by "+
				"locked plugins: %s; fix the plugin's requirements and rerun `lucy install`",
			e.Interpreter,
			strings.Join(e.Invalid, ", "),
		)
	}
	if len(e.Packages) > 0 {
		if message.Len() > 0 {
			message.WriteString("; ")
		}
		fmt.Fprintf(
			&message,
			"MCDReforged's Python at %s is missing packages required by locked "+
				"plugins: %s; run `%s` and rerun `lucy install`; if pip is "+
				"unavailable, run `%s`",
			e.Interpreter,
			strings.Join(e.Packages, ", "),
			e.pipCommand(),
			e.uvCommand(),
		)
	}
	return message.String()
}

func (e *MCDRPythonPackagesError) pipCommand() string {
	var command strings.Builder
	if runtime.GOOS == "windows" {
		command.WriteString("& ")
	}
	command.WriteString(mcdrShellWord(e.Interpreter))
	for _, arg := range e.Args {
		command.WriteByte(' ')
		command.WriteString(mcdrShellWord(arg))
	}
	// The separator keeps an unexpected requirement from becoming an option.
	command.WriteString(" -m pip install --")
	for _, pkg := range e.Packages {
		command.WriteByte(' ')
		command.WriteString(mcdrShellWord(pkg))
	}
	return command.String()
}

func (e *MCDRPythonPackagesError) uvCommand() string {
	command := "uv pip install --python " + mcdrShellWord(e.Interpreter)
	for _, pkg := range e.Packages {
		command += " " + mcdrShellWord(pkg)
	}
	return command
}

func mcdrShellWord(value string) string {
	safePunctuation := "/_-.:"
	if runtime.GOOS == "windows" {
		safePunctuation += "\\"
	}
	if value != "" && !strings.ContainsFunc(value, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' ||
			r >= '0' && r <= '9' || strings.ContainsRune(safePunctuation, r))
	}) {
		return value
	}
	if runtime.GOOS == "windows" {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

// MCDRProbeError reports an executable or interpreter that could not be checked.
type MCDRProbeError struct {
	Path          string
	PinnedVersion version.Version
	Err           error
}

func (e *MCDRProbeError) Error() string {
	pinned := mcdrShellWord("mcdreforged==" + string(e.PinnedVersion))
	return fmt.Sprintf(
		"cannot check MCDReforged at %s: %v; reinstall it with "+
			"`pipx install --force %s` and rerun `lucy install`",
		e.Path, e.Err, pinned,
	)
}

func (e *MCDRProbeError) Unwrap() error { return e.Err }

func checkMCDR(ctx context.Context, root string, d *document.Lock, python *PythonHost, output io.Writer) error {
	if d.MCDR == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	pinned := d.MCDR.Version
	path, err := python.LookPath("mcdreforged")
	if canceled := ctx.Err(); canceled != nil {
		return canceled
	}
	probeError := func(err error) error {
		if canceled := ctx.Err(); canceled != nil {
			return canceled
		}
		return &MCDRProbeError{Path: path, PinnedVersion: pinned, Err: err}
	}
	if errors.Is(err, exec.ErrDot) {
		return probeError(err)
	}
	if err != nil {
		return &MCDRNotFoundError{PinnedVersion: pinned}
	}
	out, err := python.probe(ctx, root, path, []string{"--version"}, output)
	if err != nil {
		return probeError(fmt.Errorf("run mcdreforged --version: %w", err))
	}
	value := strings.TrimSpace(string(out))
	if name, tail, ok := strings.Cut(value, " "); ok && strings.EqualFold(name, "mcdreforged") {
		value = strings.TrimSpace(tail)
	}
	found := version.Version(value)
	foundVersion, err := version.ParseVersion(found, version.DialectMCDR)
	if err != nil {
		return probeError(fmt.Errorf("interpret mcdreforged --version output: %w", err))
	}
	pinnedVersion, err := version.ParseVersion(pinned, version.DialectMCDR)
	if err != nil {
		return fmt.Errorf(
			"the lock pins an unusable MCDReforged version %q: %w",
			pinned,
			err,
		)
	}
	// The same release can be spelled differently in the lock and by the
	// executable, so compare identities instead of strings.
	if order, comparable := version.Compare(foundVersion, pinnedVersion); !comparable ||
		order != 0 {
		return &MCDRVersionMismatchError{
			Path:          path,
			FoundVersion:  found,
			PinnedVersion: pinned,
		}
	}
	requirements := mcdrPythonRequirements(d)
	if len(requirements) == 0 {
		return nil
	}
	interpreter, err := python.launcherPython(root, path)
	if err != nil {
		return probeError(fmt.Errorf("read MCDReforged's Python interpreter: %w", err))
	}
	args := make([]string, 0, len(interpreter.args)+2+len(requirements))
	args = append(args, interpreter.args...)
	args = append(args, "-c", mcdrPythonPackageProbe)
	args = append(args, requirements...)
	out, err = python.probe(ctx, root, interpreter.path, args, output)
	if err != nil {
		return probeError(fmt.Errorf("check plugin packages with Python at %s: %w", interpreter.path, err))
	}
	var probe struct {
		Missing []string `json:"missing"`
		Invalid []string `json:"invalid"`
	}
	if err := json.Unmarshal(out, &probe); err != nil {
		return probeError(fmt.Errorf("read plugin package results from Python at %s: %w", interpreter.path, err))
	}
	if len(probe.Missing) > 0 || len(probe.Invalid) > 0 {
		return &MCDRPythonPackagesError{
			Interpreter: interpreter.path,
			Args:        interpreter.args,
			Packages:    probe.Missing,
			Invalid:     probe.Invalid,
		}
	}
	return nil
}

const mcdrPythonPackageProbe = `
import sys

# A console script does not add the workspace to the import path.
if sys.path and sys.path[0] == "":
    sys.path.pop(0)

import json
import re
import urllib.parse
from importlib.metadata import PackageNotFoundError, distribution

try:
    from packaging.requirements import Requirement
    from packaging.version import Version
except ModuleNotFoundError:
    try:
        from pip._vendor.packaging.requirements import Requirement
        from pip._vendor.packaging.version import Version
    except ModuleNotFoundError:
        Requirement = None


def installed(name):
    try:
        return distribution(name)
    except PackageNotFoundError:
        return None


def version_ok(dist, requirement):
    if not requirement.specifier:
        return True
    try:
        return requirement.specifier.contains(Version(dist.version))
    except Exception:
        return False


def fragment_values(fragment):
    # pip copies the fragment text literally, so a "+" in a subdirectory name
    # stays a "+" and is not form-decoded into a space.
    values = {}
    for item in fragment.split("&"):
        name, separator, value = item.partition("=")
        if separator and name not in values:
            values[name] = value
    return values


def requirement_origin(requirement):
    parsed = urllib.parse.urlsplit(requirement.url)
    fragment = fragment_values(parsed.fragment)
    path = parsed.path
    vcs = "+" in parsed.scheme
    revision = None
    scheme = parsed.scheme
    if vcs:
        scheme = scheme.split("+", 1)[1]
        if "@" in path:
            path, revision = path.rsplit("@", 1)
    url = urllib.parse.urlunsplit((scheme, parsed.netloc, path, parsed.query, ""))
    return url, vcs, revision, fragment


def recorded_hashes(archive):
    hashes = dict(archive.get("hashes") or {})
    legacy = archive.get("hash")
    if isinstance(legacy, str):
        algorithm, separator, value = legacy.partition("=")
        if separator:
            hashes.setdefault(algorithm, value)
    return hashes


def origin_matches(dist, requirement):
    if not requirement.url:
        return True
    try:
        raw = dist.read_text("direct_url.json")
        if raw is None:
            return False
        recorded = json.loads(raw)
        url, vcs, revision, fragment = requirement_origin(requirement)
    except Exception:
        return False
    if recorded.get("url") != url:
        return False
    if recorded.get("subdirectory") != fragment.get("subdirectory"):
        return False
    if vcs:
        info = recorded.get("vcs_info") or {}
        requested = revision or info.get("requested_revision")
        return requested is None or requested in (
            info.get("commit_id"),
            info.get("requested_revision"),
        )
    hashes = recorded_hashes(recorded.get("archive_info") or {})
    for algorithm in ("md5", "sha1", "sha224", "sha256", "sha384", "sha512"):
        if algorithm in fragment and hashes.get(algorithm) != fragment[algorithm]:
            return False
    return True


def available(requirement):
    dist = installed(requirement.name)
    return dist is not None and version_ok(dist, requirement) and origin_matches(dist, requirement)


def extras_match(dist, requirement):
    if not requirement.extras:
        return True
    for raw in dist.requires or ():
        try:
            dependency = Requirement(raw)
        except Exception:
            return False
        if dependency.marker is None:
            continue
        selected = any(
            dependency.marker.evaluate({"extra": extra})
            for extra in requirement.extras
        )
        if selected and not available(dependency):
            return False
    return True


def classify(spec):
    if Requirement is None:
        match = re.match(r"[a-zA-Z0-9][a-zA-Z0-9._-]*", spec)
        if match is None:
            return "invalid"
        return "satisfied" if installed(match.group()) is not None else "missing"
    try:
        requirement = Requirement(spec)
    except Exception:
        # An unparsable requirement cannot prove that the package is installed.
        return "invalid"
    if requirement.marker is not None and not requirement.marker.evaluate():
        return "satisfied"
    dist = installed(requirement.name)
    if dist is None or not version_ok(dist, requirement):
        return "missing"
    if not origin_matches(dist, requirement) or not extras_match(dist, requirement):
        return "missing"
    return "satisfied"


result = {"missing": [], "invalid": []}
for spec in sys.argv[1:]:
    spec = spec.partition(" #")[0].rstrip()
    if not spec:
        continue
    state = classify(spec)
    if state != "satisfied":
        result[state].append(spec)
print(json.dumps(result))
`
