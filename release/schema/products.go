package schema

import (
	"fmt"
	"os"
	"sort"
)

// Products is products.yaml: the tools of the suite, their identity pins, the use cases and the
// versions that the channel withdraws. Only a person changes it.
type Products struct {
	Schema        int                 `yaml:"schema"`
	Channel       string              `yaml:"channel"`
	BaseURL       string              `yaml:"base_url"`
	UseCases      map[string]string   `yaml:"use_cases"`
	Revoked       map[string][]string `yaml:"revoked"`
	LegacyDigests map[string][]string `yaml:"legacy_digests,omitempty"`
	Tools         map[string]Product  `yaml:"tools"`
}

// Product is one tool of products.yaml.
type Product struct {
	// Repository is the GitHub repository as owner/name.
	Repository string `yaml:"repository"`
	// RepositoryID is the numeric GitHub repository id. The certificate of a release bundle carries it
	// in the Source Repository Identifier extension, and it survives a rename.
	RepositoryID string `yaml:"repository_id"`
	// Workflow is the path of the release workflow in the repository.
	Workflow string `yaml:"workflow"`
	// Ref is the allowed ref kind: refs/tags/<prefix>* or refs/heads/<branch>.
	Ref string `yaml:"ref"`
	// ReleaseChannel says which GitHub releases the suite takes: stable takes releases, edge takes
	// pre-releases.
	ReleaseChannel string `yaml:"release_channel"`
	// TagPrefix limits the release tags that the suite takes, such as v2.0.0-alpha. for vet v2.
	TagPrefix       string            `yaml:"tag_prefix,omitempty"`
	MinVersion      string            `yaml:"min_version"`
	SecurityRelease string            `yaml:"security_release,omitempty"`
	Archives        map[string]string `yaml:"archives"`
	Scripts         []string          `yaml:"scripts,omitempty"`
	// Status is active (the default) or staged. A staged tool holds a pin and nothing else: it has no
	// lock entry and is not in the manifest, so its pin can merge in its own pull request before its
	// first release. The pull request that adds its lock entry sets it active.
	Status string `yaml:"status,omitempty"`
}

// The values of Product.Status.
const (
	StatusActive = "active"
	StatusStaged = "staged"
)

// Staged reports whether the tool is staged.
func (p Product) Staged() bool {
	return p.Status == StatusStaged
}

// IdentityPin is the part of a Product that says who may sign a release of the tool.
type IdentityPin struct {
	Repository   string
	RepositoryID string
	Workflow     string
	Ref          string
}

// IdentityPin returns the identity pin of the tool.
func (p Product) IdentityPin() IdentityPin {
	return IdentityPin{Repository: p.Repository, RepositoryID: p.RepositoryID, Workflow: p.Workflow, Ref: p.Ref}
}

// ReleaseTag returns the release tag of a tool version. Every tool of the suite tags a release as
// v<version>, as goreleaser expects.
func ReleaseTag(version string) string {
	return "v" + version
}

// LoadProducts reads and validates products.yaml.
func LoadProducts(path string) (Products, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Products{}, fmt.Errorf("read products: %w", err)
	}
	p, err := ParseProducts(data)
	if err != nil {
		return Products{}, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// ParseProducts validates and decodes products.yaml bytes.
func ParseProducts(data []byte) (Products, error) {
	var p Products
	if err := decodeYAML(KindProducts, data, &p); err != nil {
		return Products{}, err
	}
	for useCase, tool := range p.UseCases {
		prod, ok := p.Tools[tool]
		if !ok {
			return Products{}, fmt.Errorf("use case %s names %s, which is not a tool of products.yaml", useCase, tool)
		}
		if prod.Staged() {
			return Products{}, fmt.Errorf("use case %s names %s, which is staged. Only an active tool serves a use case", useCase, tool)
		}
	}
	for tool, versions := range p.Revoked {
		if _, ok := p.Tools[tool]; !ok {
			return Products{}, fmt.Errorf("revoked names %s, which is not a tool of products.yaml", tool)
		}
		for _, v := range versions {
			if err := checkVersion("revoked."+tool, v); err != nil {
				return Products{}, err
			}
		}
	}
	for name, t := range p.Tools {
		if err := checkVersion("tools."+name+".min_version", t.MinVersion); err != nil {
			return Products{}, err
		}
		if t.SecurityRelease != "" {
			if err := checkVersion("tools."+name+".security_release", t.SecurityRelease); err != nil {
				return Products{}, err
			}
		}
	}
	return p, nil
}

// ActiveToolNames returns the names of the tools that are not staged, in order. Only these tools have
// a lock entry and a place in the manifest.
func (p Products) ActiveToolNames() []string {
	names := make([]string, 0, len(p.Tools))
	for n, prod := range p.Tools {
		if !prod.Staged() {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// IsRevoked reports whether products.yaml revokes the version of tool.
func (p Products) IsRevoked(tool, version string) bool {
	for _, v := range p.Revoked[tool] {
		if v == version {
			return true
		}
	}
	return false
}
