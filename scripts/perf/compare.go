//go:build ignore

// Command perf-compare compares offline installs with Hyperfine.
package main

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "perf:compare: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 2 {
		switch args[0] {
		case "--seed":
			return seed(args[1])
		case "--prepare":
			return prepare(args[1])
		case "--check":
			return check(args[1])
		}
	}
	if len(args) > 2 {
		return errors.New("usage: task perf:compare -- [base-ref [head-ref]]")
	}
	refs := [2]string{"origin/main", "HEAD"}
	copy(refs[:], args)
	return compare(refs)
}

func compare(refs [2]string) (resultErr error) {
	if _, err := exec.LookPath("hyperfine"); err != nil {
		return fmt.Errorf("install Hyperfine and put it on PATH: %w", err)
	}
	var commits [2]string
	for i, ref := range refs {
		cmd := exec.Command("git", "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("resolve %q: %w", ref, err)
		}
		commits[i] = strings.TrimSpace(string(out))
	}

	work, err := os.MkdirTemp("", "lucy-perf-")
	if err != nil {
		return fmt.Errorf("create benchmark directory: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(work)) }()

	for i, name := range [2]string{"base", "head"} {
		tree := filepath.Join(work, name)
		if err := execute(exec.Command("git", "worktree", "add", "--detach", tree, commits[i])); err != nil {
			return err
		}
		defer func() {
			resultErr = errors.Join(resultErr, execute(exec.Command("git", "worktree", "remove", "--force", tree)))
		}()
		build := exec.Command("task", "build")
		build.Dir = tree
		build.Env = append(build.Environ(), "GOTOOLCHAIN=local", "GOWORK=off")
		if err := execute(build); err != nil {
			return fmt.Errorf("build %s (%s): %w", name, commits[i], err)
		}
		// Each build seeds the fixture with its own document encoder, because a
		// build cannot decode a document format another commit introduced.
		runner := filepath.Join(tree, "runner")
		helper := exec.Command(
			"go", "build", "-o", runner,
			"scripts/perf/compare.go", "scripts/perf/fixture.go",
		)
		helper.Dir = tree
		helper.Env = append(helper.Environ(), "GOTOOLCHAIN=local", "GOWORK=off")
		if err := execute(helper); err != nil {
			return fmt.Errorf("build %s benchmark helper: %w", name, err)
		}
		seedDir := filepath.Join(tree, "seed", "workspace")
		for _, dir := range []string{
			seedDir,
			filepath.Join(tree, "workspace"),
			filepath.Join(tree, "seed", "home"),
		} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return fmt.Errorf("create %s: %w", dir, err)
			}
		}
		generate := exec.Command(runner, "--seed", seedDir)
		generate.Env = isolatedHome(generate.Environ(), filepath.Join(tree, "seed", "home"))
		if err := execute(generate); err != nil {
			return fmt.Errorf("seed %s fixture: %w", name, err)
		}
	}

	const flags = " --no-style install --locked --offline"
	command := "../dist/lucy" + flags
	bench := func(build, file string, cases ...string) error {
		tree := filepath.Join(work, build)
		args := []string{
			"--shell=none", "--warmup", "2", "--runs", "10",
			"--prepare", "../runner --prepare ..",
			"--conclude", "../runner --check ../seed/workspace",
			"--export-json", filepath.Join(work, file),
		}
		cmd := exec.Command("hyperfine", append(args, cases...)...)
		cmd.Dir = filepath.Join(tree, "workspace")
		cmd.Env = isolatedHome(cmd.Environ(), filepath.Join(tree, "home"))
		return execute(cmd)
	}
	// Each build runs in its own Hyperfine invocation, so the noise floor must
	// come from separate invocations too; a single invocation hides run-order
	// drift.
	if err := bench("base", "a1.json", "-n", "a1", command); err != nil {
		return fmt.Errorf("measure same-binary noise: %w", err)
	}
	if err := bench("base", "a2.json", "-n", "a2", command); err != nil {
		return fmt.Errorf("measure same-binary noise: %w", err)
	}
	order := []string{"base", "head"}
	if os.Getenv("LUCY_PERF_REVERSE") == "1" {
		order = []string{"head", "base"}
	}
	for _, build := range order {
		if err := bench(build, build+".json", "-n", build, command); err != nil {
			return fmt.Errorf("measure %s build: %w", build, err)
		}
	}
	return report(work, commits)
}

func isolatedHome(env []string, home string) []string {
	return append(
		env,
		"HOME="+home,
		"XDG_DATA_HOME="+filepath.Join(home, "data"),
		"XDG_CONFIG_HOME="+filepath.Join(home, "config"),
		"XDG_CACHE_HOME="+filepath.Join(home, "cache"),
	)
}

