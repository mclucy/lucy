package document

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/mclucy/lucy/input"
	"github.com/mclucy/lucy/internal/union"
	"go.yaml.in/yaml/v4"
)

// TrackedFile declares accepted contents and a change policy, not an observed file state.
type TrackedFile struct {
	Path   string     `json:"path"`
	Policy FilePolicy `json:"policy"`
}

//sumtype:decl
type FilePolicy interface{ isFilePolicy() }

type Observed struct {
	Hash string `json:"hash,omitempty"`
}

type Immutable struct {
	Hash string `json:"hash"`
}

type Recoverable struct {
	Hash  string      `json:"hash"`
	URL   string      `json:"url"`
	Drift DriftPolicy `json:"drift"`
}

type DriftPolicy string

const (
	DriftAllowed DriftPolicy = "allow"
	DriftWarn    DriftPolicy = "warn"
)

func (Observed) isFilePolicy()    {}
func (Immutable) isFilePolicy()   {}
func (Recoverable) isFilePolicy() {}

var filePolicies = union.New(
	union.Variant[FilePolicy]{Kind: "observed", Zero: Observed{}},
	union.Variant[FilePolicy]{Kind: "immutable", Zero: Immutable{}},
	union.Variant[FilePolicy]{Kind: "recoverable", Zero: Recoverable{}},
)

func (f TrackedFile) Hash() string {
	switch p := f.Policy.(type) {
	case Observed:
		return p.Hash
	case Immutable:
		return p.Hash
	case Recoverable:
		return p.Hash
	case nil:
		return ""
	}
	return ""
}

func (f TrackedFile) Immutable() bool {
	switch p := f.Policy.(type) {
	case Immutable:
		return true
	case Recoverable:
		return p.Drift == DriftWarn
	case Observed, nil:
		return false
	}
	return false
}

func (f TrackedFile) RecoverURL() string {
	if p, ok := f.Policy.(Recoverable); ok {
		return p.URL
	}
	return ""
}

func (f TrackedFile) validatePolicy() error {
	switch f.Policy.(type) {
	case nil, Observed, Immutable, Recoverable:
		return nil
	}
	return fmt.Errorf("unsupported policy %T for %s", f.Policy, f.Path)
}

func (f *TrackedFile) AcceptHash(hash string) {
	switch p := f.Policy.(type) {
	case Immutable:
		f.Policy = Immutable{Hash: hash}
	case Recoverable:
		p.Hash = hash
		f.Policy = p
	case Observed, nil:
		f.Policy = Observed{Hash: hash}
	}
}

func (f *TrackedFile) LockDigest(hash string) {
	if p, ok := f.Policy.(Recoverable); ok {
		p.Hash, p.Drift = hash, DriftWarn
		f.Policy = p
		return
	}
	f.Policy = Immutable{Hash: hash}
}

func (f *TrackedFile) UnlockDigest() {
	if p, ok := f.Policy.(Recoverable); ok {
		p.Drift = DriftAllowed
		f.Policy = p
		return
	}
	f.Policy = Observed{Hash: f.Hash()}
}

type trackedFileJSON TrackedFile

func (f TrackedFile) MarshalJSONTo(enc *jsontext.Encoder) error {
	if f.Policy == nil {
		f.Policy = Observed{}
	}
	return json.MarshalEncode(enc, trackedFileJSON(f), json.WithMarshalers(filePolicies.Marshalers()))
}

func (f *TrackedFile) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	return json.UnmarshalDecode(dec, (*trackedFileJSON)(f), json.WithUnmarshalers(filePolicies.Unmarshalers()))
}

type trackedFileYAML struct {
	Path       string `yaml:"path"`
	Hash       string `yaml:"hash,omitempty"`
	Immutable  bool   `yaml:"immutable,omitempty"`
	RecoverURL string `yaml:"recover_url,omitempty"`
}

func (f TrackedFile) MarshalYAML() (any, error) {
	if err := f.validatePolicy(); err != nil {
		return nil, err
	}
	return trackedFileYAML{Path: f.Path, Hash: f.Hash(), Immutable: f.Immutable(), RecoverURL: f.RecoverURL()}, nil
}

func (f *TrackedFile) UnmarshalYAML(n *yaml.Node) error {
	if err := checkYAMLFields(n, "path", "hash", "immutable", "recover_url"); err != nil {
		return err
	}
	var wire trackedFileYAML
	if err := n.Decode(&wire); err != nil {
		return err
	}
	f.Path = wire.Path
	switch {
	case wire.RecoverURL != "":
		drift := DriftAllowed
		if wire.Immutable {
			drift = DriftWarn
		}
		f.Policy = Recoverable{Hash: wire.Hash, URL: wire.RecoverURL, Drift: drift}
	case wire.Immutable:
		f.Policy = Immutable{Hash: wire.Hash}
	default:
		f.Policy = Observed{Hash: wire.Hash}
	}
	return nil
}

// NormalizeTrackedFiles makes declaration order irrelevant to manifest fingerprints.
func NormalizeTrackedFiles(files []TrackedFile) error {
	seen := make(map[string]struct{}, len(files))
	for i := range files {
		file := &files[i]
		normalized, err := input.TrackedPath(file.Path)
		if err != nil {
			return err
		}
		file.Path = normalized
		key := strings.ToLower(normalized)
		if _, exists := seen[key]; exists {
			return fmt.Errorf("duplicate tracked path %q", normalized)
		}
		seen[key] = struct{}{}
		if file.Policy == nil {
			file.Policy = Observed{}
		}
		if err := file.validatePolicy(); err != nil {
			return err
		}
		hash := file.Hash()
		switch p := file.Policy.(type) {
		case Observed:
		case Immutable:
			if p.Hash == "" {
				return fmt.Errorf("immutable file %s requires an accepted hash", file.Path)
			}
		case Recoverable:
			if p.Hash == "" {
				return fmt.Errorf("recovery URL for %s requires an accepted hash", file.Path)
			}
			u, err := url.Parse(p.URL)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return fmt.Errorf("invalid recovery URL for %s", file.Path)
			}
			if p.Drift != DriftAllowed && p.Drift != DriftWarn {
				return fmt.Errorf("invalid drift policy for %s", file.Path)
			}
		}
		if hash != "" {
			if len(hash) != 71 || !strings.HasPrefix(hash, "sha256:") {
				return fmt.Errorf("tracked file %s requires sha256:<64 lowercase hexadecimal characters>", file.Path)
			}
			for _, digit := range hash[7:] {
				if !((digit >= '0' && digit <= '9') || (digit >= 'a' && digit <= 'f')) {
					return fmt.Errorf("invalid accepted hash for %s", file.Path)
				}
			}
		}
	}
	slices.SortFunc(files, func(a, b TrackedFile) int { return cmp.Compare(a.Path, b.Path) })
	return nil
}
