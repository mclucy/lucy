package javainstall

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/mclucy/lucy/java"
)

// Repository is a vendor package repository that a plan adds before its
// steps.
type Repository struct {
	// Name is shown to the user, for example "Eclipse Adoptium apt repository".
	Name string
	// URL is the repository location shown to the user.
	URL string
	// Key is the signing key that the repository files reference. It is nil
	// when the package manager verifies the source itself.
	Key *RepositoryKey
	// Files are written as root after the key.
	Files []RepositoryFile
	// Steps run after the files, for example to refresh the package index.
	Steps []Step
}

// RepositoryKey is an OpenPGP key that Lucy downloads and verifies against a
// pinned fingerprint before it writes the key.
type RepositoryKey struct {
	URL string
	// Fingerprint is the primary key fingerprint in upper-case hexadecimal
	// without spaces.
	Fingerprint string
	// Path is where the verified key is written as root.
	Path string
	// Armored writes the key ASCII-armored; otherwise the key is written in
	// binary form.
	Armored bool
}

// RepositoryFile is one file a repository plan writes as root.
type RepositoryFile struct {
	Path    string
	Content string
}

// addRepository writes the verified key and the source files, then runs the
// repository steps. Every write happens as root.
func addRepository(
	ctx context.Context,
	repo *Repository,
	host *Host,
	input io.Reader,
	out io.Writer,
) error {
	if repo.Key != nil {
		if err := addRepositoryKey(ctx, repo.Key, host, input, out); err != nil {
			return err
		}
	}
	for _, file := range repo.Files {
		if err := writeRootFile(
			ctx,
			file.Path,
			[]byte(file.Content),
			host,
			input,
			out,
		); err != nil {
			return fmt.Errorf("write %s: %w", file.Path, err)
		}
	}
	for _, step := range repo.Steps {
		if err := runStep(ctx, step, host, input, out); err != nil {
			return err
		}
	}
	return nil
}

// aptRepository returns the vendor APT source for a build. It returns nil
// when the vendor documents no source for this host.
func aptRepository(distribution java.Distribution, host *Host) *Repository {
	switch distribution {
	case java.DistributionTemurin:
		release := host.systemRelease()
		suite := release["VERSION_CODENAME"]
		if suite == "" {
			suite = release["UBUNTU_CODENAME"]
		}
		if suite == "" {
			return nil
		}
		return aptVendorRepository(
			"Eclipse Adoptium apt repository",
			"https://packages.adoptium.net/artifactory/deb",
			"adoptium",
			"3B04D753C9050D9A5D343F39843C48A565F8F04B",
			"https://packages.adoptium.net/artifactory/api/gpg/key/public",
			suite,
		)
	case java.DistributionZulu:
		return aptVendorRepository(
			"Azul Zulu apt repository",
			"https://repos.azul.com/zulu/deb",
			"azul",
			"27BC0C8CB3D81623F59BDADCB1998361219BD9C9",
			"https://repos.azul.com/azul-repo.key",
			"stable",
		)
	case java.DistributionCorretto:
		return aptVendorRepository(
			"Amazon Corretto apt repository",
			"https://apt.corretto.aws",
			"corretto",
			"6DC3636DAE534049C8B94623A122542AB04F24E3",
			"https://apt.corretto.aws/corretto.key",
			"stable",
		)
	case java.DistributionAny, java.DistributionLiberica,
		java.DistributionMicrosoft, java.DistributionOracle,
		java.DistributionOracleOpenJDK, java.DistributionGraalVM,
		java.DistributionGraalVMCommunity, java.DistributionSemeru,
		java.DistributionSapMachine, java.DistributionDragonwell,
		java.DistributionKona, java.DistributionRedHat,
		java.DistributionJetBrains:
	}
	return nil
}

func aptVendorRepository(
	name string,
	repositoryURL string,
	vendor string,
	fingerprint string,
	keyURL string,
	suite string,
) *Repository {
	keyPath := "/etc/apt/keyrings/" + vendor + ".asc"
	return &Repository{
		Name: name,
		URL:  repositoryURL,
		Key: &RepositoryKey{
			URL:         keyURL,
			Fingerprint: fingerprint,
			Path:        keyPath,
			Armored:     true,
		},
		Files: []RepositoryFile{
			{
				Path: "/etc/apt/sources.list.d/" + vendor + ".list",
				Content: fmt.Sprintf(
					"deb [signed-by=%s] %s %s main\n",
					keyPath,
					repositoryURL,
					suite,
				),
			},
		},
		Steps: []Step{
			{
				Args:      []string{"apt-get", "update"},
				Elevation: ElevationRoot,
			},
		},
	}
}

