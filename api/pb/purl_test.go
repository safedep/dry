package pb

import (
	"errors"
	"strings"
	"testing"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/package-url/packageurl-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPurlPackageVersionHelper(t *testing.T) {
	cases := []struct {
		name          string
		purl          string
		wantEcosystem packagev1.Ecosystem
		wantName      string
		wantVersion   string
		err           error
	}{
		{
			name:          "maven",
			purl:          "pkg:maven/org.apache.commons/compress@1.20",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_MAVEN,
			wantName:      "org.apache.commons:compress",
			wantVersion:   "1.20",
		},
		{
			name:          "go",
			purl:          "pkg:golang/github.com/golang/protobuf@v1.4.2",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GO,
			wantName:      "github.com/golang/protobuf",
			wantVersion:   "v1.4.2",
		},
		{
			name:          "npm",
			purl:          "pkg:npm/@angular/core@12.0.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_NPM,
			wantName:      "@angular/core",
			wantVersion:   "12.0.0",
		},
		{
			name:          "npm without scope",
			purl:          "pkg:npm/express@4.17.1",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_NPM,
			wantName:      "express",
			wantVersion:   "4.17.1",
		},
		{
			name:          "github repository",
			purl:          "pkg:github/safedep/vet@v1.0.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY,
			wantName:      "safedep/vet",
			wantVersion:   "v1.0.0",
		},
		{
			name:          "github actions",
			purl:          "pkg:githubactions/actions/setup-node@v2",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS,
			wantName:      "actions/setup-node",
			wantVersion:   "v2",
		},
		{
			name:          "github actions alias",
			purl:          "pkg:actions/actions/setup-node@v2",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS,
			wantName:      "actions/setup-node",
			wantVersion:   "v2",
		},
		{
			name:          "composer drops its vendor",
			purl:          "pkg:composer/vendor-a/library@1.0.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_PACKAGIST,
			wantName:      "library",
			wantVersion:   "1.0.0",
		},
		{
			name:          "go lower-cases the module path",
			purl:          "pkg:golang/github.com/Azure/Foo@v1.2.3",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GO,
			wantName:      "github.com/azure/foo",
			wantVersion:   "v1.2.3",
		},
		{
			name:          "upper case scheme",
			purl:          "PKG:golang/github.com/Azure/Foo@v1.2.3",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GO,
			wantName:      "github.com/azure/foo",
			wantVersion:   "v1.2.3",
		},
		{
			name:          "empty namespace segment",
			purl:          "pkg:golang/github.com/Azure//Foo@v1.2.3",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GO,
			wantName:      "github.com/azure/foo",
			wantVersion:   "v1.2.3",
		},
		{
			name:          "pypi folds only underscore and case",
			purl:          "pkg:pypi/Flask.RESTful@1.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_PYPI,
			wantName:      "flask.restful",
			wantVersion:   "1.0",
		},
		{
			name:          "github lower-cases owner and repository",
			purl:          "pkg:github/SafeDep/Vet@v1.0.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY,
			wantName:      "safedep/vet",
			wantVersion:   "v1.0.0",
		},
		{
			name:          "githubactions lower-cases owner and action but not the ref",
			purl:          "pkg:githubactions/Actions/Setup-Node@V2",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS,
			wantName:      "actions/setup-node",
			wantVersion:   "V2",
		},
		{
			name:          "ruby gems",
			purl:          "pkg:gem/rails@6.1.3",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_RUBYGEMS,
			wantName:      "rails",
			wantVersion:   "6.1.3",
		},
		{
			name:          "gitlab repository",
			purl:          "pkg:gitlab/inkscape/inkscape@1.2",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GITLAB_REPOSITORY,
			wantName:      "inkscape/inkscape",
			wantVersion:   "1.2",
		},
		{
			name:          "bitbucket repository",
			purl:          "pkg:bitbucket/birkenfeld/pygments-main@244fd47",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY,
			wantName:      "birkenfeld/pygments-main",
			wantVersion:   "244fd47",
		},
		{
			name:          "vscode extensions - vscode",
			purl:          "pkg:vscode/pub.ext@1.0.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_VSCODE,
			wantName:      "pub.ext",
			wantVersion:   "1.0.0",
		},
		{
			name:          "vscode extensions - vsx",
			purl:          "pkg:vsx/pub.ext@1.0.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_VSCODE,
			wantName:      "pub.ext",
			wantVersion:   "1.0.0",
		},
		{
			name:          "purl without version",
			purl:          "pkg:golang/github.com/golang/protobuf",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GO,
			wantName:      "github.com/golang/protobuf",
			wantVersion:   "",
		},
		{
			name:          "openvsx extension - openvsx",
			purl:          "pkg:openvsx/castwide.solargraph@0.24.1",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_OPENVSX,
			wantName:      "castwide.solargraph",
			wantVersion:   "0.24.1",
		},
		{
			name:          "chrome extension",
			purl:          "pkg:chrome-extension/cjpalhdlnbpafiamejdnhcphjbkeiagm@1.58.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION,
			wantName:      "cjpalhdlnbpafiamejdnhcphjbkeiagm",
			wantVersion:   "1.58.0",
		},
		{
			name:          "chrome extension without version",
			purl:          "pkg:chrome-extension/cjpalhdlnbpafiamejdnhcphjbkeiagm",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION,
			wantName:      "cjpalhdlnbpafiamejdnhcphjbkeiagm",
		},
		{
			name:          "firefox extension with an email gecko id",
			purl:          "pkg:firefox-extension/uBlock0%40raymondhill.net@1.58.0",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_FIREFOX_BROWSER_EXTENSION,
			wantName:      "uBlock0@raymondhill.net",
			wantVersion:   "1.58.0",
		},
		{
			name:          "firefox extension with a uuid gecko id",
			purl:          "pkg:firefox-extension/%7B446900e4-71c2-419f-a6a7-df9c091e268b%7D",
			wantEcosystem: packagev1.Ecosystem_ECOSYSTEM_FIREFOX_BROWSER_EXTENSION,
			wantName:      "{446900e4-71c2-419f-a6a7-df9c091e268b}",
		},
		{
			name: "invalid purl",
			purl: "pkg:invalid",
			err:  errors.New("invalid purl"),
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h, err := NewPurlPackageVersion(test.purl)
			if test.err != nil {
				require.Error(t, err)
				assert.ErrorContains(t, err, test.err.Error())
			} else {
				require.NoError(t, err)
				assert.Equal(t, test.wantEcosystem, h.Ecosystem())
				assert.Equal(t, test.wantName, h.Name())
				assert.Equal(t, test.wantVersion, h.Version())

				assert.Equal(t, test.wantEcosystem, h.PackageVersion().GetPackage().GetEcosystem())
				assert.Equal(t, test.wantName, h.PackageVersion().GetPackage().GetName())
				assert.Equal(t, test.wantVersion, h.PackageVersion().GetVersion())
			}
		})
	}
}

