package bootstrap

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/internal/fsutil"
	"github.com/mclucy/lucy/internal/maven"
	"github.com/mclucy/lucy/internal/workspacewrite"
	"github.com/mclucy/lucy/linkmode"
	serverpkg "github.com/mclucy/lucy/server"
)

// prepareForgeInstaller runs the processors of a Forge or NeoForge installer
// profile and materializes the server launch scripts they generate.
func prepareForgeInstaller(
	ctx context.Context,
	root string,
	server document.LockedServer,
	corePath string,
	z *zip.Reader,
	java string,
	output io.Writer,
	progress Progress,
) error {
	profile, err := readForgeProfile(z)
	if err != nil {
		return err
	}
	if profile.Path != "" {
		if err := extractProfileArtifact(root, z, profile.Path); err != nil {
			return err
		}
	}
	vars, err := forgeVars(root, corePath, server, profile.Data)
	if err != nil {
		return err
	}
	for key, value := range profile.Data {
		if !strings.HasPrefix(value.Server, "/") {
			continue
		}
		if err := extractLockedEntry(z, strings.TrimPrefix(value.Server, "/"), vars[key]); err != nil {
			return err
		}
	}
	expand := func(value string) (string, error) {
		return expandForgeValue(root, vars, value)
	}
	serverProcessors := 0
	for _, proc := range profile.Processors {
		if serverSideProcessor(proc.Sides) {
			serverProcessors++
		}
	}
	processed := 0
	if serverProcessors > 0 {
		progress.started("processors", serverProcessors)
	}
	for _, proc := range profile.Processors {
		if !serverSideProcessor(proc.Sides) {
			continue
		}
		args := make([]string, len(proc.Args))
		for i, arg := range proc.Args {
			if args[i], err = expand(arg); err != nil {
				return err
			}
		}
		if done, err := runMojangMappings(root, args); err != nil {
			return err
		} else if done {
			processed++
			progress.progressed("processors", processed, serverProcessors)
			continue
		}
		if err := runForgeProcessor(ctx, root, proc, args, java, output); err != nil {
			return err
		}
		for name, expected := range proc.Outputs {
			destination, err := expand(name)
			if err != nil {
				return err
			}
			expected, err = expand(expected)
			if err != nil {
				return err
			}
			if err := checkProcessorOutput(destination, expected); err != nil {
				return err
			}
		}
		processed++
		progress.progressed("processors", processed, serverProcessors)
	}
	if server.Bootstrap == serverpkg.BootstrapMethodForgeJar {
		return nil
	}
	return writeForgeLaunchScripts(root, server)
}

// runMojangMappings materializes the mappings file a DOWNLOAD_MOJMAPS processor
// produces instead of executing it. It reports whether args named that task.
func runMojangMappings(root string, args []string) (bool, error) {
	mappingOutput := ""
	downloadMappings := false
	for i, arg := range args {
		if arg == "DOWNLOAD_MOJMAPS" {
			downloadMappings = true
		}
		if arg == "--output" && i+1 < len(args) {
			mappingOutput = args[i+1]
		}
	}
	if !downloadMappings {
		return false, nil
	}
	if mappingOutput == "" {
		return false, fmt.Errorf("mojang mappings processor has no output")
	}
	relative, err := filepath.Rel(root, mappingOutput)
	if err != nil || !filepath.IsLocal(relative) {
		return false, fmt.Errorf("installer mapping output %q escapes staging", mappingOutput)
	}
	if err := workspacewrite.SafePath(root, relative); err != nil {
		return false, err
	}
	return true, fsutil.Materialize(
		filepath.Join(root, "server-mappings.txt"),
		mappingOutput,
		0o644,
		linkmode.Clone,
	)
}

