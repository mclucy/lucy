package toolchain

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/mclucy/lucy/java"
)

// releaseProperties reads the release file; a missing or non-regular file
// yields an empty map so a FIFO cannot block a probe.
func releaseProperties(home string) map[string]string {
	properties := make(map[string]string)
	path := filepath.Join(home, "release")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return properties
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return properties
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if key = strings.TrimSpace(key); key != "" {
			properties[key] = strings.Trim(strings.TrimSpace(value), `"`)
		}
	}
	return properties
}

// distributionFromRelease maps IMPLEMENTOR to a distribution. An unknown vendor
// is unbranded; Oracle builds need extra keys to tell their three apart.
func distributionFromRelease(properties map[string]string) java.Distribution {
	implementor := properties["IMPLEMENTOR"]
	if distribution, ok := implementorDistributions[implementor]; ok {
		return distribution
	}
	if implementor != "Oracle Corporation" {
		return java.DistributionAny
	}
	switch {
	case properties["GRAALVM_VERSION"] != "":
		return java.DistributionGraalVM
	case properties["BUILD_TYPE"] == "commercial":
		return java.DistributionOracle
	default:
		return java.DistributionOracleOpenJDK
	}
}

// implementorDistributions maps the IMPLEMENTOR values of known vendors. Oracle
// GraalVM reports Oracle Corporation, so it is handled by key instead.
var implementorDistributions = map[string]java.Distribution{
	"Eclipse Adoptium":   java.DistributionTemurin,
	"Azul Systems, Inc.": java.DistributionZulu,
	"Amazon.com Inc.":    java.DistributionCorretto,
	"BellSoft":           java.DistributionLiberica,
	"Microsoft":          java.DistributionMicrosoft,
	"GraalVM Community":  java.DistributionGraalVMCommunity,
	"IBM Corporation":    java.DistributionSemeru,
	"SAP SE":             java.DistributionSapMachine,
	"Alibaba":            java.DistributionDragonwell,
	"Tencent":            java.DistributionKona,
	"Red Hat, Inc.":      java.DistributionRedHat,
	"JetBrains s.r.o.":   java.DistributionJetBrains,
}