func TestPurlPackageVersionFromGithubUrl(t *testing.T) {
	cases := []struct {
		name        string
		githubUrl   string
		wantName    string
		wantVersion string
		err         error
	}{
		{
			name:        "github repository without branch",
			githubUrl:   "https://github.com/safedep/vet",
			wantName:    "safedep/vet",
			wantVersion: "",
		},
		{
			name:        "github repository with trailing slash",
			githubUrl:   "https://github.com/safedep/vet/",
			wantName:    "safedep/vet",
			wantVersion: "",
		},
		{
			name:        "github repository with branch",
			githubUrl:   "https://github.com/safedep/vet/tree/main",
			wantName:    "safedep/vet",
			wantVersion: "main",
		},
		{
			name:        "github repository with grouped branches",
			githubUrl:   "https://github.com/safedep/vet/tree/feat/branch",
			wantName:    "safedep/vet",
			wantVersion: "feat/branch",
		},
		{
			name:        "github repository with multi-grouped branches",
			githubUrl:   "https://github.com/safedep/vet/tree/feat/sub/branch",
			wantName:    "safedep/vet",
			wantVersion: "feat/sub/branch",
		},
		{
			name:        "github repository with tag",
			githubUrl:   "https://github.com/safedep/vet/tree/v1.0.0",
			wantName:    "safedep/vet",
			wantVersion: "v1.0.0",
		},
		{
			name:        "github repository with commit sha",
			githubUrl:   "https://github.com/safedep/vet/tree/5387a395a3b052670a35abfd937037963094d5b3",
			wantName:    "safedep/vet",
			wantVersion: "5387a395a3b052670a35abfd937037963094d5b3",
		},
		{
			name:        "github repository with short commit sha",
			githubUrl:   "https://github.com/safedep/vet/tree/5387a39",
			wantName:    "safedep/vet",
			wantVersion: "5387a39",
		},
		{
			name:        "github url with other tabs",
			githubUrl:   "https://github.com/safedep/vet/projects?query=is%3Aopen",
			wantName:    "safedep/vet",
			wantVersion: "",
		},
		{
			name:        "github url with fragments",
			githubUrl:   "https://github.com/safedep/vet#readme",
			wantName:    "safedep/vet",
			wantVersion: "",
		},
		{
			name:        "github repository with enterprise url",
			githubUrl:   "https://github.yourdomain.com/safedep/vet/tree/main",
			wantName:    "safedep/vet",
			wantVersion: "main",
		},
		{
			name:        "http protocol",
			githubUrl:   "http://github.com/safedep/vet",
			wantName:    "safedep/vet",
			wantVersion: "",
		},
		{
			name:      "invalid github url",
			githubUrl: "https://example.com/safedep/dry",
			err:       errors.New("invalid GitHub repository URL host"),
		},
		{
			name:      "invalid github url",
			githubUrl: "https://github.com",
			err:       errors.New("invalid GitHub repository URL format"),
		},
		{
			name:      "invalid github url",
			githubUrl: "https://githubcom/safedep/vet",
			err:       errors.New("invalid GitHub repository URL host"),
		},
		{
			name:      "invalid github url",
			githubUrl: "https://github.com/safedep/vet/blob/5387a395a3b052670a35abfd937037963094d5b3/api/exceptions_spec.proto",
			err:       errors.New("invalid GitHub repository URL format"),
		},
		{
			name:      "malformed url",
			githubUrl: "://github.com/safedep/vet",
			err:       errors.New("missing protocol scheme"),
		},
		{
			name:      "empty url",
			githubUrl: "",
			err:       errors.New("invalid GitHub repository URL host"),
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h, err := NewPurlPackageVersionFromGithubUrl(test.githubUrl)
			if test.err != nil {
				require.Error(t, err)
				assert.ErrorContains(t, err, test.err.Error())
			} else {
				require.NoError(t, err)
				assert.Equal(t, packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY, h.Ecosystem())
				assert.Equal(t, test.wantName, h.Name())
				assert.Equal(t, test.wantVersion, h.Version())
			}
		})
	}
}

