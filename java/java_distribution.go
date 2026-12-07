// Package java names the branded Java builds that a server may require. It
// is vocabulary only; runtime selection lives in package javaruntime.
package java

import (
	"slices"
	"strings"
)

// Distribution identifies a branded Java build by its foojay name. The
// unspecified distribution accepts any build, including unbranded ones.
type Distribution string

const (
	DistributionAny Distribution = ""

	DistributionTemurin          Distribution = "temurin"
	DistributionZulu             Distribution = "zulu"
	DistributionCorretto         Distribution = "corretto"
	DistributionLiberica         Distribution = "liberica"
	DistributionMicrosoft        Distribution = "microsoft"
	DistributionOracle           Distribution = "oracle"
	DistributionOracleOpenJDK    Distribution = "oracle_open_jdk"
	DistributionGraalVM          Distribution = "graalvm"
	DistributionGraalVMCommunity Distribution = "graalvm_community"
	DistributionSemeru           Distribution = "semeru"
	DistributionSapMachine       Distribution = "sap_machine"
	DistributionDragonwell       Distribution = "dragonwell"
	DistributionKona             Distribution = "kona"
	DistributionRedHat           Distribution = "redhat"
	DistributionJetBrains        Distribution = "jetbrains"
)

// Distributions lists every distribution a requirement may name.
var Distributions = []Distribution{
	DistributionTemurin,
	DistributionZulu,
	DistributionCorretto,
	DistributionLiberica,
	DistributionMicrosoft,
	DistributionOracle,
	DistributionOracleOpenJDK,
	DistributionGraalVM,
	DistributionGraalVMCommunity,
	DistributionSemeru,
	DistributionSapMachine,
	DistributionDragonwell,
	DistributionKona,
	DistributionRedHat,
	DistributionJetBrains,
}

var distributionTitles = map[Distribution]string{
	DistributionAny:              "Any",
	DistributionTemurin:          "Eclipse Temurin",
	DistributionZulu:             "Azul Zulu",
	DistributionCorretto:         "Amazon Corretto",
	DistributionLiberica:         "BellSoft Liberica",
	DistributionMicrosoft:        "Microsoft Build of OpenJDK",
	DistributionOracle:           "Oracle JDK",
	DistributionOracleOpenJDK:    "Oracle OpenJDK",
	DistributionGraalVM:          "Oracle GraalVM",
	DistributionGraalVMCommunity: "GraalVM Community",
	DistributionSemeru:           "IBM Semeru",
	DistributionSapMachine:       "SapMachine",
	DistributionDragonwell:       "Alibaba Dragonwell",
	DistributionKona:             "Tencent Kona",
	DistributionRedHat:           "Red Hat build of OpenJDK",
	DistributionJetBrains:        "JetBrains Runtime",
}

// String returns the persisted key; the unspecified distribution renders "any".
func (d Distribution) String() string {
	if d == DistributionAny {
		return "any"
	}
	return string(d)
}

// Title returns the human-facing distribution name.
func (d Distribution) Title() string {
	if title, ok := distributionTitles[d]; ok {
		return title
	}
	return string(d)
}

// Accepts reports whether a build of distribution actual satisfies d.
func (d Distribution) Accepts(actual Distribution) bool {
	return d == DistributionAny || d == actual
}

// ParseDistribution maps a key to its typed value. Keys are case-insensitive;
// "any" or "" mean the unspecified distribution.
func ParseDistribution(s string) (Distribution, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "any" {
		return DistributionAny, true
	}
	d := Distribution(s)
	if slices.Contains(Distributions, d) {
		return d, true
	}
	return DistributionAny, false
}
