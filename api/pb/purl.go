package pb

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/package-url/packageurl-go"
)

// The purl spec has no type for a GitHub Action, so SafeDep defines one. vet
// writes it. The spec type "github" is a repository.
const (
	PurlTypeGitHubActions = "githubactions"

	// purlTypeGitHubActionsAlias is read as an action but never written.
	purlTypeGitHubActionsAlias = "actions"
)

type purlPackageVersionHelper struct {
	pv *packagev1.PackageVersion
}

// NewPurlPackageVersion parses a purl into the proto form. Its output is
// frozen: existing callers store the names it returns and look them up again,
// so a change here before those callers move to PackageVersion would give one
// package two names. TestNewPurlPackageVersionIsFrozen pins the output. Use
// NewPackageVersionFromPurl to obtain an identity to compare, key or send.
//
// The GitHub mapping is a deliberate exception to the freeze: pkg:github is a
// repository and pkg:githubactions an action, and both names are lower case.
func NewPurlPackageVersion(purl string) (*purlPackageVersionHelper, error) {
	p, err := packageurl.FromString(purl)
	if err != nil {
		return nil, fmt.Errorf("invalid purl: %w", err)
	}

	ecosystem := purlMapEcosystem(p.Type)
	name := purlMapName(ecosystem, p)

	// packageurl-go lower-cases a pkg:github name but not a pkg:githubactions
	// one. GitHub names are case-insensitive, so both types must give one name.
	if isGitHubEcosystem(ecosystem) {
		name = strings.ToLower(name)
	}

	pv := &packagev1.PackageVersion{
		Package: &packagev1.Package{
			Ecosystem: ecosystem,
			Name:      name,
		},
		Version: p.Version,
	}

	return &purlPackageVersionHelper{pv: pv}, nil
}

// parsePurl parses a purl and keeps the namespace, name and version as
// written, percent-decoded. packageurl-go rewrites them for some types before
// any SafeDep rule runs: it lower-cases golang, github, bitbucket and
// composer, and folds pypi underscores. The identity rules own every fold,
// and a Go module path is case-sensitive, so the parser must not apply its
// own.
func parsePurl(purl string) (packageurl.PackageURL, error) {
	p, err := packageurl.FromString(purl)
	if err != nil {
		return packageurl.PackageURL{}, fmt.Errorf("invalid purl: %w", err)
	}

	var typ string
	typ, p.Namespace, p.Name, p.Version, err = purlObservedCoordinates(purl)
	if err != nil {
		return packageurl.PackageURL{}, fmt.Errorf("invalid purl: %w", err)
	}

	// The ecosystem must come from the type as written. A purl whose parsed
	// type differs from it is rejected, so one ecosystem's rule never folds
	// another's coordinates.
	if !strings.EqualFold(typ, p.Type) {
		return packageurl.PackageURL{}, fmt.Errorf("invalid purl: type %q is written as %q", p.Type, typ)
	}

	return p, nil
}

// purlObservedCoordinates splits a purl as written, the way
// packageurl.FromString splits the opaque pkg:type/... form, before the
// parser adjusts the result for the type. For pkg:/ and pkg:// the parser
// splits the decoded path instead, so an escaped separator would move the
// split; splitting the raw string keeps every spelling of a purl one
// identity. The caller has already validated the purl with the parser.
func purlObservedCoordinates(purl string) (typ, namespace, name, version string, err error) {
	_, rest, ok := strings.Cut(purl, ":")
	if !ok {
		return "", "", "", "", errors.New("purl is missing its scheme")
	}
	rest, _, _ = strings.Cut(rest, "#")
	rest, _, _ = strings.Cut(rest, "?")
	rest = strings.TrimLeft(rest, "/")

	typ, rest, ok = strings.Cut(rest, "/")
	if !ok {
		return "", "", "", "", errors.New("purl is missing type or name")
	}

	name = rest
	if i := strings.LastIndex(name, "/"); i >= 0 {
		if namespace, err = purlNamespace(name[:i]); err != nil {
			return "", "", "", "", err
		}
		name = name[i+1:]
	}

	if i := strings.LastIndex(name, "@"); i >= 0 {
		name, version = name[:i], name[i+1:]
		if version, err = url.PathUnescape(version); err != nil {
			return "", "", "", "", err
		}
	}

	if name, err = url.PathUnescape(name); err != nil {
		return "", "", "", "", err
	}

	return typ, namespace, name, version, nil
}

