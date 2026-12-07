package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mclucy/lucy/operation"
	"github.com/spf13/cobra"
)

func TestImportTargetUsesEmptyInvocationDirectory(t *testing.T) {
	dir := t.TempDir()
	inv := &Invocation{Directory: dir}
	got, err := importTarget(inv, "", operation.Local{Path: "/sources/server.zip"})
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Clean(dir) {
		t.Fatalf("target = %q, want %q", got, dir)
	}
}

func TestImportTargetDerivesSubdirectoryFromNonEmptyDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	inv := &Invocation{Directory: dir}
	got, err := importTarget(inv, "", operation.Local{Path: "/sources/All The Mods.mrpack"})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "all-the-mods")
	if got != want {
		t.Fatalf("target = %q, want %q", got, want)
	}
}

func TestImportTargetResolvesExplicitDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	inv := &Invocation{Directory: dir}
	got, err := importTarget(inv, "server", operation.Local{Path: "/sources/server.zip"})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "server"); got != want {
		t.Fatalf("target = %q, want %q", got, want)
	}
}

func TestImportSlugStripsArchiveSuffixes(t *testing.T) {
	tests := map[string]string{
		"/sources/Server.TAR.GZ": "server",
		"/sources/pack.zip":      "pack",
		"/sources/pack.mrpack":   "pack",
		"https://example.com/packs/All%20The%20Mods%209-1.21.mrpack": "all-the-mods-9-1-21",
	}
	for source, want := range tests {
		parsed, err := operation.ParseImportSource(source)
		if err != nil {
			t.Fatalf("ParseImportSource(%q): %v", source, err)
		}
		got, err := importSlug(parsed)
		if err != nil {
			t.Fatalf("importSlug(%q): %v", source, err)
		}
		if got != want {
			t.Fatalf("importSlug(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestImportSlugRejectsSourceWithoutName(t *testing.T) {
	if _, err := importSlug(operation.URL{URL: "https://example.com/"}); err == nil {
		t.Fatal("importSlug returned no error for a source without a name")
	}
}

func TestImportOptionsRejectsInvalidDerivedName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "   ")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	inv := &Invocation{Directory: dir}
	_, err := importOptions(&cobra.Command{}, inv, "server.zip")
	if err == nil || !strings.Contains(err.Error(), "--name") {
		t.Fatalf("importOptions error = %v, want a --name request", err)
	}
}

func TestImportOptionsKeepsExplicitName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "   ")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	inv := &Invocation{Directory: dir}
	cmd := &cobra.Command{}
	cmd.Flags().String(flagServerNameName, "", "")
	if err := cmd.Flags().Set(flagServerNameName, "keep-me"); err != nil {
		t.Fatal(err)
	}
	opts, err := importOptions(cmd, inv, "server.zip")
	if err != nil {
		t.Fatal(err)
	}
	if opts.Name != "keep-me" {
		t.Fatalf("name = %q, want keep-me", opts.Name)
	}
}

func TestValidImportSHA256(t *testing.T) {
	valid := strings.Repeat("a", 64)
	if !validImportSHA256(valid) {
		t.Fatal("64 hexadecimal characters rejected")
	}
	if validImportSHA256(strings.Repeat("a", 63)) {
		t.Fatal("63 characters accepted")
	}
	if validImportSHA256(strings.Repeat("g", 64)) {
		t.Fatal("non-hexadecimal characters accepted")
	}
}

func TestImportSlugNamesRemoteModpackByProject(t *testing.T) {
	tests := map[string]string{
		"modrinth:all-the-mods@1.2.0":                                              "all-the-mods",
		"curseforge:123456@4567890":                                                "123456",
		"https://modrinth.com/modpack/all-the-mods/version/1.2.0":                  "all-the-mods",
		"https://www.curseforge.com/minecraft/modpacks/all-the-mods/files/4567890": "all-the-mods",
	}
	for source, want := range tests {
		parsed, err := operation.ParseImportSource(source)
		if err != nil {
			t.Fatalf("ParseImportSource(%q): %v", source, err)
		}
		got, err := importSlug(parsed)
		if err != nil || got != want {
			t.Fatalf("importSlug(%q) = %q, %v; want %q", source, got, err, want)
		}
	}
}