// dnfRepository returns the vendor DNF source for a build. It returns nil when
// the vendor documents no source for this host.
func dnfRepository(distribution java.Distribution, host *Host) *Repository {
	switch distribution {
	case java.DistributionTemurin:
		repositoryURL := adoptiumRPMRepository(host)
		if repositoryURL == "" {
			return nil
		}
		return dnfVendorRepository(
			"Eclipse Adoptium RPM repository",
			repositoryURL,
			"adoptium",
			"3B04D753C9050D9A5D343F39843C48A565F8F04B",
			"https://packages.adoptium.net/artifactory/api/gpg/key/public",
			"Eclipse Adoptium",
		)
	case java.DistributionCorretto:
		return dnfVendorRepository(
			"Amazon Corretto RPM repository",
			"https://yum.corretto.aws/$basearch",
			"corretto",
			"6DC3636DAE534049C8B94623A122542AB04F24E3",
			"https://yum.corretto.aws/corretto.key",
			"Amazon Corretto",
		)
	case java.DistributionAny, java.DistributionZulu,
		java.DistributionLiberica, java.DistributionMicrosoft,
		java.DistributionOracle, java.DistributionOracleOpenJDK,
		java.DistributionGraalVM, java.DistributionGraalVMCommunity,
		java.DistributionSemeru, java.DistributionSapMachine,
		java.DistributionDragonwell, java.DistributionKona,
		java.DistributionRedHat, java.DistributionJetBrains:
	}
	return nil
}

// adoptiumRPMRepository returns the Adoptium RPM base URL for this host. The
// vendor publishes a directory per distribution and major version.
func adoptiumRPMRepository(host *Host) string {
	release := host.systemRelease()
	switch release["ID"] {
	case "centos", "rhel", "fedora":
	default:
		return ""
	}
	major := systemVersionMajor(release["VERSION_ID"])
	arch := systemRPMArch(host.goarch)
	if major == "" || arch == "" {
		return ""
	}
	return fmt.Sprintf(
		"https://packages.adoptium.net/artifactory/rpm/%s/%s/%s",
		release["ID"],
		major,
		arch,
	)
}

func dnfVendorRepository(
	name string,
	repositoryURL string,
	vendor string,
	fingerprint string,
	keyURL string,
	repositoryName string,
) *Repository {
	keyPath := "/etc/pki/rpm-gpg/" + vendor + ".asc"
	content := fmt.Sprintf(
		"[%s]\nname=%s\nbaseurl=%s\nenabled=1\ngpgcheck=1\ngpgkey=file://%s\n",
		vendor,
		repositoryName,
		repositoryURL,
		keyPath,
	)
	return &Repository{
		Name: name,
		URL:  repositoryURL,
		Key: &RepositoryKey{
			URL:         keyURL,
			Fingerprint: fingerprint,
			Path:        keyPath,
			Armored:     true,
		},
		Files: []RepositoryFile{
			{
				Path:    "/etc/yum.repos.d/" + vendor + ".repo",
				Content: content,
			},
		},
		Steps: []Step{
			{
				Args:      []string{"rpm", "--import", keyPath},
				Elevation: ElevationRoot,
			},
		},
	}
}

// systemVersionMajor returns the leading release number, because vendor
// repositories name a distribution by its major version.
func systemVersionMajor(version string) string {
	major, _, _ := strings.Cut(version, ".")
	return major
}

// systemRPMArch maps the Go architecture to the RPM base architecture.
func systemRPMArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x86_64"
	case "386":
		return "i686"
	case "arm64":
		return "aarch64"
	case "ppc64le":
		return "ppc64le"
	case "s390x":
		return "s390x"
	default:
		return ""
	}
}

// restoreTimeout bounds a best-effort restore. Package execution may have ended
// in failure or cancellation, so restoration detaches from that cancellation;
// the bound keeps a stuck package tool or credential prompt from blocking exit.
const restoreTimeout = 30 * time.Second

// systemDefaultJava returns the resolved target of /usr/bin/java, or an empty
// string when the host has no default Java.
func systemDefaultJava(host *Host) string {
	if host.goos != "linux" {
		return ""
	}
	target, err := filepath.EvalSymlinks("/usr/bin/java")
	if err != nil {
		return ""
	}
	return target
}

// restoreSystemDefault points the java alternative back at previous when a
// package moved it. It does nothing when the default did not change. A restore
// runs even when the package execution failed or was canceled, so it detaches
// from that cancellation and is bounded by restoreTimeout.
func restoreSystemDefault(
	ctx context.Context,
	previous string,
	host *Host,
	input io.Reader,
	out io.Writer,
) error {
	if host.goos != "linux" || previous == "" {
		return nil
	}
	current := systemDefaultJava(host)
	if filepath.Clean(current) == filepath.Clean(previous) {
		return nil
	}
	host.logger.Info("restoring system default java", "path", previous)
	restoreCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		restoreTimeout,
	)
	defer cancel()
	return runStep(
		restoreCtx,
		Step{
			Args: []string{
				"update-alternatives",
				"--set",
				"java",
				previous,
			},
			Elevation: ElevationRoot,
		},
		host,
		input,
		out,
	)
}