// purlNamespace decodes a raw namespace and drops its empty segments, as the
// purl spec requires. packageurl.FromString keeps them, so it reads
// github.com//Azure where ToString writes github.com/Azure, and an identity
// that kept them would not survive a round trip through URN.
func purlNamespace(raw string) (string, error) {
	segments := make([]string, 0, strings.Count(raw, "/")+1)
	for segment := range strings.SplitSeq(raw, "/") {
		if segment == "" {
			continue
		}
		decoded, err := url.PathUnescape(segment)
		if err != nil {
			return "", err
		}
		segments = append(segments, decoded)
	}
	return strings.Join(segments, "/"), nil
}

var githubHostRegexp = regexp.MustCompile(`^github(\.[a-zA-Z0-9-]+)?\.com$`)

func NewPurlPackageVersionFromGithubUrl(githubUrl string) (*purlPackageVersionHelper, error) {
	parsedUrl, err := url.Parse(githubUrl)
	if err != nil {
		return nil, err
	}

	if !githubHostRegexp.MatchString(parsedUrl.Host) {
		return nil, errors.New("invalid GitHub repository URL host")
	}

	parts := strings.Split(strings.Trim(parsedUrl.Path, "/"), "/")
	if len(parts) < 2 || (len(parts) > 3 && parts[2] != "tree") {
		return nil, errors.New("invalid GitHub repository URL format")
	}

	owner := parts[0]
	repo := parts[1]

	ref := ""
	if len(parts) > 3 {
		ref = strings.Join(parts[3:], "/")
	}

	pv := &packagev1.PackageVersion{
		Package: &packagev1.Package{
			Ecosystem: packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY,
			Name:      strings.ToLower(owner + "/" + repo),
		},
		Version: ref,
	}

	return &purlPackageVersionHelper{pv: pv}, nil
}

func (p *purlPackageVersionHelper) PackageVersion() *packagev1.PackageVersion {
	return p.pv
}

func (p *purlPackageVersionHelper) Ecosystem() packagev1.Ecosystem {
	return p.pv.GetPackage().GetEcosystem()
}

func (p *purlPackageVersionHelper) Name() string {
	return p.pv.GetPackage().GetName()
}

func (p *purlPackageVersionHelper) Version() string {
	return p.pv.GetVersion()
}

func purlMapEcosystem(ecosystem string) packagev1.Ecosystem {
	switch ecosystem {
	case packageurl.TypeMaven:
		return packagev1.Ecosystem_ECOSYSTEM_MAVEN
	case packageurl.TypeGolang, "go":
		return packagev1.Ecosystem_ECOSYSTEM_GO
	case packageurl.TypeNPM:
		return packagev1.Ecosystem_ECOSYSTEM_NPM
	case packageurl.TypeNuget:
		return packagev1.Ecosystem_ECOSYSTEM_NUGET
	case packageurl.TypePyPi, "pip":
		return packagev1.Ecosystem_ECOSYSTEM_PYPI
	case packageurl.TypeGem, "rubygems":
		return packagev1.Ecosystem_ECOSYSTEM_RUBYGEMS
	case packageurl.TypeCargo:
		return packagev1.Ecosystem_ECOSYSTEM_CARGO
	case packageurl.TypeComposer:
		return packagev1.Ecosystem_ECOSYSTEM_PACKAGIST
	case packageurl.TypeGithub:
		return packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY
	case PurlTypeGitHubActions, purlTypeGitHubActionsAlias:
		return packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS
	case packageurl.TypeGitlab:
		return packagev1.Ecosystem_ECOSYSTEM_GITLAB_REPOSITORY
	case packageurl.TypeBitbucket:
		return packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY
	// https://github.com/package-url/purl-spec/issues/287
	case "vscode", "vsix", "vsx":
		return packagev1.Ecosystem_ECOSYSTEM_VSCODE
	case "openvsx":
		return packagev1.Ecosystem_ECOSYSTEM_OPENVSX
	// https://github.com/package-url/purl-spec/blob/main/types/chrome-extension-definition.json
	case "chrome-extension":
		return packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION
	// The purl spec has no Firefox type. The name is the add-on's Gecko ID.
	case "firefox-extension":
		return packagev1.Ecosystem_ECOSYSTEM_FIREFOX_BROWSER_EXTENSION
	default:
		return packagev1.Ecosystem_ECOSYSTEM_UNSPECIFIED
	}
}

