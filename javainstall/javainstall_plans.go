package javainstall

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mclucy/lucy/internal/shell"
	"github.com/mclucy/lucy/java"
)

// candidate names one package a method can install.
type candidate struct {
	Package      string
	Distribution java.Distribution
	Elevation    Elevation
	Args         []string
	// Repository is added before the install command. A candidate that adds
	// one skips the index probe, because the repository is what makes the
	// package available.
	Repository *Repository
}

// methodRow is one row of the installation-method table. The planner below is
// the only executor: a row supplies detection, candidates, and the commands,
// and the planner turns them into plans.
type methodRow struct {
	method      Method
	system      bool
	goos        []string
	tools       []string
	keepDefault bool
	input       string
	// candidates returns the packages this method can install for req,
	// preferred first.
	candidates func(ctx context.Context, host *Host, req Request) ([]candidate, error)
	// available reports whether the method's package index offers pkg. A nil
	// check accepts every candidate.
	available func(ctx context.Context, host *Host, pkg string) bool
	// ownsJava reports that the method already installed a Java runtime.
	ownsJava func(ctx context.Context, host *Host) bool
}

const (
	tierOwningUser = iota
	tierUser
	tierSystem
	tierRepository
	tierDownload
)

var methodTable = []methodRow{
	{
		method:     MethodSDKMAN,
		goos:       []string{"linux", "darwin"},
		tools:      []string{"bash"},
		input:      "n\n",
		candidates: sdkmanCandidates,
		ownsJava:   sdkmanOwnsJava,
	},
	{
		method:     MethodMise,
		tools:      []string{"mise"},
		candidates: miseCandidates,
		ownsJava:   miseOwnsJava,
	},
	{
		method:     MethodAsdf,
		tools:      []string{"asdf"},
		candidates: asdfCandidates,
		ownsJava:   asdfOwnsJava,
	},
	{
		method:     MethodHomebrew,
		goos:       []string{"linux", "darwin"},
		tools:      []string{"brew"},
		candidates: brewCandidates,
		ownsJava:   brewOwnsJava,
	},
	{
		method:     MethodScoop,
		goos:       []string{"windows"},
		tools:      []string{"scoop.cmd"},
		candidates: scoopCandidates,
		ownsJava:   scoopOwnsJava,
	},
	{
		method:      MethodApt,
		system:      true,
		goos:        []string{"linux"},
		tools:       []string{"apt-get", "apt-cache"},
		keepDefault: true,
		candidates:  aptCandidates,
		available:   aptAvailable,
	},
	{
		method:      MethodDnf,
		system:      true,
		goos:        []string{"linux"},
		tools:       []string{"dnf"},
		keepDefault: true,
		candidates:  dnfCandidates,
		available:   dnfAvailable,
	},
	{
		method:      MethodZypper,
		system:      true,
		goos:        []string{"linux"},
		tools:       []string{"zypper"},
		keepDefault: true,
		candidates:  zypperCandidates,
		available:   zypperAvailable,
	},
	{
		method:     MethodPacman,
		system:     true,
		goos:       []string{"linux"},
		tools:      []string{"pacman"},
		candidates: pacmanCandidates,
	},
	{
		method:     MethodApk,
		system:     true,
		goos:       []string{"linux"},
		tools:      []string{"apk"},
		candidates: apkCandidates,
		available:  apkAvailable,
	},
	{
		method:     MethodWinget,
		system:     true,
		goos:       []string{"windows"},
		tools:      []string{"winget.exe"},
		candidates: wingetCandidates,
	},
}

// Plans lists the usable ways to install req, most native first, and the
// plans that this invocation cannot use. A method that fails to answer is
// skipped, because another method can still install the request.
func (h *Host) Plans(
	ctx context.Context,
	req Request,
) ([]Plan, []Skipped, error) {
	type ranked struct {
		plan Plan
		tier int
	}
	var candidates []ranked
	for _, row := range methodTable {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if !h.rowAvailable(row) {
			continue
		}
		found, err := row.candidates(ctx, h, req)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if err != nil {
			h.logger.Debug(
				"java install method unavailable",
				"method", row.method,
				"reason", err,
			)
			continue
		}
		tier := tierUser
		switch {
		case row.system:
			tier = tierSystem
		case row.ownsJava != nil && row.ownsJava(ctx, h):
			tier = tierOwningUser
		}
		for _, candidate := range found {
			if candidate.Repository == nil &&
				row.available != nil &&
				!row.available(ctx, h, candidate.Package) {
				continue
			}
			payload := installPlan{
				Method:       row.method,
				Package:      candidate.Package,
				Distribution: candidate.Distribution,
				Major:        req.Major,
				Steps: []Step{{
					Args:      candidate.Args,
					Elevation: candidate.Elevation,
					Input:     row.input,
				}},
				KeepDefault: row.keepDefault,
				root:        h.isRoot(),
			}
			plan := Plan(System{payload})
			planTier := tier
			if candidate.Repository != nil {
				plan = VendorRepo{installPlan: payload, Repository: *candidate.Repository}
				planTier = tierRepository
			}
			candidates = append(candidates, ranked{plan: plan, tier: planTier})
			break
		}
	}
	managed, err := h.downloadPlan(ctx, req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		h.logger.Debug("java download unavailable", "reason", err)
	} else if managed != nil {
		candidates = append(candidates, ranked{plan: *managed, tier: tierDownload})
	}
	slices.SortStableFunc(candidates, func(a, b ranked) int {
		return cmp.Compare(a.tier, b.tier)
	})
	var usable []Plan
	var skipped []Skipped
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		reason, repository := skipReason(candidate.plan, req, h)
		if reason == SkipNone && !req.Interactive {
			if _, managed := candidate.plan.(Managed); !managed {
				reason = SkipNeedsInteractive
			}
		}
		if reason != SkipNone {
			skipped = append(skipped, Skipped{
				Plan:       candidate.plan,
				Repository: repository,
				Reason:     reason,
			})
			continue
		}
		usable = append(usable, candidate.plan)
	}
	return usable, skipped, ctx.Err()
}