func runForgeProcessor(
	ctx context.Context,
	root string,
	proc forgeProcessor,
	args []string,
	java string,
	output io.Writer,
) error {
	p, err := safeForgeMavenPath(proc.Jar)
	if err != nil {
		return err
	}
	processorJar := filepath.Join(root, "libraries", p)
	main, err := jarMain(processorJar)
	if err != nil {
		return err
	}
	classpath := []string{processorJar}
	for _, coordinate := range proc.Classpath {
		p, err := safeForgeMavenPath(coordinate)
		if err != nil {
			return err
		}
		classpath = append(classpath, filepath.Join(root, "libraries", p))
	}
	commandArgs := []string{"-cp", strings.Join(classpath, string(os.PathListSeparator)), main}
	commandArgs = append(commandArgs, args...)
	if err := requireJava(java, "installer processor "+proc.Jar); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, java, commandArgs...)
	cmd.Dir = root
	if err := runLockedProcess(cmd, output); err != nil {
		return fmt.Errorf("installer processor %s: %w", proc.Jar, err)
	}
	return nil
}

// writeForgeLaunchScripts fills in the launch scripts and arguments file the
// profile processors generate, keeping any file they already wrote.
func writeForgeLaunchScripts(root string, server document.LockedServer) error {
	argsPath := forgeArgsPath(server.Product, server.Minecraft.String(), server.CoreVersion.String())
	if _, err := os.Stat(filepath.Join(root, "run.sh")); err != nil {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(argsPath))); err != nil {
			return fmt.Errorf("installer did not generate server launch arguments: %w", err)
		}
		script := "#!/bin/sh\ncd -- \"$(dirname -- \"$0\")\"\nexec java @user_jvm_args.txt @" + argsPath + " \"$@\"\n"
		if err := os.WriteFile(filepath.Join(root, "run.sh"), []byte(script), 0o755); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(root, "run.bat")); os.IsNotExist(err) {
		winArgsPath := forgeWinArgsPath(server.Product, server.Minecraft.String(), server.CoreVersion.String())
		argsForBat := winArgsPath
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(winArgsPath))); err != nil {
			argsForBat = argsPath
		}
		script := "@echo off\r\ncd /d %~dp0\r\njava @user_jvm_args.txt @" + argsForBat + " %*\r\n"
		if err := os.WriteFile(filepath.Join(root, "run.bat"), []byte(script), 0o644); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(root, "user_jvm_args.txt")); os.IsNotExist(err) {
		if err := os.WriteFile(filepath.Join(root, "user_jvm_args.txt"), nil, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// extractProfileArtifact writes the launch artifact an installer profile
// names. The installer bundles it under maven/, mirroring the repository path
// it would otherwise download, and extracts it to the server root under its
// filename. Shim-era Forge profiles name the root shim here.
func extractProfileArtifact(root string, z *zip.Reader, coordinate string) error {
	rel, err := maven.Path(coordinate)
	if err != nil {
		return fmt.Errorf("installer profile artifact: %w", err)
	}
	if err := document.SafeRelativePath(rel); err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("invalid installer profile artifact %q", coordinate)
	}
	return extractLockedEntry(z, "maven/"+rel, filepath.Join(root, filepath.Base(rel)))
}

func safeForgeMavenPath(coordinate string) (string, error) {
	p, err := maven.Path(coordinate)
	if err != nil {
		return "", err
	}
	if err := document.SafeRelativePath(p); err != nil || !filepath.IsLocal(p) {
		return "", fmt.Errorf("invalid installer coordinate %q", coordinate)
	}
	return p, nil
}

func readLockedEntry(z *zip.Reader, name string) ([]byte, error) {
	raw, found, err := fsutil.ReadZipEntry(z, name, fsutil.MaxNestedZipEntryBytes)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("missing installer metadata %s", name)
	}
	return raw, nil
}

func jarMain(p string) (string, error) {
	z, err := zip.OpenReader(p)
	if err != nil {
		return "", err
	}
	defer z.Close()
	raw, err := readLockedEntry(&z.Reader, "META-INF/MANIFEST.MF")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if v, ok := strings.CutPrefix(line, "Main-Class: "); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("JAR %s has no Main-Class", filepath.Base(p))
}