// purlMapName joins the purl namespace and name the way NewPurlPackageVersion
// always has. It drops the Composer vendor. That is a defect, but the frozen
// helper keeps it until its writers move to PackageVersion.
func purlMapName(ecosystem packagev1.Ecosystem, purl packageurl.PackageURL) string {
	if purl.Namespace == "" {
		return purl.Name
	}

	switch ecosystem {
	case packagev1.Ecosystem_ECOSYSTEM_GO, packagev1.Ecosystem_ECOSYSTEM_NPM:
		return purl.Namespace + "/" + purl.Name
	case packagev1.Ecosystem_ECOSYSTEM_MAVEN:
		return purl.Namespace + ":" + purl.Name
	case packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS,
		packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY,
		packagev1.Ecosystem_ECOSYSTEM_GITLAB_REPOSITORY,
		packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY:
		return purl.Namespace + "/" + purl.Name
	default:
		return purl.Name
	}
}

func isGitHubEcosystem(ecosystem packagev1.Ecosystem) bool {
	return ecosystem == packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS ||
		ecosystem == packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY
}

// identityPurlEcosystem maps a purl type for PackageVersion. It extends the
// frozen purlMapEcosystem with the types that the frozen helpers do not know:
// terraform for a provider in a dependency lock file, pub, and huggingface.
func identityPurlEcosystem(purlType string) packagev1.Ecosystem {
	switch purlType {
	case "terraform":
		return packagev1.Ecosystem_ECOSYSTEM_TERRAFORM_PROVIDER
	case "pub":
		return packagev1.Ecosystem_ECOSYSTEM_PUB
	case packageurl.TypeHuggingface:
		return packagev1.Ecosystem_ECOSYSTEM_HUGGINGFACE
	default:
		return purlMapEcosystem(purlType)
	}
}

// identityPurlType is the inverse of identityPurlEcosystem. It extends the
// frozen EcosystemToPurlType in the same way.
func identityPurlType(ecosystem packagev1.Ecosystem) (string, error) {
	switch ecosystem {
	case packagev1.Ecosystem_ECOSYSTEM_TERRAFORM_PROVIDER:
		return "terraform", nil
	case packagev1.Ecosystem_ECOSYSTEM_PUB:
		return "pub", nil
	case packagev1.Ecosystem_ECOSYSTEM_HUGGINGFACE:
		return packageurl.TypeHuggingface, nil
	default:
		return EcosystemToPurlType(ecosystem)
	}
}

// identityKeepsNamespace reports the ecosystems whose purl namespace
// purlMapName drops but PackageVersion keeps in the name: the Composer
// vendor, the registry host and namespace of a Terraform provider, and the
// user or organization of a Hugging Face model. Without it two vendors'
// packages of one name would be one identity.
func identityKeepsNamespace(ecosystem packagev1.Ecosystem) bool {
	return ecosystem == packagev1.Ecosystem_ECOSYSTEM_PACKAGIST ||
		ecosystem == packagev1.Ecosystem_ECOSYSTEM_TERRAFORM_PROVIDER ||
		ecosystem == packagev1.Ecosystem_ECOSYSTEM_HUGGINGFACE
}

