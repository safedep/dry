// Package verifier checks the Sigstore bundles of the SafeDep release pipeline: the bundle of each tool
// release (checksums.txt.sigstore.json) and the bundle of the tool manifest. It matches each field of
// the signing certificate exactly. It uses no regular expression.
package verifier

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/verify"

	"github.com/safedep/dry/supplychain/schema"
)

// GitHubActionsIssuer is the OIDC issuer of every identity that the pipeline trusts.
const GitHubActionsIssuer = "https://token.actions.githubusercontent.com"

// RefKind is the kind of git ref that a pin allows.
type RefKind int

const (
	// RefTag allows any tag that starts with the tag prefix of the pin.
	RefTag RefKind = iota + 1
	// RefBranch allows one named branch.
	RefBranch
)

// Pin is the identity pin of one release workflow: the numeric repository id, the workflow path and one
// allowed ref kind. It names no version.
type Pin struct {
	Repository   string
	RepositoryID string
	Workflow     string
	RefKind      RefKind
	// TagPrefix is the prefix of an allowed tag, such as v, for RefTag.
	TagPrefix string
	// Branch is the allowed branch, such as main, for RefBranch.
	Branch string
}

// ManifestPin is the identity that signs the tool manifest: publish.yml of safedep/packages on main.
// Both the publish and the resign job run in that workflow, so the manifest has one identity.
var ManifestPin = Pin{
	Repository:   "safedep/packages",
	RepositoryID: "1486700082",
	Workflow:     ".github/workflows/publish.yml",
	RefKind:      RefBranch,
	Branch:       "main",
}

// ParsePin builds a pin from the fields of products.yaml. ref is refs/tags/<prefix>* for a tag, or
// refs/heads/<branch> for one branch.
func ParsePin(repository, repositoryID, workflow, ref string) (Pin, error) {
	p := Pin{Repository: repository, RepositoryID: repositoryID, Workflow: workflow}
	switch {
	case strings.HasPrefix(ref, "refs/tags/") && strings.HasSuffix(ref, "*"):
		p.RefKind = RefTag
		p.TagPrefix = strings.TrimSuffix(strings.TrimPrefix(ref, "refs/tags/"), "*")
		if strings.Contains(p.TagPrefix, "*") {
			return Pin{}, fmt.Errorf("ref %q: only one trailing * is allowed", ref)
		}
	case strings.HasPrefix(ref, "refs/heads/"):
		p.RefKind = RefBranch
		p.Branch = strings.TrimPrefix(ref, "refs/heads/")
		if p.Branch == "" || strings.Contains(p.Branch, "*") {
			return Pin{}, fmt.Errorf("ref %q: a branch pin names one branch", ref)
		}
	default:
		return Pin{}, fmt.Errorf("ref %q: want refs/tags/<prefix>* or refs/heads/<branch>", ref)
	}
	if err := p.validate(); err != nil {
		return Pin{}, err
	}
	return p, nil
}

// PinFor builds the pin of a tool of products.yaml.
func PinFor(p schema.Product) (Pin, error) {
	return ParsePin(p.Repository, p.RepositoryID, p.Workflow, p.Ref)
}

func (p Pin) validate() error {
	if p.Repository == "" || strings.Count(p.Repository, "/") != 1 {
		return fmt.Errorf("pin repository %q: want owner/name", p.Repository)
	}
	if p.RepositoryID == "" {
		return errors.New("pin has no repository id")
	}
	if !strings.HasPrefix(p.Workflow, ".github/workflows/") {
		return fmt.Errorf("pin workflow %q: want a path under .github/workflows/", p.Workflow)
	}
	return nil
}

// ReleaseRef returns the git ref whose workflow run signs the release with this tag. A tag pin signs
// from the tag itself. A branch pin signs from the branch, and the workflow creates the tag.
func (p Pin) ReleaseRef(tag string) (string, error) {
	switch p.RefKind {
	case RefTag:
		if !strings.HasPrefix(tag, p.TagPrefix) {
			return "", fmt.Errorf("tag %q does not start with %q", tag, p.TagPrefix)
		}
		return "refs/tags/" + tag, nil
	case RefBranch:
		return "refs/heads/" + p.Branch, nil
	default:
		return "", errors.New("pin has no ref kind")
	}
}