// distroCandidates returns the package names of a distribution-based package
// manager, preferred first, and its vendor repository candidate last.
func distroCandidates(
	host *Host,
	req Request,
	names map[java.Distribution][]string,
	repository func(java.Distribution, *Host) *Repository,
	install func(string) []string,
) []candidate {
	formats := names[req.Distribution]
	if req.Major <= 0 || len(formats) == 0 {
		return nil
	}
	candidates := make([]candidate, 0, len(formats)+1)
	for _, format := range formats {
		candidates = append(candidates, rootCandidate(
			fmt.Sprintf(format, req.Major),
			req.Distribution,
			install,
		))
	}
	if repository == nil {
		return candidates
	}
	repo := repository(req.Distribution, host)
	if repo == nil {
		return candidates
	}
	candidate := rootCandidate(
		fmt.Sprintf(formats[0], req.Major),
		req.Distribution,
		install,
	)
	candidate.Repository = repo
	return append(candidates, candidate)
}

func rootCandidate(
	pkg string,
	distribution java.Distribution,
	install func(string) []string,
) candidate {
	return candidate{
		Package:      pkg,
		Distribution: distribution,
		Elevation:    ElevationRoot,
		Args:         install(pkg),
	}
}

func aptCandidates(_ context.Context, host *Host, req Request) ([]candidate, error) {
	return distroCandidates(host, req, aptPackageNames, aptRepository, aptInstall), nil
}

func aptInstall(pkg string) []string {
	return []string{
		"env",
		"DEBIAN_FRONTEND=noninteractive",
		"apt-get",
		"install",
		"-y",
		"--no-install-recommends",
		pkg,
	}
}

func dnfCandidates(_ context.Context, host *Host, req Request) ([]candidate, error) {
	return distroCandidates(host, req, dnfPackageNames, dnfRepository, dnfInstall), nil
}

func dnfInstall(pkg string) []string {
	return []string{"dnf", "install", "-y", pkg}
}

func zypperCandidates(_ context.Context, host *Host, req Request) ([]candidate, error) {
	return distroCandidates(host, req, zypperPackageNames, nil, zypperInstall), nil
}

func zypperInstall(pkg string) []string {
	return []string{
		"zypper",
		"--non-interactive",
		"install",
		"--no-recommends",
		pkg,
	}
}

func apkCandidates(_ context.Context, host *Host, req Request) ([]candidate, error) {
	return distroCandidates(host, req, apkPackageNames, nil, apkInstall), nil
}

func apkInstall(pkg string) []string {
	return []string{"apk", "add", "--no-cache", pkg}
}

func pacmanCandidates(ctx context.Context, host *Host, req Request) ([]candidate, error) {
	if req.Major <= 0 || req.Distribution != java.DistributionAny {
		return nil, nil
	}
	pkg := pacmanPackageName(req.Major)
	if !pacmanPackageAvailable(ctx, host, pkg) {
		info, ok := pacmanPackageInfo(ctx, host, "jre-openjdk-headless")
		if !ok || !pacmanProvidesMajor(info, req.Major) {
			return nil, nil
		}
		pkg = "jre-openjdk-headless"
	}
	return []candidate{rootCandidate(pkg, java.DistributionAny, pacmanInstall)}, nil
}

func pacmanPackageName(major int) string {
	return "jre" + strconv.Itoa(major) + "-openjdk-headless"
}

func pacmanInstall(pkg string) []string {
	return []string{"pacman", "-S", "--needed", "--noconfirm", pkg}
}

// aptPackageNames maps a distribution to the APT package name formats that
// provide it, most preferred first. A format carries one %d for the major.
var aptPackageNames = map[java.Distribution][]string{
	java.DistributionAny:      {"openjdk-%d-jre-headless"},
	java.DistributionTemurin:  {"temurin-%d-jre", "temurin-%d-jdk"},
	java.DistributionZulu:     {"zulu%d-jre-headless", "zulu%d-jdk-headless"},
	java.DistributionCorretto: {"java-%d-amazon-corretto-jdk"},
}

// dnfPackageNames maps a distribution to the DNF package name formats that
// provide it, most preferred first.
var dnfPackageNames = map[java.Distribution][]string{
	java.DistributionAny:      {"java-%d-openjdk-headless"},
	java.DistributionTemurin:  {"temurin-%d-jre", "temurin-%d-jdk"},
	java.DistributionZulu:     {"zulu%d-jre-headless", "zulu%d-jdk-headless"},
	java.DistributionCorretto: {"java-%d-amazon-corretto-devel"},
}

var zypperPackageNames = map[java.Distribution][]string{
	java.DistributionAny: {"java-%d-openjdk-headless"},
}

var apkPackageNames = map[java.Distribution][]string{
	java.DistributionAny: {"openjdk%d-jre-headless"},
}