// purlIdentityName joins the namespace and name for PackageVersion. It keeps
// the namespaces that purlMapName drops, so URN() round-trips.
func purlIdentityName(ecosystem packagev1.Ecosystem, purl packageurl.PackageURL) string {
	if identityKeepsNamespace(ecosystem) && purl.Namespace != "" {
		return purl.Namespace + "/" + purl.Name
	}
	return purlMapName(ecosystem, purl)
}

// CanonicalPackageName is the name fold that existing callers store today.
// Its output is frozen, for the same reason as NewPurlPackageVersion. The fold
// rules of PackageVersion live in identityRules and differ from this one for
// npm, which is case-sensitive. Callers move to PackageVersion, and the npm
// change lands with that move.
func CanonicalPackageName(ecosystem packagev1.Ecosystem, name string) string {
	switch ecosystem {
	case packagev1.Ecosystem_ECOSYSTEM_PYPI:
		return pep503Name(name)

	case packagev1.Ecosystem_ECOSYSTEM_NPM,
		packagev1.Ecosystem_ECOSYSTEM_RUBYGEMS,
		packagev1.Ecosystem_ECOSYSTEM_CARGO,
		packagev1.Ecosystem_ECOSYSTEM_PACKAGIST,
		packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION:
		return strings.ToLower(name)

	default:
		return name
	}
}

// EcosystemToPurlType maps a PackageVersion ecosystem to its canonical Package
// URL type. It is the build-side counterpart of purlMapEcosystem. It is not a
// strict inverse, because purlMapEcosystem maps aliases onto one ecosystem
// (for example "golang" and "go", "pypi" and "pip", "githubactions" and
// "actions"). GITHUB_REPOSITORY maps to "github" and GITHUB_ACTIONS to
// "githubactions", so the two GitHub ecosystems never share a purl.
// Ecosystems with no canonical purl type (including ECOSYSTEM_UNSPECIFIED)
// return an error so callers never fabricate a purl.
func EcosystemToPurlType(ecosystem packagev1.Ecosystem) (string, error) {
	switch ecosystem {
	case packagev1.Ecosystem_ECOSYSTEM_MAVEN:
		return packageurl.TypeMaven, nil
	case packagev1.Ecosystem_ECOSYSTEM_GO:
		return packageurl.TypeGolang, nil
	case packagev1.Ecosystem_ECOSYSTEM_NPM:
		return packageurl.TypeNPM, nil
	case packagev1.Ecosystem_ECOSYSTEM_NUGET:
		return packageurl.TypeNuget, nil
	case packagev1.Ecosystem_ECOSYSTEM_PYPI:
		return packageurl.TypePyPi, nil
	case packagev1.Ecosystem_ECOSYSTEM_RUBYGEMS:
		return packageurl.TypeGem, nil
	case packagev1.Ecosystem_ECOSYSTEM_CARGO:
		return packageurl.TypeCargo, nil
	case packagev1.Ecosystem_ECOSYSTEM_PACKAGIST:
		return packageurl.TypeComposer, nil
	case packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS:
		return PurlTypeGitHubActions, nil
	case packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY:
		return packageurl.TypeGithub, nil
	case packagev1.Ecosystem_ECOSYSTEM_GITLAB_REPOSITORY:
		return packageurl.TypeGitlab, nil
	case packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY:
		return packageurl.TypeBitbucket, nil
	case packagev1.Ecosystem_ECOSYSTEM_VSCODE:
		return "vscode", nil
	case packagev1.Ecosystem_ECOSYSTEM_OPENVSX:
		return "openvsx", nil
	case packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION:
		return "chrome-extension", nil
	case packagev1.Ecosystem_ECOSYSTEM_FIREFOX_BROWSER_EXTENSION:
		return "firefox-extension", nil
	default:
		return "", fmt.Errorf("no purl type for ecosystem: %s", ecosystem)
	}
}

