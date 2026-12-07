package document

import (
	"encoding/json/jsontext"
	"fmt"
	"strconv"
	"strings"

	"github.com/mclucy/lucy/internal/union"
	"github.com/mclucy/lucy/java"
	"go.yaml.in/yaml/v4"
)

const MinimumJava = 8

//sumtype:decl
type JavaPolicy interface{ isJavaPolicy() }

type (
	JavaAuto  struct{}
	JavaMajor struct {
		Major int `json:"major"`
	}
)

type JavaBranded struct {
	Major        int               `json:"major,omitzero"`
	Distribution java.Distribution `json:"distribution"`
}

func (JavaAuto) isJavaPolicy()    {}
func (JavaMajor) isJavaPolicy()   {}
func (JavaBranded) isJavaPolicy() {}

var javaPolicies = union.New(
	union.Variant[JavaPolicy]{Kind: "auto", Zero: JavaAuto{}},
	union.Variant[JavaPolicy]{Kind: "major", Zero: JavaMajor{}},
	union.Variant[JavaPolicy]{Kind: "branded", Zero: JavaBranded{}},
)

// JavaSelection encodes a Java policy. Its zero value follows the advisory.
type JavaSelection struct{ policy JavaPolicy }

func SelectJava(major int, distribution java.Distribution) JavaSelection {
	switch {
	case distribution != java.DistributionAny:
		return JavaSelection{JavaBranded{Major: major, Distribution: distribution}}
	case major != 0:
		return JavaSelection{JavaMajor{Major: major}}
	default:
		return JavaSelection{}
	}
}

func (j JavaSelection) Policy() JavaPolicy {
	if j.policy == nil {
		return JavaAuto{}
	}
	return j.policy
}

func (j JavaSelection) Major() int {
	switch policy := j.Policy().(type) {
	case JavaAuto:
		return 0
	case JavaMajor:
		return policy.Major
	case JavaBranded:
		return policy.Major
	}
	return 0
}

func (j JavaSelection) Distribution() java.Distribution {
	if policy, ok := j.Policy().(JavaBranded); ok {
		return policy.Distribution
	}
	return java.DistributionAny
}

func (j JavaSelection) IsZero() bool {
	_, auto := j.Policy().(JavaAuto)
	return auto
}

func (j JavaSelection) MarshalJSONTo(enc *jsontext.Encoder) error {
	return javaPolicies.Marshal(enc, j.Policy())
}

func (j *JavaSelection) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if err := javaPolicies.Unmarshal(dec, &j.policy); err != nil {
		return err
	}
	return j.normalize()
}

type javaYAML struct {
	Version      int               `yaml:"version,omitempty"`
	Distribution java.Distribution `yaml:"distribution,omitempty"`
}

// UnmarshalYAML accepts a major version or "auto" as a scalar, or a mapping
// with version and distribution keys.
func (j *JavaSelection) UnmarshalYAML(n *yaml.Node) error {
	var major int
	var distribution java.Distribution
	switch n.Kind {
	case yaml.ScalarNode:
		value, err := ParseJavaMajor(n.Value)
		if err != nil {
			return fmt.Errorf("server.java: %w", err)
		}
		major = value
	case yaml.MappingNode:
		for i := 0; i < len(n.Content); i += 2 {
			key, value := n.Content[i].Value, n.Content[i+1]
			if value.Kind != yaml.ScalarNode {
				return fmt.Errorf("server.java.%s must be a scalar", key)
			}
			switch key {
			case "version":
				parsed, err := ParseJavaMajor(value.Value)
				if err != nil {
					return fmt.Errorf("server.java.version: %w", err)
				}
				major = parsed
			case "distribution":
				parsed, err := ParseJavaDistribution(value.Value)
				if err != nil {
					return fmt.Errorf("server.java.distribution: %w", err)
				}
				distribution = parsed
			default:
				return fmt.Errorf("unknown server.java field %q", key)
			}
		}
	case yaml.DocumentNode, yaml.SequenceNode, yaml.AliasNode, yaml.StreamNode:
		return fmt.Errorf("server.java must be a Java major version, auto, or an object")
	default:
		return fmt.Errorf("server.java must be a Java major version, auto, or an object")
	}
	*j = SelectJava(major, distribution)
	return nil
}

func (j JavaSelection) MarshalYAML() (any, error) {
	switch policy := j.Policy().(type) {
	case JavaAuto:
		return "auto", nil
	case JavaMajor:
		return policy.Major, nil
	case JavaBranded:
		return javaYAML{Version: policy.Major, Distribution: policy.Distribution}, nil
	}
	return nil, fmt.Errorf("invalid Java policy %T", j.policy)
}

func ParseJavaDistribution(s string) (java.Distribution, error) {
	if strings.EqualFold(strings.TrimSpace(s), "auto") {
		return java.DistributionAny, nil
	}
	distribution, ok := java.ParseDistribution(s)
	if !ok {
		names := make([]string, len(java.Distributions))
		for i, known := range java.Distributions {
			names[i] = string(known)
		}
		return java.DistributionAny, fmt.Errorf(
			"unknown Java distribution %q; use one of %s",
			s,
			strings.Join(names, ", "),
		)
	}
	return distribution, nil
}

func ParseJavaMajor(s string) (int, error) {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "auto") {
		return 0, nil
	}
	version, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a Java major version or auto", s)
	}
	if version < MinimumJava {
		return 0, fmt.Errorf("major version must be %d or later, got %d", MinimumJava, version)
	}
	return version, nil
}

func (j *JavaSelection) normalize() error {
	major := j.Major()
	if major != 0 && major < MinimumJava {
		return fmt.Errorf("server.java.version must be %d or later", MinimumJava)
	}
	distribution, err := ParseJavaDistribution(string(j.Distribution()))
	if err != nil {
		return err
	}
	*j = SelectJava(major, distribution)
	return nil
}