func aptAvailable(ctx context.Context, host *Host, pkg string) bool {
	output, err := host.systemProbe(ctx, "apt-cache", "policy", pkg)
	if err != nil {
		host.logger.Debug("apt package probe failed", "package", pkg, "reason", err)
		return false
	}
	for line := range strings.Lines(string(output)) {
		candidate, ok := strings.CutPrefix(
			strings.TrimSpace(line),
			"Candidate:",
		)
		if !ok {
			continue
		}
		candidate = strings.TrimSpace(candidate)
		return candidate != "" && candidate != "(none)"
	}
	return false
}

func dnfAvailable(ctx context.Context, host *Host, pkg string) bool {
	output, err := host.systemProbe(ctx, "dnf", "--quiet", "list", "--available", pkg)
	if err != nil {
		host.logger.Debug("dnf package probe failed", "package", pkg, "reason", err)
		return false
	}
	for line := range strings.Lines(string(output)) {
		name, _, _ := strings.Cut(strings.TrimSpace(line), ".")
		if name == pkg {
			return true
		}
	}
	return false
}

func zypperAvailable(ctx context.Context, host *Host, pkg string) bool {
	_, err := host.systemProbe(
		ctx,
		"zypper",
		"--non-interactive",
		"--quiet",
		"search",
		"--match-exact",
		"--type",
		"package",
		pkg,
	)
	if err != nil {
		host.logger.Debug("zypper package probe failed", "package", pkg, "reason", err)
		return false
	}
	return true
}

func apkAvailable(ctx context.Context, host *Host, pkg string) bool {
	output, err := host.systemProbe(ctx, "apk", "search", "--exact", pkg)
	if err != nil {
		host.logger.Debug("apk package probe failed", "package", pkg, "reason", err)
		return false
	}
	for line := range strings.Lines(string(output)) {
		name := strings.TrimSpace(line)
		if name == pkg || strings.HasPrefix(name, pkg+"-") {
			return true
		}
	}
	return false
}

func pacmanPackageInfo(
	ctx context.Context,
	host *Host,
	pkg string,
) (string, bool) {
	output, err := host.systemProbe(ctx, "pacman", "-Si", pkg)
	if err != nil {
		host.logger.Debug("pacman package probe failed", "package", pkg, "reason", err)
		return "", false
	}
	return string(output), true
}

func pacmanPackageAvailable(ctx context.Context, host *Host, pkg string) bool {
	_, ok := pacmanPackageInfo(ctx, host, pkg)
	return ok
}

// pacmanProvidesMajor reports whether the package metadata names major in its
// Provides field, which the unversioned package uses to follow the latest
// release.
func pacmanProvidesMajor(info string, major int) bool {
	want := strconv.Itoa(major)
	inProvides := false
	for line := range strings.Lines(info) {
		trimmed := strings.TrimSpace(line)
		field, value, hasField := strings.Cut(trimmed, ":")
		if hasField {
			field = strings.TrimSpace(field)
		}
		if hasField && !strings.Contains(field, " ") {
			inProvides = field == "Provides"
			if !inProvides {
				continue
			}
		} else if inProvides {
			value = trimmed
		} else {
			continue
		}
		for _, token := range strings.Fields(value) {
			name, version, ok := strings.Cut(token, "=")
			if !ok || version != want {
				continue
			}
			switch name {
			case "java-runtime",
				"java-runtime-headless",
				"jre-openjdk",
				"jre-openjdk-headless":
				return true
			}
		}
	}
	return false
}

func wingetCandidates(_ context.Context, _ *Host, req Request) ([]candidate, error) {
	identifier, distribution, ok := wingetJavaIdentifier(req)
	if !ok {
		return nil, nil
	}
	return []candidate{{
		Package:      identifier,
		Distribution: distribution,
		Elevation:    ElevationSelf,
		Args: []string{
			"winget",
			"install",
			"--exact",
			"--id",
			identifier,
			"--source",
			"winget",
		},
	}}, nil
}

// wingetJavaIdentifier returns the package identifier for req, the build it
// installs, and whether winget packages req. The JRE package is preferred to
// the JDK package.
func wingetJavaIdentifier(req Request) (string, java.Distribution, bool) {
	distribution := req.Distribution
	if distribution == java.DistributionAny {
		distribution = java.DistributionTemurin
	}
	for _, pkg := range wingetJavaPackages {
		if pkg.distribution != distribution {
			continue
		}
		if pkg.jreFormat != "" && slices.Contains(pkg.jreMajors, req.Major) {
			return fmt.Sprintf(pkg.jreFormat, req.Major), pkg.distribution, true
		}
		if pkg.jdkFormat != "" && slices.Contains(pkg.jdkMajors, req.Major) {
			return fmt.Sprintf(pkg.jdkFormat, req.Major), pkg.distribution, true
		}
	}
	return "", java.DistributionAny, false
}

func scoopCandidates(ctx context.Context, host *Host, req Request) ([]candidate, error) {
	hasManifest, err := scoopJavaBucket(ctx, host)
	if err != nil {
		return nil, err
	}
	chosen, ok := scoopPick(req, hasManifest)
	if !ok {
		return nil, nil
	}
	pkg := "java/" + chosen.manifest
	plan := candidate{
		Package:      pkg,
		Distribution: chosen.distribution,
		Elevation:    ElevationNone,
		Args:         []string{"scoop", "install", pkg},
	}
	if hasManifest == nil {
		plan.Repository = &Repository{
			Name: "Scoop java bucket",
			URL:  scoopJavaBucketURL,
			Steps: []Step{{
				Args:      []string{"scoop", "bucket", "add", "java"},
				Elevation: ElevationNone,
			}},
		}
	}
	return []candidate{plan}, nil
}