func TestEcosystemToPurlType(t *testing.T) {
	cases := []struct {
		name      string
		ecosystem packagev1.Ecosystem
		want      string
		wantErr   bool
	}{
		{"maven", packagev1.Ecosystem_ECOSYSTEM_MAVEN, packageurl.TypeMaven, false},
		{"go", packagev1.Ecosystem_ECOSYSTEM_GO, packageurl.TypeGolang, false},
		{"npm", packagev1.Ecosystem_ECOSYSTEM_NPM, packageurl.TypeNPM, false},
		{"nuget", packagev1.Ecosystem_ECOSYSTEM_NUGET, packageurl.TypeNuget, false},
		{"pypi", packagev1.Ecosystem_ECOSYSTEM_PYPI, packageurl.TypePyPi, false},
		{"rubygems", packagev1.Ecosystem_ECOSYSTEM_RUBYGEMS, packageurl.TypeGem, false},
		{"cargo", packagev1.Ecosystem_ECOSYSTEM_CARGO, packageurl.TypeCargo, false},
		{"packagist", packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, packageurl.TypeComposer, false},
		{"github actions", packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS, PurlTypeGitHubActions, false},
		{"github repository", packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY, packageurl.TypeGithub, false},
		{"gitlab repository", packagev1.Ecosystem_ECOSYSTEM_GITLAB_REPOSITORY, packageurl.TypeGitlab, false},
		{"bitbucket repository", packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY, packageurl.TypeBitbucket, false},
		{"vscode", packagev1.Ecosystem_ECOSYSTEM_VSCODE, "vscode", false},
		{"openvsx", packagev1.Ecosystem_ECOSYSTEM_OPENVSX, "openvsx", false},
		{"chrome extension", packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION, "chrome-extension", false},
		{"firefox extension", packagev1.Ecosystem_ECOSYSTEM_FIREFOX_BROWSER_EXTENSION, "firefox-extension", false},
		{"huggingface is known only to PackageVersion", packagev1.Ecosystem_ECOSYSTEM_HUGGINGFACE, "", true},
		{"unspecified errors", packagev1.Ecosystem_ECOSYSTEM_UNSPECIFIED, "", true},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := EcosystemToPurlType(test.ecosystem)
			if test.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, test.want, got)
		})
	}
}

