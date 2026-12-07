package cmd

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/mclucy/lucy/internal/cli"
	"github.com/spf13/cobra"
)

// executeRunner runs one invocation the way main does: execute first, then
// publish any buffered machine result.
func executeRunner(t *testing.T, args []string, logPath string) (string, string, *Runner) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	runner := NewRunner(
		append(slices.Clone(args), "--log-file", logPath),
		RunnerOptions{
			Directory: filepath.Dir(logPath),
			Stdin:     strings.NewReader(""),
			Stdout:    &stdout,
			Stderr:    &stderr,
		},
	)
	if err := runner.Execute(t.Context()); err != nil {
		t.Fatalf("Execute(%v): %v", args, err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("Close(%v): %v", args, err)
	}
	if err := runner.FlushOutput(); err != nil {
		t.Fatalf("FlushOutput(%v): %v", args, err)
	}
	return stdout.String(), stderr.String(), runner
}

// decodeOneDocument asserts that data holds exactly one JSON value.
func decodeOneDocument(t *testing.T, data string, target any) {
	t.Helper()
	if err := json.UnmarshalRead(strings.NewReader(data), target); err != nil {
		t.Fatalf("decode single JSON document %q: %v", data, err)
	}
}

func TestRunnerSchemaResult(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "lucy.log")

	stdout, stderr, runner := executeRunner(t, []string{"schema"}, logPath)
	if stderr != "" {
		t.Fatalf("stderr must stay clean, got %q", stderr)
	}
	if !runner.JSONSelected() {
		t.Fatal("schema must select machine output")
	}
	var listing any
	decodeOneDocument(t, stdout, &listing)
}

func TestRunnerFailureDocument(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "lucy.log")
	var stdout, stderr bytes.Buffer
	runner := NewRunner(
		[]string{"schema", "bogus", "--log-file", logPath},
		RunnerOptions{
			Directory: filepath.Dir(logPath),
			Stdin:     strings.NewReader(""),
			Stdout:    &stdout,
			Stderr:    &stderr,
		},
	)

	err := runner.Execute(t.Context())
	if closeErr := runner.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err == nil {
		t.Fatal("schema bogus must fail")
	}
	if !runner.JSONSelected() {
		t.Fatal("schema must select machine output for failures too")
	}
	runner.WriteError(err)

	if stdout.Len() != 0 {
		t.Fatalf("stdout must stay empty, got %q", stdout.String())
	}
	var document struct {
		Schema int    `json:"schema"`
		Kind   string `json:"kind"`
		Code   string `json:"code"`
	}
	decodeOneDocument(t, stderr.String(), &document)
	if document.Code != cli.CodeInvalidInvocation {
		t.Fatalf("code = %q, want %q", document.Code, cli.CodeInvalidInvocation)
	}
	if document.Kind != "usage" {
		t.Fatalf("kind = %q, want usage", document.Kind)
	}
}

func TestRunnerRendersRecoveredPanic(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	for _, tc := range []struct {
		name string
		flag string
	}{
		{name: "human", flag: "--json-compact=false"},
		{name: "machine", flag: "--json-compact"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			logPath := filepath.Join(directory, "lucy.log")
			var stdout, stderr bytes.Buffer
			runner := NewRunner([]string{"panic-test", "--no-style", "--log-file", logPath, tc.flag}, RunnerOptions{
				Directory: directory,
				Stdin:     strings.NewReader(""),
				Stdout:    &stdout,
				Stderr:    &stderr,
			})
			runner.root.AddCommand(&cobra.Command{
				Use: "panic-test",
				RunE: func(*cobra.Command, []string) error {
					panic("deliberate panic\nmore information")
				},
			})

			err := runner.Execute(t.Context())
			if closeErr := runner.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if err == nil {
				t.Fatal("Execute accepted the panicking command")
			}
			if stdout.Len() != 0 {
				t.Fatalf("panic wrote to stdout: %q", stdout.String())
			}
			if tc.name == "machine" {
				if stderr.Len() != 0 {
					t.Fatalf("panic wrote stderr before cleanup: %q", stderr.String())
				}
				runner.WriteError(err)
				var document struct {
					Kind string `json:"kind"`
				}
				decodeOneDocument(t, stderr.String(), &document)
				if document.Kind != "panic" {
					t.Fatalf("kind = %q, want panic", document.Kind)
				}
				return
			}
			human := ansi.Strip(stderr.String())
			if strings.Count(human, "error: internal error: deliberate panic") != 1 ||
				!strings.Contains(human, "more information") ||
				!strings.Contains(human, "log: "+logPath) {
				t.Fatalf("stderr does not contain one complete panic report: %q", stderr.String())
			}
		})
	}
}

func TestRunnerIsolation(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "lucy.log")

	compactStdout, compactStderr, compactRunner := executeRunner(
		t,
		[]string{"schema", "--json-compact"},
		logPath,
	)
	prettyStdout, prettyStderr, prettyRunner := executeRunner(
		t,
		[]string{"schema", "--json-compact=false"},
		logPath,
	)

	if !compactRunner.JSONSelected() || !prettyRunner.JSONSelected() {
		t.Fatal("schema must select machine output in both invocations")
	}
	if compactStderr != "" || prettyStderr != "" {
		t.Fatalf("stderr must stay clean, got %q and %q", compactStderr, prettyStderr)
	}
	compact := strings.TrimSuffix(compactStdout, "\n")
	if strings.Contains(compact, "\n") {
		t.Fatalf("--json-compact output spans lines: %q", compactStdout)
	}
	pretty := strings.TrimSuffix(prettyStdout, "\n")
	if !strings.Contains(pretty, "\n") {
		t.Fatalf("a later invocation inherited compact output: %q", prettyStdout)
	}
	for _, output := range []string{compactStdout, prettyStdout} {
		var document any
		decodeOneDocument(t, output, &document)
	}
}

func TestRunnerAgentDefaults(t *testing.T) {
	t.Setenv("OPENCODE", "1")
	logPath := filepath.Join(t.TempDir(), "lucy.log")

	stdout, stderr, runner := executeRunner(t, []string{"schema"}, logPath)
	if stderr != "" {
		t.Fatalf("stderr must stay clean, got %q", stderr)
	}
	if !runner.JSONSelected() {
		t.Fatal("agent default must select machine output for a contract command")
	}
	compact := strings.TrimSuffix(stdout, "\n")
	if strings.Contains(compact, "\n") {
		t.Fatalf("agent default must be compact, got %q", stdout)
	}
	if !jsontext.Value(compact).IsValid() {
		t.Fatalf("agent default output is not valid JSON: %q", stdout)
	}
}