// Purl builds a canonical Package URL string for a PackageVersion. It is the
// inverse of NewPurlPackageVersion: the ecosystem selects the purl type and the
// package name is split back into purl namespace/name using the same
// per-ecosystem convention purlMapName encodes (npm "@scope/name", maven
// "group:artifact", go/github "owner/repo"). It returns an error for an
// ecosystem with no purl type or an empty name rather than emitting a malformed
// purl.
//
// Its output is frozen, like NewPurlPackageVersion: existing callers build
// keys from it. TestPurlIsFrozen pins the output. PackageVersion
// builds its URN with identityPurl instead.
func Purl(pv *packagev1.PackageVersion) (string, error) {
	pkg := pv.GetPackage()
	name := pkg.GetName()
	if name == "" {
		return "", errors.New("cannot build purl: empty package name")
	}

	purlType, err := EcosystemToPurlType(pkg.GetEcosystem())
	if err != nil {
		return "", err
	}

	namespace, shortName := purlSplitName(pkg.GetEcosystem(), name)
	return packageurl.NewPackageURL(purlType, namespace, shortName, pv.GetVersion(), nil, "").ToString(), nil
}

// identityPurl builds the purl of a PackageVersion. It splits the name with
// purlIdentitySplitName, the inverse of purlIdentityName, so the Composer
// vendor becomes the namespace. It returns an error for a name a purl cannot
// hold, so every URN parses back to the identity that built it.
func identityPurl(ecosystem packagev1.Ecosystem, name, version string) (string, error) {
	if name == "" {
		return "", errors.New("cannot build purl: empty package name")
	}

	purlType, err := identityPurlType(ecosystem)
	if err != nil {
		return "", err
	}

	namespace, shortName := purlIdentitySplitName(ecosystem, name)
	if !purlRepresentable(name, namespace, shortName) {
		return "", fmt.Errorf("cannot build purl: package name %q has an empty namespace segment or name", name)
	}
	return packageurl.NewPackageURL(purlType, namespace, shortName, version, nil, "").ToString(), nil
}

// purlRepresentable reports whether a purl can hold the split of a name.
// ToString drops empty namespace segments, so the names a//b and a/b, and the
// Maven names :a and a, would each render one purl, and a/ would render a purl
// with no name.
func purlRepresentable(name, namespace, shortName string) bool {
	if shortName == "" {
		return false
	}
	if namespace == "" {
		return shortName == name
	}
	return !slices.Contains(strings.Split(namespace, "/"), "")
}

// purlSplitName is the inverse of purlMapName: it splits a safedep package name
// back into the purl namespace and name for the ecosystem's convention. A name
// with no namespace separator yields an empty namespace.
func purlSplitName(ecosystem packagev1.Ecosystem, name string) (string, string) {
	switch ecosystem {
	case packagev1.Ecosystem_ECOSYSTEM_MAVEN:
		if i := strings.LastIndex(name, ":"); i >= 0 {
			return name[:i], name[i+1:]
		}
	case packagev1.Ecosystem_ECOSYSTEM_GO,
		packagev1.Ecosystem_ECOSYSTEM_NPM,
		packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS,
		packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY,
		packagev1.Ecosystem_ECOSYSTEM_GITLAB_REPOSITORY,
		packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY:
		if i := strings.LastIndex(name, "/"); i >= 0 {
			return name[:i], name[i+1:]
		}
	default:
		// The other ecosystems keep no namespace in the name.
	}
	return "", name
}

// purlIdentitySplitName is the inverse of purlIdentityName. It differs from
// purlSplitName only for the ecosystems of identityKeepsNamespace.
func purlIdentitySplitName(ecosystem packagev1.Ecosystem, name string) (string, string) {
	if identityKeepsNamespace(ecosystem) {
		if i := strings.LastIndex(name, "/"); i >= 0 {
			return name[:i], name[i+1:]
		}
		return "", name
	}
	return purlSplitName(ecosystem, name)
}