func TestPurl(t *testing.T) {
	pv := func(ecosystem packagev1.Ecosystem, name, version string) *packagev1.PackageVersion {
		return &packagev1.PackageVersion{
			Package: &packagev1.Package{Ecosystem: ecosystem, Name: name},
			Version: version,
		}
	}

	cases := []struct {
		name    string
		pv      *packagev1.PackageVersion
		want    string
		wantErr bool
	}{
		{"npm unscoped", pv(packagev1.Ecosystem_ECOSYSTEM_NPM, "left-pad", "1.0.0"), "pkg:npm/left-pad@1.0.0", false},
		{
			"npm scoped",
			pv(packagev1.Ecosystem_ECOSYSTEM_NPM, "@angular/core", "17.0.0"),
			"pkg:npm/%40angular/core@17.0.0",
			false,
		},
		{"pypi", pv(packagev1.Ecosystem_ECOSYSTEM_PYPI, "requests", "2.31.0"), "pkg:pypi/requests@2.31.0", false},
		// Maven names are stored as "group:artifact"; the namespace must split on
		// ":" (round-trips NewPurlPackageVersion) not "/".
		{
			"maven",
			pv(packagev1.Ecosystem_ECOSYSTEM_MAVEN, "org.apache.commons:compress", "1.20"),
			"pkg:maven/org.apache.commons/compress@1.20",
			false,
		},
		{
			"go",
			pv(packagev1.Ecosystem_ECOSYSTEM_GO, "github.com/golang/protobuf", "v1.4.2"),
			"pkg:golang/github.com/golang/protobuf@v1.4.2",
			false,
		},
		// GitHub Actions names are "owner/action"; GitHub repositories "owner/repo".
		// Both split the namespace on "/". Actions render under "githubactions",
		// repositories under "github".
		{
			"github actions",
			pv(packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS, "actions/checkout", "v4"),
			"pkg:githubactions/actions/checkout@v4",
			false,
		},
		{
			"github repository",
			pv(packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY, "safedep/vet", "v1.0.0"),
			"pkg:github/safedep/vet@v1.0.0",
			false,
		},
		// GitLab/Bitbucket repositories are "owner/repo"; split the namespace on
		// "/" and render under the "gitlab"/"bitbucket" purl types.
		{
			"gitlab repository",
			pv(packagev1.Ecosystem_ECOSYSTEM_GITLAB_REPOSITORY, "inkscape/inkscape", "1.2"),
			"pkg:gitlab/inkscape/inkscape@1.2",
			false,
		},
		{
			"bitbucket repository",
			pv(packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY, "birkenfeld/pygments-main", "244fd47"),
			"pkg:bitbucket/birkenfeld/pygments-main@244fd47",
			false,
		},
		// VSCode/OpenVSX have no namespace convention here, so the name is used verbatim.
		{
			"vscode",
			pv(packagev1.Ecosystem_ECOSYSTEM_VSCODE, "ms-python.python", "2024.0.0"),
			"pkg:vscode/ms-python.python@2024.0.0",
			false,
		},
		{
			"chrome extension",
			pv(packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION, "cjpalhdlnbpafiamejdnhcphjbkeiagm", "1.58.0"),
			"pkg:chrome-extension/cjpalhdlnbpafiamejdnhcphjbkeiagm@1.58.0",
			false,
		},
		{
			"firefox extension encodes the gecko id",
			pv(packagev1.Ecosystem_ECOSYSTEM_FIREFOX_BROWSER_EXTENSION, "uBlock0@raymondhill.net", "1.58.0"),
			"pkg:firefox-extension/uBlock0%40raymondhill.net@1.58.0",
			false,
		},
		{"no version", pv(packagev1.Ecosystem_ECOSYSTEM_PYPI, "requests", ""), "pkg:pypi/requests", false},
		{"unmapped ecosystem errors", pv(packagev1.Ecosystem_ECOSYSTEM_UNSPECIFIED, "x", "1"), "", true},
		{"empty name errors", pv(packagev1.Ecosystem_ECOSYSTEM_NPM, "", "1"), "", true},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := Purl(test.pv)
			if test.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, test.want, got)
		})
	}
}