func prepare(work string) error {
	workspace := filepath.Join(work, "workspace")
	if _, err := os.Stat(filepath.Join(work, "seed", "workspace", "lucy-lock.yaml")); err != nil {
		return fmt.Errorf("locate reference fixture: %w", err)
	}
	entries, err := os.ReadDir(workspace)
	if err != nil {
		return fmt.Errorf("read benchmark workspace: %w", err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(workspace, entry.Name())); err != nil {
			return fmt.Errorf("reset benchmark workspace: %w", err)
		}
	}
	home := filepath.Join(work, "home")
	if err := os.RemoveAll(home); err != nil {
		return fmt.Errorf("reset benchmark home: %w", err)
	}
	if err := execute(exec.Command("cp", "-R", filepath.Join(work, "seed", "home"), home)); err != nil {
		return fmt.Errorf("restore artifact store: %w", err)
	}
	return os.CopyFS(workspace, os.DirFS(filepath.Join(work, "seed", "workspace")))
}

func execute(cmd *exec.Cmd) error {
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", cmd.String(), err)
	}
	return nil
}

func report(work string, commits [2]string) error {
	files := [4]string{"base.json", "head.json", "a1.json", "a2.json"}
	outputs := make(map[string][]byte, len(files)+1)
	results := make(map[string][]float64, 4)
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join(work, name))
		if err != nil {
			return err
		}
		outputs[name] = data
		var payload struct {
			Results []struct {
				Command string    `json:"command"`
				Times   []float64 `json:"times"`
			} `json:"results"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return fmt.Errorf("read Hyperfine samples in %s: %w", name, err)
		}
		for _, result := range payload.Results {
			slices.Sort(result.Times)
			results[result.Command] = result.Times
		}
	}
	for _, label := range []string{"base", "head", "a1", "a2"} {
		if len(results[label]) == 0 || median(results[label]) <= 0 {
			return fmt.Errorf("no positive Hyperfine median for %s", label)
		}
	}
	baseMedian := median(results["base"])
	headMedian := median(results["head"])
	change := percentChange(results["base"], results["head"])
	noise := math.Abs(percentChange(results["a1"], results["a2"]))
	delta := (headMedian - baseMedian) * 1e3

	var out bytes.Buffer
	fmt.Fprintln(&out, "<!-- lucy-perf-report -->")
	fmt.Fprintln(&out, "### Performance Check")
	fmt.Fprintln(&out)
	if math.Abs(change) <= noise {
		fmt.Fprintf(
			&out,
			"> [!NOTE]\n> **No clear change**: head %.2f ms vs base %.2f ms (%+.1f%%, %+.2f ms). The shift is within the %.1f%% same-binary noise.\n\n",
			headMedian*1e3,
			baseMedian*1e3,
			change,
			delta,
			noise,
		)
	} else {
		alert := "WARNING"
		direction := "slower"
		if change < 0 {
			alert = "TIP"
			direction = "faster"
		}
		fmt.Fprintf(
			&out,
			"> [!%s]\n> **%.1f%% %s**: head %.2f ms vs base %.2f ms (%+.2f ms). The shift is outside the %.1f%% same-binary noise.\n\n",
			alert,
			math.Abs(change),
			direction,
			headMedian*1e3,
			baseMedian*1e3,
			delta,
			noise,
		)
	}
	fmt.Fprintf(
		&out,
		"%.12s → %.12s | `%s/%s` | %d runs per build\n\n",
		commits[0],
		commits[1],
		runtime.GOOS,
		runtime.GOARCH,
		len(results["base"]),
	)
	fmt.Fprintln(&out, "| Build | Median | p10-p90 |")
	fmt.Fprintln(&out, "| :--- | ---: | ---: |")
	for i, label := range []string{"base", "head"} {
		times := results[label]
		fmt.Fprintf(
			&out,
			"| %s | %.2f ms | %.2f-%.2f ms |\n",
			[2]string{"Base", "Head"}[i],
			median(times)*1e3,
			percentile(times, 0.10)*1e3,
			percentile(times, 0.90)*1e3,
		)
	}
	fmt.Fprintln(&out)
	fmt.Fprintln(&out, "<sub>Advisory only. Runner and run order affect small differences.</sub>")
	outputs["report.md"] = out.Bytes()

	dir := os.Getenv("LUCY_PERF_REPORT_DIR")
	if dir == "" {
		dir = "_scratch/perf-report"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}
	for name, data := range outputs {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	fmt.Printf("%s\nReport and raw samples: %s\n", &out, dir)
	return nil
}

func percentile(sorted []float64, p float64) float64 {
	pos := p * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}

func median(sorted []float64) float64 {
	n := len(sorted)
	return (sorted[(n-1)/2] + sorted[n/2]) / 2
}

func percentChange(base, head []float64) float64 {
	return 100 * (median(head)/median(base) - 1)
}
