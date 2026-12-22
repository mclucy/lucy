package bootstrap

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/document"
	"github.com/mclucy/lucy/linkmode"
)

const (
	// fabricLauncherMainClass is the entry point of the Fabric launcher JAR.
	fabricLauncherMainClass = "net.fabricmc.loader.impl.launch.server.FabricServerLauncher"
	// fabricKnotMainClass is the server main class the launcher starts.
	fabricKnotMainClass = "net.fabricmc.loader.impl.launch.knot.KnotServer"
	// quiltLauncherMainClass is the entry point of the generated Quilt launcher JAR.
	quiltLauncherMainClass = "org.quiltmc.loader.impl.launch.server.QuiltServerLauncher"
	// quiltKnotMainClass is the server main class the launcher runs through its
	// embedded launch properties.
	quiltKnotMainClass = "org.quiltmc.loader.impl.launch.knot.KnotServer"
)

// loaderLayout names the launcher files of one loader method.
type loaderLayout struct {
	loaderPath       func(string) (string, error)
	launcherJar      string
	launcherProperty string
	// embeddedProperty is the manifest-listed entry that selects the main class.
	embeddedProperty string
	mainClass        string
	knotClass        string
	// scripts adds the run.sh and run.bat launch scripts.
	scripts bool
}

var (
	fabricLayout = loaderLayout{
		loaderPath:       fabricLoaderPath,
		launcherJar:      "fabric-server-launch.jar",
		launcherProperty: "fabric-server-launcher.properties",
		embeddedProperty: "fabric-server-launch.properties",
		mainClass:        fabricLauncherMainClass,
		knotClass:        fabricKnotMainClass,
		scripts:          true,
	}
	quiltLayout = loaderLayout{
		loaderPath:       quiltLoaderPath,
		launcherJar:      "quilt-server-launch.jar",
		launcherProperty: "quilt-server-launcher.properties",
		embeddedProperty: "quilt-server-launch.properties",
		mainClass:        quiltLauncherMainClass,
		knotClass:        quiltKnotMainClass,
	}
)

// prepareFabric places the Fabric loader on the classpath and generates the
// launch scripts and shim JAR that start it.
func prepareFabric(root string, server document.LockedServer, corePath string, link linkmode.Mode) error {
	return prepareLoader(root, server, corePath, link, fabricLayout)
}

// prepareQuilt places the Quilt loader on the launcher classpath and generates
// the launcher JAR and the properties that select the vanilla server JAR.
func prepareQuilt(root string, server document.LockedServer, corePath string, link linkmode.Mode) error {
	return prepareLoader(root, server, corePath, link, quiltLayout)
}

func prepareLoader(
	root string,
	server document.LockedServer,
	corePath string,
	link linkmode.Mode,
	layout loaderLayout,
) error {
	loaderPath, err := layout.loaderPath(server.CoreVersion.String())
	if err != nil {
		return err
	}
	placed, err := inputPaths(server)
	if err != nil {
		return err
	}
	if err := placeArtifact(corePath, filepath.Join(root, filepath.FromSlash(loaderPath)), link); err != nil {
		return err
	}
	classpath := loaderClasspath(loaderPath, placed)
	if layout.scripts {
		unix := strings.Join(classpath, ":")
		windows := strings.Join(classpath, ";")
		if err := os.WriteFile(
			filepath.Join(root, unixLaunchScript),
			[]byte("#!/bin/sh\ncd -- \"$(dirname -- \"$0\")\"\nexec java -cp '"+unix+"' "+layout.mainClass+" nogui \"$@\"\n"),
			0o755,
		); err != nil {
			return err
		}
		if err := os.WriteFile(
			filepath.Join(root, windowsLaunchScript),
			[]byte("@echo off\r\ncd /d %~dp0\r\njava -cp \""+windows+"\" "+layout.mainClass+" nogui %*\r\n"),
			0o644,
		); err != nil {
			return err
		}
	}
	if err := writeLauncherShimJar(
		filepath.Join(root, layout.launcherJar),
		layout.embeddedProperty,
		layout.mainClass,
		layout.knotClass,
		classpath,
	); err != nil {
		return err
	}
	return os.WriteFile(
		filepath.Join(root, layout.launcherProperty),
		[]byte("serverJar=server.jar\n"),
		0o644,
	)
}

// writeLauncherShimJar writes the manifest-only launcher JAR shared by the
// loader methods. The embedded properties entry selects the server main class.
func writeLauncherShimJar(path, propertiesEntry, mainClass, launchMainClass string, classpath []string) (resultErr error) {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		resultErr = errors.Join(resultErr, file.Close())
	}()
	writer := zip.NewWriter(file)
	// Closing the writer writes the central directory; without it the JAR is
	// unreadable even though every entry was written.
	defer func() {
		resultErr = errors.Join(resultErr, writer.Close())
	}()

	manifest := "Manifest-Version: 1.0\nMain-Class: " + mainClass + "\n" +
		wrapLongLine("Class-Path: "+strings.Join(classpath, " "), 70) + "\n"
	manifestEntry, err := writer.Create("META-INF/MANIFEST.MF")
	if err != nil {
		return err
	}
	if _, err := manifestEntry.Write([]byte(manifest)); err != nil {
		return err
	}

	propertiesEntryWriter, err := writer.Create(propertiesEntry)
	if err != nil {
		return err
	}
	_, err = propertiesEntryWriter.Write([]byte("launch.mainClass=" + launchMainClass + "\n"))
	return err
}

func wrapLongLine(line string, width int) string {
	if len(line) <= width {
		return line
	}
	var builder strings.Builder
	for len(line) > width {
		builder.WriteString(line[:width])
		builder.WriteByte('\n')
		builder.WriteByte(' ')
		line = line[width:]
	}
	builder.WriteString(line)
	return builder.String()
}
