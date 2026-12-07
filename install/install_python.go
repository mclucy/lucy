package install

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PythonHost locates MCDReforged and runs its environment probes.
type PythonHost struct {
	LookPath func(name string) (string, error)
	Output   func(ctx context.Context, root, name string, args []string, output io.Writer) ([]byte, error)
}

func NewPythonHost() *PythonHost {
	return &PythonHost{
		LookPath: exec.LookPath,
		Output: func(
			ctx context.Context,
			root, name string,
			args []string,
			output io.Writer,
		) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Dir = root
			cmd.WaitDelay = time.Second
			if output != nil {
				markSection(output, cmd.String())
				cmd.Stderr = output
			}
			raw, err := cmd.Output()
			if output != nil && len(raw) > 0 {
				_, _ = output.Write(raw)
			}
			return raw, err
		},
	}
}

func (h *PythonHost) probe(ctx context.Context, root, name string, args []string, output io.Writer) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := h.Output(ctx, root, name, args, output)
	if canceled := ctx.Err(); canceled != nil {
		return nil, canceled
	}
	return raw, err
}

type pythonCommand struct {
	path string
	args []string
}

func (h *PythonHost) launcherPython(root, launcher string) (pythonCommand, error) {
	path := launcher
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	line, err := pythonShebang(path)
	if err != nil {
		return pythonCommand{}, err
	}
	executable, rest := splitInterpreter(line)
	var args []string
	if filepath.Base(executable) == "env" {
		if tail, split := strings.CutPrefix(rest, "-S "); split {
			executable, rest = splitInterpreter(tail)
			args = strings.Fields(rest)
		} else {
			executable, rest = rest, ""
		}
	}
	if executable == "" || strings.HasPrefix(executable, "-") {
		return pythonCommand{}, fmt.Errorf("invalid Python interpreter in shebang %q", line)
	}
	if rest != "" && len(args) == 0 {
		args = []string{rest}
	}
	interpreter := executable
	if !filepath.IsAbs(interpreter) {
		interpreter, err = h.LookPath(executable)
		if err != nil {
			return pythonCommand{}, fmt.Errorf("find Python interpreter %q: %w", executable, err)
		}
	}
	if !isPythonCommand(interpreter) {
		return pythonCommand{}, fmt.Errorf(
			"launcher %s starts %s (shebang %q), which is not a Python interpreter",
			path,
			interpreter,
			line,
		)
	}
	return pythonCommand{path: interpreter, args: args}, nil
}

// isPythonCommand reports whether path names a Python executable. A shim such
// as pyenv's mcdreforged starts a shell instead of Python.
func isPythonCommand(path string) bool {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(path)), ".exe")
	return strings.HasPrefix(name, "python")
}

func splitInterpreter(line string) (executable, rest string) {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, `"`) || strings.HasPrefix(line, "'") {
		if executable, rest, ok := strings.Cut(line[1:], line[:1]); ok {
			return executable, strings.TrimSpace(rest)
		}
	}
	executable, rest, _ = strings.Cut(strings.ReplaceAll(line, "\t", " "), " ")
	return executable, strings.TrimSpace(rest)
}

func pythonShebang(path string) (line string, resultErr error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	reader := bufio.NewReader(file)
	magic, err := reader.Peek(2)
	if err != nil {
		return "", err
	}
	switch string(magic) {
	case "#!":
		header, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		line := strings.TrimSpace(header[2:])
		// pip uses a shell trampoline when the interpreter path is too long
		// for a direct shebang or has spaces.
		if line == "/bin/sh" {
			command, err := reader.ReadString('\n')
			if err != nil {
				return "", err
			}
			if cmd, ok := strings.CutPrefix(strings.TrimSpace(command), "'''exec' "); ok {
				if interpreter, ok := strings.CutSuffix(cmd, ` "$0" "$@"`); ok {
					return interpreter, nil
				}
			}
		} else {
			return line, nil
		}
	case "MZ":
		// pip's Windows launcher appends the shebang before its zip payload.
		data, err := io.ReadAll(reader)
		if err != nil {
			return "", err
		}
		header, _, foundZip := bytes.Cut(data, []byte("PK\x03\x04"))
		_, shebang, foundShebang := bytes.CutLast(header, []byte("#!"))
		if foundZip && foundShebang && bytes.HasSuffix(shebang, []byte{'\n'}) {
			return strings.TrimSpace(string(shebang)), nil
		}
	}
	return "", errors.New("launcher has no recognized Python shebang")
}

// markSection records the command line in an output that keeps command
// boundaries, so a retained log can attribute the output that follows.
func markSection(output io.Writer, label string) {
	if marker, ok := output.(interface{ Section(label string) }); ok {
		marker.Section(label)
	}
}