func TestCanonicalPackageName(t *testing.T) {
	const (
		flask         = "flask"
		zopeInterface = "zope-interface"
	)

	cases := []struct {
		name      string
		ecosystem packagev1.Ecosystem
		raw       string
		want      string
	}{
		// PEP 503: lower case, and every run of - _ . folds to one hyphen.
		{"pypi upper case", packagev1.Ecosystem_ECOSYSTEM_PYPI, "Flask", flask},
		{"pypi already canonical", packagev1.Ecosystem_ECOSYSTEM_PYPI, "flask", flask},
		{"pypi dot", packagev1.Ecosystem_ECOSYSTEM_PYPI, "zope.interface", zopeInterface},
		{"pypi hyphen", packagev1.Ecosystem_ECOSYSTEM_PYPI, "zope-interface", zopeInterface},
		{"pypi underscore", packagev1.Ecosystem_ECOSYSTEM_PYPI, "zope_interface", zopeInterface},
		{"pypi mixed run", packagev1.Ecosystem_ECOSYSTEM_PYPI, "Zope._-.Interface", zopeInterface},
		{"pypi trailing separator", packagev1.Ecosystem_ECOSYSTEM_PYPI, "name.", "name-"},
		{"pypi empty", packagev1.Ecosystem_ECOSYSTEM_PYPI, "", ""},

		// Lower case only. A separator is part of the name.
		{"npm upper case", packagev1.Ecosystem_ECOSYSTEM_NPM, "Express", "express"},
		{"npm scoped", packagev1.Ecosystem_ECOSYSTEM_NPM, "@Vue/Reactivity", "@vue/reactivity"},
		{"npm keeps dot", packagev1.Ecosystem_ECOSYSTEM_NPM, "socket.io", "socket.io"},
		{"rubygems", packagev1.Ecosystem_ECOSYSTEM_RUBYGEMS, "Nokogiri", "nokogiri"},
		{"cargo keeps underscore", packagev1.Ecosystem_ECOSYSTEM_CARGO, "Serde_JSON", "serde_json"},
		{"packagist", packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, "Monolog/Monolog", "monolog/monolog"},
		{
			"chrome extension id",
			packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION,
			"CJPALHDLNBPAFIAMEJDNHCPHJBKEIAGM",
			"cjpalhdlnbpafiamejdnhcphjbkeiagm",
		},

		// No rule: the raw name survives, case and all.
		{"maven", packagev1.Ecosystem_ECOSYSTEM_MAVEN, "com.google.Guava", "com.google.Guava"},
		{"go", packagev1.Ecosystem_ECOSYSTEM_GO, "github.com/safedep/Vet", "github.com/safedep/Vet"},
		{"nuget", packagev1.Ecosystem_ECOSYSTEM_NUGET, "Newtonsoft.Json", "Newtonsoft.Json"},
		{"vscode", packagev1.Ecosystem_ECOSYSTEM_VSCODE, "Publisher.Extension", "Publisher.Extension"},
		{
			"firefox gecko id is case-sensitive",
			packagev1.Ecosystem_ECOSYSTEM_FIREFOX_BROWSER_EXTENSION,
			"uBlock0@raymondhill.net",
			"uBlock0@raymondhill.net",
		},
		{"unspecified", packagev1.Ecosystem_ECOSYSTEM_UNSPECIFIED, "Whatever", "Whatever"},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, CanonicalPackageName(test.ecosystem, test.raw))
		})
	}

	// A second write of one package must land on the row the first created, so
	// the rule has to be stable under repetition.
	t.Run("idempotent", func(t *testing.T) {
		for _, test := range cases {
			once := CanonicalPackageName(test.ecosystem, test.raw)
			assert.Equal(t, once, CanonicalPackageName(test.ecosystem, once), test.name)
		}
	})
}