// scoopPick returns the manifest that the java bucket installs req. A nil
// hasManifest means the bucket is absent, so every manifest name is trusted.
func scoopPick(req Request, hasManifest func(string) bool) (scoopCandidate, bool) {
	for _, candidate := range scoopCandidatesFor(req) {
		if hasManifest == nil || hasManifest(candidate.manifest) {
			return candidate, true
		}
	}
	return scoopCandidate{}, false
}

func sdkmanCandidates(ctx context.Context, host *Host, req Request) ([]candidate, error) {
	home, ok := sdkmanHome()
	if !ok {
		return nil, nil
	}
	initScript := filepath.Join(home, "bin", "sdkman-init.sh")
	if _, err := os.Stat(initScript); err != nil {
		return nil, nil
	}
	platform, ok := sdkmanPlatform(host.goos, host.goarch)
	if !ok {
		return nil, nil
	}
	versions, err := sdkmanVersions(ctx, host, platform)
	if err != nil {
		return nil, err
	}
	id, distribution, ok := sdkmanPick(versions, req)
	if !ok {
		return nil, nil
	}
	return []candidate{{
		Package:      id,
		Distribution: distribution,
		Elevation:    ElevationNone,
		Args: []string{
			"bash",
			"-c",
			"source " + shell.Quote(initScript) +
				" && sdk install java " + shell.Quote(id),
		},
	}}, nil
}

func sdkmanOwnsJava(_ context.Context, _ *Host) bool {
	home, ok := sdkmanHome()
	if !ok {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(home, "candidates", "java"))
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.Name() != "current" {
			return true
		}
	}
	return false
}

// sdkmanHome returns the SDKMAN directory. It is unavailable when neither
// SDKMAN_DIR nor the home directory names one.
func sdkmanHome() (string, bool) {
	if dir := os.Getenv("SDKMAN_DIR"); dir != "" {
		return dir, true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(home, ".sdkman"), true
}

// sdkmanPlatform returns the SDKMAN platform segment for this host.
func sdkmanPlatform(goos, goarch string) (string, bool) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "darwinarm64", true
	case "darwin/amd64":
		return "darwinx64", true
	case "linux/amd64":
		return "linuxx64", true
	case "linux/arm64":
		return "linuxarm64", true
	default:
		return "", false
	}
}

func sdkmanVersions(
	ctx context.Context,
	host *Host,
	platform string,
) ([]string, error) {
	data, err := host.fetchMetadata(
		ctx,
		"https://api.sdkman.io/2/candidates/java/"+platform+"/versions/all",
		time.Hour,
	)
	if err != nil {
		return nil, err
	}
	return strings.Split(string(data), ","), nil
}

// sdkmanPick returns the newest plain candidate for the request. A candidate
// is plain when it is exactly a version and one vendor suffix.
func sdkmanPick(versions []string, req Request) (string, java.Distribution, bool) {
	wanted := req.Distribution
	if wanted == java.DistributionAny {
		wanted = java.DistributionTemurin
	}
	best := ""
	bestVersion := []int(nil)
	for _, raw := range versions {
		id := strings.TrimSpace(raw)
		version, vendor, ok := sdkmanSplit(id)
		if !ok {
			continue
		}
		distribution, ok := sdkmanVendors[vendor]
		if !ok || distribution != wanted {
			continue
		}
		numbers := sdkmanNumbers(version)
		if len(numbers) == 0 || numbers[0] != req.Major {
			continue
		}
		if best == "" || sdkmanCompareVersions(numbers, bestVersion) > 0 {
			best = id
			bestVersion = numbers
		}
	}
	return best, wanted, best != ""
}

// sdkmanSplit discards variant builds, which carry a second dash or a variant
// tag in the version.
func sdkmanSplit(id string) (string, string, bool) {
	if strings.Count(id, "-") != 1 {
		return "", "", false
	}
	version, vendor, ok := strings.Cut(id, "-")
	if !ok || version == "" || vendor == "" {
		return "", "", false
	}
	if strings.Contains(version, "fx") || strings.Contains(version, "crac") {
		return "", "", false
	}
	return version, vendor, true
}

func sdkmanNumbers(version string) []int {
	fields := strings.FieldsFunc(version, func(r rune) bool {
		return r < '0' || r > '9'
	})
	numbers := make([]int, 0, len(fields))
	for _, field := range fields {
		number, err := strconv.Atoi(field)
		if err != nil {
			continue
		}
		numbers = append(numbers, number)
	}
	return numbers
}

func sdkmanCompareVersions(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if result := cmp.Compare(a[i], b[i]); result != 0 {
			return result
		}
	}
	return cmp.Compare(len(a), len(b))
}

// sdkmanVendors maps the vendor suffix of an SDKMAN candidate identifier to the
// build it names. SDKMAN has no vendor suffix for the remaining distributions.
var sdkmanVendors = map[string]java.Distribution{
	"tem":     java.DistributionTemurin,
	"zulu":    java.DistributionZulu,
	"amzn":    java.DistributionCorretto,
	"librca":  java.DistributionLiberica,
	"ms":      java.DistributionMicrosoft,
	"oracle":  java.DistributionOracle,
	"open":    java.DistributionOracleOpenJDK,
	"graalce": java.DistributionGraalVMCommunity,
	"graal":   java.DistributionGraalVM,
	"sem":     java.DistributionSemeru,
	"sapmchn": java.DistributionSapMachine,
	"kona":    java.DistributionKona,
	"jbr":     java.DistributionJetBrains,
}