func checkProcessorOutput(filename, expected string) error {
	f, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if actual := hex.EncodeToString(h.Sum(nil)); actual != expected {
		return fmt.Errorf("processor output %s: expected sha1 %s, got %s", filename, expected, actual)
	}
	return nil
}

// serverSideProcessor reports whether a profile processor runs for the server
// side. A processor that declares no sides runs for both.
func serverSideProcessor(sides []string) bool {
	return len(sides) == 0 || slices.Contains(sides, "server")
}

// forgeInstallProfile is the subset of a Forge or NeoForge install profile
// that Lucy executes and verifies.
type forgeInstallProfile struct {
	// Path names the launch artifact the installer extracts from its bundled
	// Maven tree. Shim-era Forge profiles name the root shim.
	Path       string                      `json:"path"`
	Data       map[string]forgeProfileSide `json:"data"`
	Processors []forgeProcessor            `json:"processors"`
}

type forgeProfileSide struct {
	Server string `json:"server"`
}

type forgeProcessor struct {
	Sides     []string          `json:"sides"`
	Jar       string            `json:"jar"`
	Classpath []string          `json:"classpath"`
	Args      []string          `json:"args"`
	Outputs   map[string]string `json:"outputs"`
}

func readForgeProfile(z *zip.Reader) (forgeInstallProfile, error) {
	raw, err := readLockedEntry(z, "install_profile.json")
	if err != nil {
		return forgeInstallProfile{}, err
	}
	var profile forgeInstallProfile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return forgeInstallProfile{}, err
	}
	return profile, nil
}

// forgeVars maps profile tokens to server-side values. A value that names a
// file inside the installer resolves to the staging path the extractor writes,
// so the same map expands execution arguments and verification paths.
func forgeVars(
	root, installer string,
	server document.LockedServer,
	data map[string]forgeProfileSide,
) (map[string]string, error) {
	vars := map[string]string{
		"SIDE":              "server",
		"ROOT":              root,
		"LIBRARY_DIR":       filepath.Join(root, "libraries"),
		"INSTALLER":         installer,
		"MINECRAFT_VERSION": server.Minecraft.String(),
		"MINECRAFT_JAR":     filepath.Join(root, "server.jar"),
	}
	for key, value := range data {
		if strings.HasPrefix(value.Server, "/") {
			if key == "" || key == "." || key == ".." || strings.ContainsAny(key, "/\\") {
				return nil, fmt.Errorf("invalid installer data key %q", key)
			}
			vars[key] = filepath.Join(root, ".bootstrap-data", key)
			continue
		}
		vars[key] = value.Server
	}
	return vars, nil
}

// expandForgeValue resolves one install-profile token, quoted literal, or
// Maven coordinate against root and vars.
func expandForgeValue(root string, vars map[string]string, value string) (string, error) {
	if strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'") {
		return strings.Trim(value, "'"), nil
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		p, err := safeForgeMavenPath(value[1 : len(value)-1])
		return filepath.Join(root, "libraries", p), err
	}
	for range 16 {
		start := strings.IndexByte(value, '{')
		if start < 0 {
			return value, nil
		}
		end := strings.IndexByte(value[start:], '}')
		if end < 0 {
			return "", fmt.Errorf("invalid processor token %q", value)
		}
		end += start
		key := value[start+1 : end]
		replacement, ok := vars[key]
		if !ok {
			return "", fmt.Errorf("unknown processor variable %s", key)
		}
		if strings.HasPrefix(replacement, "[") {
			var err error
			replacement, err = expandForgeValue(root, vars, replacement)
			if err != nil {
				return "", err
			}
		} else {
			replacement = strings.Trim(replacement, "'")
		}
		value = value[:start] + replacement + value[end+1:]
	}
	return "", fmt.Errorf("recursive installer variable expansion")
}