// TestNewPurlPackageVersionIsFrozen pins the output of the frozen helper on
// the inputs where PackageVersion differs from it. Existing callers store the
// names it returns and look them up again, so a change in any cell gives one
// package two names until those callers move to PackageVersion. Update a cell
// only together with that move.
func TestNewPurlPackageVersionIsFrozen(t *testing.T) {
	cases := []struct {
		purl          string
		wantEcosystem packagev1.Ecosystem
		want          string
	}{
		{"pkg:pypi/zope.interface@1.0", packagev1.Ecosystem_ECOSYSTEM_PYPI, "zope.interface"},
		{"pkg:pypi/a__b@1", packagev1.Ecosystem_ECOSYSTEM_PYPI, "a--b"},
		{"pkg:pypi/Flask_RESTful@1.0", packagev1.Ecosystem_ECOSYSTEM_PYPI, "flask-restful"},
		{"pkg:golang/github.com/Azure/sdk@v1.0.0", packagev1.Ecosystem_ECOSYSTEM_GO, "github.com/azure/sdk"},
		{"pkg:composer/vendor-a/library@1.0.0", packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, "library"},
		{"pkg:composer/Vendor-A/Library@1.0.0", packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, "library"},
		{"pkg:gem/Rails@7", packagev1.Ecosystem_ECOSYSTEM_RUBYGEMS, "Rails"},
		{"pkg:cargo/Serde_Json@1", packagev1.Ecosystem_ECOSYSTEM_CARGO, "Serde_Json"},
		{"pkg:github/Owner/Library@main", packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY, "owner/library"},
		{"pkg:githubactions/Owner/Library@main", packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS, "owner/library"},
		{"pkg:actions/Owner/Library@main", packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS, "owner/library"},
		{"pkg:bitbucket/Owner/Library@244fd47", packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY, "owner/library"},
		{"pkg:npm/JSONStream@1.0.3", packagev1.Ecosystem_ECOSYSTEM_NPM, "JSONStream"},
	}

	for _, test := range cases {
		t.Run(test.purl, func(t *testing.T) {
			h, err := NewPurlPackageVersion(test.purl)
			require.NoError(t, err)
			assert.Equal(t, test.wantEcosystem, h.Ecosystem())
			assert.Equal(t, test.want, h.Name())
		})
	}
}

