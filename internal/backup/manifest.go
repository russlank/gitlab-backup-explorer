package backup

import (
	"fmt"
	"sort"

	"github.com/BurntSushi/toml"
)

// Manifest is one repository's backup manifest (manifest layout).
type Manifest struct {
	Empty         bool     `toml:"empty" json:"empty"`
	NonExistent   bool     `toml:"non_existent" json:"non_existent"`
	ObjectFormat  string   `toml:"object_format" json:"object_format"`
	HeadReference string   `toml:"head_reference" json:"head_reference"`
	Steps         []Step   `toml:"steps" json:"steps"`
	UnknownKeys   []string `toml:"-" json:"unknown_keys,omitempty"`
}

// Step is one backup step; paths are relative to the archive's repositories/ directory.
type Step struct {
	BundlePath      string `toml:"bundle_path" json:"bundle_path,omitempty"`
	RefPath         string `toml:"ref_path" json:"ref_path,omitempty"`
	PreviousRefPath string `toml:"previous_ref_path" json:"previous_ref_path,omitempty"`
	CustomHooksPath string `toml:"custom_hooks_path" json:"custom_hooks_path,omitempty"`
}

// ParseManifest decodes a manifest. Unknown keys are kept in UnknownKeys so
// callers can warn; they are not an error by themselves.
func ParseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	md, err := toml.Decode(string(data), &m)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	for _, k := range md.Undecoded() {
		m.UnknownKeys = append(m.UnknownKeys, k.String())
	}
	sort.Strings(m.UnknownKeys)
	return &m, nil
}