func miseCandidates(ctx context.Context, host *Host, req Request) ([]candidate, error) {
	prefix, distribution, ok := miseVendor(req.Distribution)
	if !ok {
		return nil, nil
	}
	spec := prefix + "-" + strconv.Itoa(req.Major)
	output, err := miseCommand(ctx, host, "ls-remote", "java", spec)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(output) == "" {
		return nil, nil
	}
	pkg := "java@" + spec
	return []candidate{{
		Package:      pkg,
		Distribution: distribution,
		Elevation:    ElevationNone,
		Args:         []string{"mise", "install", pkg},
	}}, nil
}

// miseVendor returns the vendor prefix for dist. The unspecified distribution
// installs Temurin, the mise java default.
func miseVendor(dist java.Distribution) (string, java.Distribution, bool) {
	if dist == java.DistributionAny {
		return "temurin", java.DistributionTemurin, true
	}
	prefix, ok := miseVendors[dist]
	return prefix, dist, ok
}

func miseOwnsJava(_ context.Context, _ *Host) bool {
	dir := miseDataDir()
	if dir == "" {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(dir, "installs", "java"))
	return err == nil && len(entries) > 0
}

func miseDataDir() string {
	if dir := os.Getenv("MISE_DATA_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "mise")
}

// miseCommand runs a read-only mise query with a bounded wait.
func miseCommand(
	ctx context.Context,
	host *Host,
	args ...string,
) (string, error) {
	output, err := host.probe(ctx, 20*time.Second, nil, "mise", args...)
	return string(output), err
}

var miseVendors = map[java.Distribution]string{
	java.DistributionTemurin:          "temurin",
	java.DistributionZulu:             "zulu",
	java.DistributionCorretto:         "corretto",
	java.DistributionLiberica:         "liberica",
	java.DistributionMicrosoft:        "microsoft",
	java.DistributionOracle:           "oracle",
	java.DistributionOracleOpenJDK:    "openjdk",
	java.DistributionGraalVM:          "oracle-graalvm",
	java.DistributionGraalVMCommunity: "graalvm-community",
	java.DistributionSemeru:           "semeru",
	java.DistributionSapMachine:       "sapmachine",
	java.DistributionDragonwell:       "dragonwell",
	java.DistributionKona:             "kona",
	java.DistributionRedHat:           "redhat",
	java.DistributionJetBrains:        "jetbrains",
}

func asdfCandidates(ctx context.Context, host *Host, req Request) ([]candidate, error) {
	plugins, err := asdfCommand(ctx, host, "plugin", "list")
	if err != nil {
		return nil, err
	}
	if !asdfHasJavaPlugin(plugins) {
		return nil, nil
	}
	prefix, distribution, ok := asdfVendor(req.Distribution)
	if !ok {
		return nil, nil
	}
	spec := prefix + "-" + strconv.Itoa(req.Major)
	versions, err := asdfCommand(ctx, host, "list", "all", "java", spec)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(versions) == "" {
		return nil, nil
	}
	return []candidate{{
		Package:      "java@" + spec,
		Distribution: distribution,
		Elevation:    ElevationNone,
		Args:         []string{"asdf", "install", "java", "latest:" + spec},
	}}, nil
}

// asdfVendor returns the vendor prefix for dist. The unspecified distribution
// installs Temurin, the plugin's default build.
func asdfVendor(dist java.Distribution) (string, java.Distribution, bool) {
	if dist == java.DistributionAny {
		return "temurin", java.DistributionTemurin, true
	}
	prefix, ok := asdfVendors[dist]
	return prefix, dist, ok
}

func asdfOwnsJava(_ context.Context, _ *Host) bool {
	dir := asdfDataDir()
	if dir == "" {
		return false
	}
	entries, err := os.ReadDir(filepath.Join(dir, "installs", "java"))
	return err == nil && len(entries) > 0
}

func asdfDataDir() string {
	if dir := os.Getenv("ASDF_DATA_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".asdf")
}

// asdfHasJavaPlugin reports whether the java plugin is installed. asdf prints
// one plugin name per line.
func asdfHasJavaPlugin(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "java" {
			return true
		}
	}
	return false
}

// asdfCommand runs a read-only asdf query with a bounded wait.
func asdfCommand(
	ctx context.Context,
	host *Host,
	args ...string,
) (string, error) {
	output, err := host.probe(ctx, 20*time.Second, nil, "asdf", args...)
	return string(output), err
}

var asdfVendors = map[java.Distribution]string{
	java.DistributionTemurin:          "temurin",
	java.DistributionZulu:             "zulu",
	java.DistributionCorretto:         "corretto",
	java.DistributionLiberica:         "liberica",
	java.DistributionMicrosoft:        "microsoft",
	java.DistributionOracle:           "oracle",
	java.DistributionOracleOpenJDK:    "openjdk",
	java.DistributionGraalVM:          "oracle-graalvm",
	java.DistributionGraalVMCommunity: "graalvm-community",
	java.DistributionSemeru:           "semeru-openj9",
	java.DistributionSapMachine:       "sapmachine",
	java.DistributionDragonwell:       "dragonwell",
	java.DistributionKona:             "kona",
	java.DistributionJetBrains:        "jetbrains",
}

func brewCandidates(ctx context.Context, host *Host, req Request) ([]candidate, error) {
	if host.isRoot() {
		return nil, nil
	}
	if req.Distribution == java.DistributionAny {
		token, ok := homebrewFormula(ctx, host, req.Major)
		if !ok {
			return nil, nil
		}
		return []candidate{{
			Package:      token,
			Distribution: java.DistributionAny,
			Elevation:    ElevationNone,
			Args:         []string{"brew", "install", token},
		}}, nil
	}
	if host.goos != "darwin" {
		return nil, nil
	}
	base, ok := homebrewCasks[req.Distribution]
	if !ok {
		return nil, nil
	}
	token, ok := homebrewCask(ctx, host, base, req.Major)
	if !ok {
		return nil, nil
	}
	return []candidate{{
		Package:      token,
		Distribution: req.Distribution,
		Elevation:    ElevationSelf,
		Args:         []string{"brew", "install", "--cask", token},
	}}, nil
}

// homebrewCasks maps a branded distribution to the base token of its macOS
// cask. Homebrew publishes no cask for the remaining distributions.
var homebrewCasks = map[java.Distribution]string{
	java.DistributionTemurin:    "temurin",
	java.DistributionZulu:       "zulu",
	java.DistributionCorretto:   "corretto",
	java.DistributionMicrosoft:  "microsoft-openjdk",
	java.DistributionOracle:     "oracle-jdk",
	java.DistributionGraalVM:    "graalvm-jdk",
	java.DistributionSapMachine: "sapmachine-jdk",
	java.DistributionSemeru:     "semeru-jdk-open",
}

func brewOwnsJava(ctx context.Context, host *Host) bool {
	if host.isRoot() {
		return false
	}
	formulae, err := homebrewList(ctx, host, "--formula")
	if err == nil {
		for _, token := range strings.Fields(formulae) {
			if strings.HasPrefix(token, "openjdk") {
				return true
			}
		}
	}
	casks, err := homebrewList(ctx, host, "--cask")
	if err != nil {
		return false
	}
	for _, token := range strings.Fields(casks) {
		if homebrewJavaCask(token) {
			return true
		}
	}
	return false
}

// homebrewFormula returns the formula that installs the requested major. The
// versioned formula is preferred; the unversioned openjdk formula qualifies
// only when its current major matches.
func homebrewFormula(ctx context.Context, host *Host, major int) (string, bool) {
	token := "openjdk@" + strconv.Itoa(major)
	if version, ok := homebrewBottledFormulaVersion(ctx, host, token); ok && homebrewMajor(version) == major {
		return token, true
	}
	version, ok := homebrewBottledFormulaVersion(ctx, host, "openjdk")
	if !ok || homebrewMajor(version) != major {
		return "", false
	}
	return "openjdk", true
}

// homebrewCask returns the cask that installs the requested major. A versioned
// cask is preferred; the base cask qualifies only when its current major
// matches.
func homebrewCask(ctx context.Context, host *Host, base string, major int) (string, bool) {
	for _, token := range []string{base + "@" + strconv.Itoa(major), base} {
		version, ok := homebrewCaskVersion(ctx, host, token)
		if ok && homebrewMajor(version) == major {
			return token, true
		}
	}
	return "", false
}

// homebrewBottledFormulaVersion returns the stable version of a formula that
// has a bottle. A formula without one compiles the JDK from source, which
// takes long and is not a native install.
func homebrewBottledFormulaVersion(ctx context.Context, host *Host, token string) (string, bool) {
	output, err := homebrewInfo(ctx, host, "--formula", token)
	if err != nil {
		if ctx.Err() == nil {
			host.logger.Debug("homebrew formula info unavailable", "formula", token, "reason", err)
		}
		return "", false
	}
	var info struct {
		Formulae []struct {
			Versions struct {
				Stable string `json:"stable"`
			} `json:"versions"`
			Bottle struct {
				Stable struct {
					Files map[string]jsontext.Value `json:"files"`
				} `json:"stable"`
			} `json:"bottle"`
		} `json:"formulae"`
	}
	if err := json.Unmarshal(output, &info); err != nil || len(info.Formulae) == 0 {
		return "", false
	}
	formula := info.Formulae[0]
	if len(formula.Bottle.Stable.Files) == 0 {
		host.logger.Debug(
			"homebrew formula skipped",
			"formula", token,
			"reason", "no bottle, so it would build from source",
		)
		return "", false
	}
	return formula.Versions.Stable, true
}

func homebrewCaskVersion(ctx context.Context, host *Host, token string) (string, bool) {
	output, err := homebrewInfo(ctx, host, "--cask", token)
	if err != nil {
		if ctx.Err() == nil {
			host.logger.Debug("homebrew cask info unavailable", "cask", token, "reason", err)
		}
		return "", false
	}
	var info struct {
		Casks []struct {
			Version string `json:"version"`
		} `json:"casks"`
	}
	if err := json.Unmarshal(output, &info); err != nil || len(info.Casks) == 0 {
		return "", false
	}
	return info.Casks[0].Version, true
}

// homebrewInfo reads local Homebrew metadata without updating taps.
func homebrewInfo(ctx context.Context, host *Host, kind, token string) ([]byte, error) {
	environment := append(os.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1")
	return host.probe(ctx, 30*time.Second, environment, "brew", "info", "--json=v2", kind, token)
}

func homebrewList(ctx context.Context, host *Host, kind string) (string, error) {
	output, err := host.probe(ctx, 20*time.Second, nil, "brew", "list", kind)
	return string(output), err
}

// homebrewMajor returns the leading major of a formula or cask version, which
// may carry a revision after a comma. Java 8 builds use the legacy 1.8 scheme.
func homebrewMajor(version string) int {
	version = strings.TrimPrefix(version, "1.")
	end := 0
	for end < len(version) && version[end] >= '0' && version[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	major, err := strconv.Atoi(version[:end])
	if err != nil {
		return 0
	}
	return major
}

func homebrewJavaCask(token string) bool {
	for _, base := range []string{
		"temurin",
		"zulu",
		"corretto",
		"microsoft-openjdk",
		"oracle-jdk",
		"graalvm-jdk",
		"sapmachine-jdk",
		"semeru-jdk-open",
	} {
		if token == base || strings.HasPrefix(token, base+"@") {
			return true
		}
	}
	return false
}

func scoopOwnsJava(_ context.Context, host *Host) bool {
	if host.goos != "windows" {
		return false
	}
	root := scoopRoot()
	if root == "" {
		return false
	}
	matches, err := filepath.Glob(
		filepath.Join(root, "apps", "*", "current", "bin", "java.exe"),
	)
	return err == nil && len(matches) > 0
}

// scoopJavaBucketURL is the repository that serves the java bucket.
const scoopJavaBucketURL = "https://github.com/ScoopInstaller/Java"

// scoopJavaPackage describes the manifests of one distribution in the java
// bucket. The formats carry one %d directive for the major. An empty format
// marks a build the bucket does not package.
type scoopJavaPackage struct {
	distribution java.Distribution
	jreFormat    string
	jdkFormat    string
	jreMajors    []int
	jdkMajors    []int
}

// scoopJavaPackages lists the java bucket manifests that exist for each
// distribution.
var scoopJavaPackages = []scoopJavaPackage{
	{
		distribution: java.DistributionTemurin,
		jreFormat:    "temurin%d-jre",
		jdkFormat:    "temurin%d-jdk",
		jreMajors:    []int{8, 11, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26},
		jdkMajors:    []int{8, 11, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26},
	},
	{
		distribution: java.DistributionZulu,
		jreFormat:    "zulu%d-jre",
		jdkFormat:    "zulu%d-jdk",
		jreMajors:    []int{8, 11, 12, 13, 14, 15, 16, 17, 21, 22},
		jdkMajors:    []int{7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 21, 22, 25},
	},
	{
		distribution: java.DistributionCorretto,
		jreFormat:    "corretto%d-jre",
		jdkFormat:    "corretto%d-jdk",
		jreMajors:    []int{8},
		jdkMajors:    []int{8, 11, 15, 16, 17, 18, 19, 20, 21, 22, 23, 25},
	},
	{
		distribution: java.DistributionLiberica,
		jreFormat:    "liberica%d-jre",
		jdkFormat:    "liberica%d-jdk",
		jreMajors:    []int{8, 11, 13, 14, 15, 16, 17, 21, 25},
		jdkMajors:    []int{8, 11, 12, 13, 14, 15, 16, 17, 21, 25},
	},
	{
		distribution: java.DistributionMicrosoft,
		jdkFormat:    "microsoft%d-jdk",
		jdkMajors:    []int{11, 16, 17, 21},
	},
	{
		distribution: java.DistributionSapMachine,
		jreFormat:    "sapmachine%d-jre",
		jdkFormat:    "sapmachine%d-jdk",
		jreMajors:    []int{11, 12, 13, 14, 15, 16, 17, 18},
		jdkMajors:    []int{11, 12, 13, 14, 15, 16, 17, 18},
	},
	{
		distribution: java.DistributionSemeru,
		jreFormat:    "semeru%d-jre",
		jdkFormat:    "semeru%d-jdk",
		jreMajors:    []int{8, 11, 16, 17, 18, 19, 20, 21, 22, 23},
		jdkMajors:    []int{8, 11, 16, 17, 18, 19, 20, 21, 22, 23},
	},
	{
		distribution: java.DistributionGraalVM,
		jdkFormat:    "graalvm-oracle-%djdk",
		jdkMajors:    []int{17, 20, 21, 22, 23, 24, 25},
	},
	{
		distribution: java.DistributionGraalVMCommunity,
		jdkFormat:    "graalvm%d-jdk",
		jdkMajors:    []int{17, 20, 21, 22, 23, 24, 25},
	},
	{
		distribution: java.DistributionDragonwell,
		jdkFormat:    "dragonwell%d-jdk",
		jdkMajors:    []int{8, 11, 17, 21},
	},
	{
		distribution: java.DistributionRedHat,
		jreFormat:    "openjdk%d-redhat-jre",
		jdkFormat:    "openjdk%d-redhat",
		jreMajors:    []int{8},
		jdkMajors:    []int{8},
	},
	{
		distribution: java.DistributionJetBrains,
		jdkFormat:    "intellij-jbr%d",
		jdkMajors:    []int{11, 17, 21, 25},
	},
}

// scoopOpenJDKManifestMajors lists the majors with an unbranded openjdk
// manifest. The bucket serves the manifest as openjdk<major>.
var scoopOpenJDKManifestMajors = []int{
	9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27,
}

// scoopCandidate is one manifest that can satisfy a request.
type scoopCandidate struct {
	manifest     string
	distribution java.Distribution
}

// scoopCandidatesFor lists the manifests that can install req, preferred
// first. A request for any build prefers Temurin and falls back to the
// unbranded openjdk manifest.
func scoopCandidatesFor(req Request) []scoopCandidate {
	distribution := req.Distribution
	if distribution == java.DistributionAny {
		distribution = java.DistributionTemurin
	}
	var candidates []scoopCandidate
	for _, pkg := range scoopJavaPackages {
		if pkg.distribution == distribution {
			candidates = append(
				candidates,
				scoopPackageCandidates(pkg, req.Major)...,
			)
			break
		}
	}
	if req.Distribution == java.DistributionAny &&
		slices.Contains(scoopOpenJDKManifestMajors, req.Major) {
		candidates = append(candidates, scoopCandidate{
			manifest:     fmt.Sprintf("openjdk%d", req.Major),
			distribution: java.DistributionAny,
		})
	}
	return candidates
}

// scoopPackageCandidates returns the JRE manifest before the JDK manifest.
func scoopPackageCandidates(pkg scoopJavaPackage, major int) []scoopCandidate {
	var candidates []scoopCandidate
	if pkg.jreFormat != "" && slices.Contains(pkg.jreMajors, major) {
		candidates = append(candidates, scoopCandidate{
			manifest:     fmt.Sprintf(pkg.jreFormat, major),
			distribution: pkg.distribution,
		})
	}
	if pkg.jdkFormat != "" && slices.Contains(pkg.jdkMajors, major) {
		candidates = append(candidates, scoopCandidate{
			manifest:     fmt.Sprintf(pkg.jdkFormat, major),
			distribution: pkg.distribution,
		})
	}
	return candidates
}

// scoopJavaBucket returns a manifest check for the installed java bucket. A
// nil check means the bucket is absent.
func scoopJavaBucket(ctx context.Context, host *Host) (func(string) bool, error) {
	output, err := host.probe(
		ctx,
		probeTimeout,
		nil,
		"cmd.exe",
		"/d",
		"/s",
		"/c",
		"scoop bucket list",
	)
	if err != nil {
		return nil, fmt.Errorf("list scoop buckets: %w", err)
	}
	if !scoopHasBucket(string(output), "java") {
		return nil, nil
	}
	root := scoopRoot()
	if root == "" {
		return nil, nil
	}
	dir := filepath.Join(root, "buckets", "java", "bucket")
	return func(manifest string) bool {
		info, err := os.Stat(filepath.Join(dir, manifest+".json"))
		return err == nil && info.Mode().IsRegular()
	}, nil
}

// scoopHasBucket reports whether the bucket list output names bucket. The
// first column of each row is the bucket name.
func scoopHasBucket(output, bucket string) bool {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == bucket {
			return true
		}
	}
	return false
}

// scoopRoot returns the scoop installation directory.
func scoopRoot() string {
	if root := os.Getenv("SCOOP"); root != "" {
		return root
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "scoop")
}

// wingetJavaPackage describes the package identifiers of one distribution.
// The formats carry one %d directive for the major. An empty format marks a
// build that winget does not package.
type wingetJavaPackage struct {
	distribution java.Distribution
	jreFormat    string
	jdkFormat    string
	jreMajors    []int
	jdkMajors    []int
}

// wingetJavaPackages lists the package identifiers that exist for each
// distribution.
var wingetJavaPackages = []wingetJavaPackage{
	{
		distribution: java.DistributionTemurin,
		jreFormat:    "EclipseAdoptium.Temurin.%d.JRE",
		jdkFormat:    "EclipseAdoptium.Temurin.%d.JDK",
		jreMajors:    []int{8, 11, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26},
		jdkMajors:    []int{8, 11, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26},
	},
	{
		distribution: java.DistributionZulu,
		jreFormat:    "Azul.Zulu.%d.JRE",
		jdkFormat:    "Azul.Zulu.%d.JDK",
		jreMajors:    []int{7, 8, 9, 11, 12, 13, 15, 16, 17, 18, 21, 25},
		jdkMajors: []int{
			6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22,
			23, 24, 25, 26, 27,
		},
	},
	{
		distribution: java.DistributionCorretto,
		jreFormat:    "Amazon.Corretto.%d.JRE",
		jdkFormat:    "Amazon.Corretto.%d.JDK",
		jreMajors:    []int{8},
		jdkMajors: []int{
			8, 11, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27,
		},
	},
	{
		distribution: java.DistributionLiberica,
		jreFormat:    "BellSoft.LibericaJRE.%d",
		jdkFormat:    "BellSoft.LibericaJDK.%d",
		jreMajors: []int{
			8, 11, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26,
		},
		jdkMajors: []int{
			8, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25,
			26,
		},
	},
	{
		distribution: java.DistributionMicrosoft,
		jdkFormat:    "Microsoft.OpenJDK.%d",
		jdkMajors:    []int{11, 16, 17, 21, 25},
	},
	{
		distribution: java.DistributionOracle,
		jdkFormat:    "Oracle.JDK.%d",
		jdkMajors: []int{
			17, 18, 19, 20, 21, 22, 23, 24, 25, 26,
		},
	},
	{
		distribution: java.DistributionSapMachine,
		jreFormat:    "SAP.SapMachine.%d.JRE",
		jdkFormat:    "SAP.SapMachine.%d.JDK",
		jreMajors:    []int{11, 17, 21, 22, 23, 24, 25, 26, 27},
		jdkMajors:    []int{11, 17, 21, 22, 23, 24, 25, 26, 27},
	},
	{
		distribution: java.DistributionSemeru,
		jreFormat:    "IBM.Semeru.%d.JRE",
		jdkFormat:    "IBM.Semeru.%d.JDK",
		jreMajors: []int{
			8, 11, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27,
		},
		jdkMajors: []int{
			8, 11, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27,
		},
	},
}