// TestPurlIsFrozen pins the output of Purl on the inputs where the purl of a
// PackageVersion differs from it. Existing callers build keys from Purl, so a
// change in any cell moves those keys. Update a cell only together with the
// move of those callers to PackageVersion.
func TestPurlIsFrozen(t *testing.T) {
	pv := func(ecosystem packagev1.Ecosystem, name string) *packagev1.PackageVersion {
		return &packagev1.PackageVersion{
			Package: &packagev1.Package{Ecosystem: ecosystem, Name: name},
			Version: "1.0",
		}
	}

	cases := []struct {
		name string
		pv   *packagev1.PackageVersion
		want string
	}{
		{
			"packagist vendor stays in the name",
			pv(packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, "vendor-a/library"),
			"pkg:composer/vendor-a%2Flibrary@1.0",
		},
		{
			"packagist mixed case",
			pv(packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, "Monolog/Monolog"),
			"pkg:composer/Monolog%2FMonolog@1.0",
		},
		{
			"packagist without vendor",
			pv(packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, "library"),
			"pkg:composer/library@1.0",
		},
		{"go empty short name", pv(packagev1.Ecosystem_ECOSYSTEM_GO, "example.com/"), "pkg:golang/example.com/@1.0"},
		{
			"go empty namespace segment",
			pv(packagev1.Ecosystem_ECOSYSTEM_GO, "example.com//Owner"),
			"pkg:golang/example.com/Owner@1.0",
		},
		{"npm empty namespace segment", pv(packagev1.Ecosystem_ECOSYSTEM_NPM, "a//b"), "pkg:npm/a/b@1.0"},
		{"maven empty group", pv(packagev1.Ecosystem_ECOSYSTEM_MAVEN, ":artifact"), "pkg:maven/artifact@1.0"},
		{"maven empty artifact", pv(packagev1.Ecosystem_ECOSYSTEM_MAVEN, "group:"), "pkg:maven/group/@1.0"},
		{
			"github empty namespace segment",
			pv(packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS, "owner//repo"),
			"pkg:githubactions/owner/repo@1.0",
		},
		{
			"github repository keeps case",
			pv(packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY, "SafeDep/Vet"),
			"pkg:github/SafeDep/Vet@1.0",
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, err := Purl(test.pv)
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

// TestPurlRoundTripThroughFrozenHelper pins the round trip Purl, then
// NewPurlPackageVersion, which existing callers use to build a key.
func TestPurlRoundTripThroughFrozenHelper(t *testing.T) {
	cases := []struct {
		ecosystem packagev1.Ecosystem
		name      string
		want      string
	}{
		{packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, "vendor-a/library", "vendor-a/library"},
		{packagev1.Ecosystem_ECOSYSTEM_PACKAGIST, "Vendor/Lib", "vendor/lib"},
		{packagev1.Ecosystem_ECOSYSTEM_NPM, "@angular/core", "@angular/core"},
		{packagev1.Ecosystem_ECOSYSTEM_GO, "github.com/Azure/sdk", "github.com/azure/sdk"},
		{packagev1.Ecosystem_ECOSYSTEM_MAVEN, "org.apache.commons:compress", "org.apache.commons:compress"},
		{packagev1.Ecosystem_ECOSYSTEM_PYPI, "Flask_RESTful", "flask-restful"},
		{packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY, "SafeDep/Vet", "safedep/vet"},
		{packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS, "Actions/Checkout", "actions/checkout"},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			purl, err := Purl(&packagev1.PackageVersion{
				Package: &packagev1.Package{Ecosystem: test.ecosystem, Name: test.name},
				Version: "1.0",
			})
			require.NoError(t, err)
			h, err := NewPurlPackageVersion(purl)
			require.NoError(t, err)
			assert.Equal(t, test.ecosystem, h.Ecosystem())
			assert.Equal(t, test.want, h.Name())
		})
	}
}

// TestPurlObservedNameMirrorsParser guards the split that purlObservedName
// copies from packageurl.FromString. The two must agree on every purl up to
// the parser's own type adjustment, or an upgrade of the parser would move
// the identity boundary without a failing test.
func TestPurlObservedCoordinatesMirrorsParser(t *testing.T) {
	purls := []string{
		"pkg:golang/example.com/Owner/Library@v1.0.0",
		"PKG:golang/example.com/Owner/Library@v1.0.0",
		"pkg:///golang/example.com/Owner//Library@v1.0.0?type=module#cmd/tool",
		"pkg:golang/example.com/Owner%2FLibrary@v1.0.0%2Bincompatible",
		"pkg:pypi/Flask_RESTful@1.0",
		"pkg:npm/%40Vue/Reactivity@3.0.0",
		"pkg:composer/Vendor-A/Library@1.0.0",
		"pkg:github/Owner/Library@main",
		"pkg:bitbucket/Owner/Library@244fd47",
		"pkg:gitlab/Group/Project@1.2",
		"pkg:maven/com.google.Guava/guava@32.0",
		"pkg:nuget/Newtonsoft.Json@13.0.1",
		"pkg:gem/Nokogiri",
	}

	adjust := func(purlType, s string) string {
		switch purlType {
		case packageurl.TypeGolang, packageurl.TypeGithub, packageurl.TypeBitbucket, packageurl.TypeComposer:
			return strings.ToLower(s)
		case packageurl.TypePyPi:
			return strings.ToLower(strings.ReplaceAll(s, "_", "-"))
		}
		return s
	}

	for _, purl := range purls {
		t.Run(purl, func(t *testing.T) {
			parsed, err := packageurl.FromString(purl)
			require.NoError(t, err)
			typ, namespace, name, version, err := purlObservedCoordinates(purl)
			require.NoError(t, err)

			assert.Equal(t, parsed.Namespace, adjust(parsed.Type, namespace))
			assert.Equal(t, parsed.Name, adjust(parsed.Type, name))
			assert.Equal(t, parsed.Version, version)
			assert.Equal(t, parsed.Type, typ)
		})
	}
}