// Identity is the exact certificate identity of one signature.
type Identity struct {
	// SAN is the certificate Subject Alternative Name:
	// https://github.com/<owner>/<name>/<workflow>@<ref>.
	SAN          string
	Issuer       string
	RepositoryID string
	Ref          string
	// Commit is the commit that the Source Repository Digest extension must name.
	Commit string
	// anyCommit allows any commit. Only ManifestIdentity sets it: publish.yml signs the manifest from
	// the head of main, which no reader knows in advance. The serial binds the manifest instead.
	anyCommit bool
}

// ManifestIdentity returns the identity that signs the tool manifest: publish.yml of safedep/packages
// on main, from any commit.
func ManifestIdentity() (Identity, error) {
	id, err := ManifestPin.identity("refs/heads/" + ManifestPin.Branch)
	if err != nil {
		return Identity{}, err
	}
	id.anyCommit = true
	return id, nil
}

// Identity returns the identity that a release signature from ref at commit must carry. It fails when
// ref is not of the allowed kind or commit is not a full commit id. The commit binds a bundle to one
// release: a branch pin names the same ref for every release of the branch.
func (p Pin) Identity(ref, commit string) (Identity, error) {
	if !isCommit(commit) {
		return Identity{}, fmt.Errorf("commit %q is not a full commit id", commit)
	}
	id, err := p.identity(ref)
	if err != nil {
		return Identity{}, err
	}
	id.Commit = commit
	return id, nil
}

func isCommit(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (p Pin) identity(ref string) (Identity, error) {
	if err := p.validate(); err != nil {
		return Identity{}, err
	}
	switch p.RefKind {
	case RefTag:
		if !strings.HasPrefix(ref, "refs/tags/"+p.TagPrefix) || len(ref) == len("refs/tags/"+p.TagPrefix) {
			return Identity{}, fmt.Errorf("ref %q is not a tag that starts with %q", ref, p.TagPrefix)
		}
	case RefBranch:
		if ref != "refs/heads/"+p.Branch {
			return Identity{}, fmt.Errorf("ref %q is not the branch %s", ref, p.Branch)
		}
	default:
		return Identity{}, errors.New("pin has no ref kind")
	}
	return Identity{
		SAN:          "https://github.com/" + p.Repository + "/" + p.Workflow + "@" + ref,
		Issuer:       GitHubActionsIssuer,
		RepositoryID: p.RepositoryID,
		Ref:          ref,
	}, nil
}

// certificateIdentity gives sigstore-go the identity with exact values only. sigstore-go skips an empty
// expected value, so each field must be set.
func (id Identity) certificateIdentity() (verify.CertificateIdentity, error) {
	if id.SAN == "" || id.Issuer == "" || id.RepositoryID == "" || id.Ref == "" {
		return verify.CertificateIdentity{}, errors.New("identity has an empty field")
	}
	if !id.anyCommit && !isCommit(id.Commit) {
		return verify.CertificateIdentity{}, errors.New("identity has no commit")
	}
	return verify.CertificateIdentity{
		SubjectAlternativeName: verify.SubjectAlternativeNameMatcher{SubjectAlternativeName: id.SAN},
		Issuer:                 verify.IssuerMatcher{Issuer: id.Issuer},
		Extensions: certificate.Extensions{
			SourceRepositoryIdentifier: id.RepositoryID,
			SourceRepositoryRef:        id.Ref,
			SourceRepositoryDigest:     id.Commit,
		},
	}, nil
}

// Match checks the certificate summary against the identity, field by field.
func (id Identity) Match(s certificate.Summary) error {
	ci, err := id.certificateIdentity()
	if err != nil {
		return err
	}
	if err := ci.Verify(s); err != nil {
		return fmt.Errorf("certificate identity: %w", err)
	}
	return nil
}
