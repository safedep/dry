package managed

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/safedep/dry/cloud/internal/managedpath"
)

// Document is version 1 of cloud.yml: the shared managed file that IT
// installs, or the user cloud file. The fields hold the values of the file and
// nothing else. A field is empty when the file does not set the key.
//
// The defaults are in the accessors, such as CloudEnabled and StaleAfter. Only
// the accessors are a stable API for the meaning of a key. A tool reads a key
// through its accessor, so that every tool applies the same default.
type Document struct {
	Version       int                `yaml:"version"`
	MinCLIVersion string             `yaml:"min_cli_version,omitempty"`
	Cloud         Cloud              `yaml:"cloud,omitempty"`
	Endpoint      Endpoint           `yaml:"endpoint,omitempty"`
	Labels        map[string]string  `yaml:"labels,omitempty"`
	UseCases      map[string]UseCase `yaml:"use_cases,omitempty"`
	Tools         map[string]Tool    `yaml:"tools,omitempty"`
	Distribution  Distribution       `yaml:"distribution,omitempty"`
	Network       Network            `yaml:"network,omitempty"`
	Support       Support            `yaml:"support,omitempty"`
	Integrity     Integrity          `yaml:"integrity,omitempty"`
	Lock          []Lock             `yaml:"lock,omitempty"`
}

// Cloud is the cloud link. The two files hold two different credentials:
// the user cloud file points to the credential of a person, and the shared
// managed file points to the credential of the machine.
type Cloud struct {
	// Enabled turns the cloud link on or off for every tool. A nil value
	// keeps the default of CloudEnabled.
	Enabled *bool `yaml:"enabled,omitempty"`

	// Tenant is the tenant domain, as team.org.safedep.io. The shared
	// managed file must set it while the cloud link is on.
	Tenant string `yaml:"tenant,omitempty"`

	// EndpointURL is the SafeDep API. Only the shared managed file sets it,
	// so a user cannot send the requests of the tools to another server.
	EndpointURL string `yaml:"endpoint_url,omitempty"`

	// APIKeyFile is the path of the machine API key file that IT provisions
	// for a managed endpoint. It is not the credential of a person, which
	// KeyStorage locates. The default is cloud/api-key in the machine folder
	// (APIKeyFilePath).
	APIKeyFile string `yaml:"api_key_file,omitempty"`

	// StaleAfter is the time with no policy fetch after which the endpoint
	// warns and reports. The accessor of the same name gives the default and
	// the range.
	StaleAfter string `yaml:"stale_after,omitempty"`

	// KeyStorage says where the credential of the user from safedep auth
	// login is: keychain (the OS keychain, the default) or file (the
	// plaintext file of dry/keychain, for a machine with no keychain). Only
	// the user cloud file sets it. A managed endpoint uses APIKeyFile.
	KeyStorage string `yaml:"key_storage,omitempty"`

	// EndpointID names the endpoint where nothing else names it, such as a
	// container with no machine id. Only the user cloud file sets it. On a
	// managed endpoint the daemon names the endpoint.
	EndpointID string `yaml:"endpoint_id,omitempty"`
}

// Endpoint describes the machine to SafeDep Cloud.
type Endpoint struct {
	AssetTag string `yaml:"asset_tag,omitempty"`
}

// UseCase is one entry of use_cases.
type UseCase struct {
	// Enabled turns the use case on or off on the endpoint. A nil value
	// keeps the default of UseCaseEnabled, so a file that names a use case
	// with no enabled key changes nothing.
	Enabled *bool `yaml:"enabled,omitempty"`
}

// Tool is one entry of tools. Binary is a key of the shared managed file only.
type Tool struct {
	Cloud  *bool  `yaml:"cloud,omitempty"`
	Setup  string `yaml:"setup,omitempty"`
	Binary string `yaml:"binary,omitempty"`
}

// Distribution says which tool versions IT installs.
type Distribution struct {
	Channel string `yaml:"channel,omitempty"`
	Suite   string `yaml:"suite,omitempty"`
}

// Network is the route to SafeDep Cloud of a managed endpoint.
type Network struct {
	Proxy  string `yaml:"proxy,omitempty"`
	CAFile string `yaml:"ca_file,omitempty"`
}

// Support is the help desk text that a tool shows in a block message.
type Support struct {
	Contact string `yaml:"contact,omitempty"`
	URL     string `yaml:"url,omitempty"`
}

// Integrity says what the per-user job does when a tool setup changed.
type Integrity struct {
	Response string `yaml:"response,omitempty"`
}

// Lock is one entry of lock. It names a path of the policy contract, such as
// package_admission.cooldown.min_age. A tool that binds a key to the path
// keeps the value of its tool baseline there: it drops the value from the
// cloud and refuses an environment variable or a flag for the key.
//
// Effect is set only on core.package_rules. With TRUST the tool drops the
// trust entries from the cloud and keeps the block entries. An effect that
// this version does not know reads as no effect, so the lock holds the whole
// path, and Load reports it.
//
// A lock is fixed: the value at its path never changes. An entry with a key
// that this version does not know is still a lock on its path. The reader
// reports the key and keeps the lock, so a newer file never loosens a lock
// on an older tool.
type Lock struct {
	Path   string `yaml:"path"`
	Effect string `yaml:"effect,omitempty"`
}

// The values of the enumerated keys that this version knows. A value that
// this version does not know gives the issue UNSUPPORTED_VALUE, and the entry
// that holds it does nothing.
const (
	SetupManaged = "managed"
	SetupOff     = "off"

	ResponseRepair = "repair"
	ResponseReport = "report"

	ChannelStable = "stable"

	LockEffectTrust = "TRUST"
)

// defaultStaleAfter is the default of cloud.stale_after.
const defaultStaleAfter = 7 * 24 * time.Hour

// defaultUseCases are the use cases that run when the file does not name
// them. A use case that a later version adds stays off until the file turns
// it on.
var defaultUseCases = map[string]bool{"packages": true, "inventory": true}

// apiKeyFileName is the API key file in the machine folder of SafeDep.
var apiKeyFileName = filepath.Join("cloud", "api-key")

// CloudEnabled reports whether the cloud link is on. The default is true.
func (d Document) CloudEnabled() bool {
	return boolOr(d.Cloud.Enabled, true)
}

// UseCaseEnabled reports whether the use case id runs. The default is true
// for packages and inventory, and false for every other id.
func (d Document) UseCaseEnabled(id string) bool {
	if uc, ok := d.UseCases[id]; ok && uc.Enabled != nil {
		return *uc.Enabled
	}
	return defaultUseCases[id]
}

// ToolCloud reports whether the tool links to SafeDep Cloud. It is false when
// the cloud link is off for every tool. Otherwise the default is true.
func (d Document) ToolCloud(tool string) bool {
	return d.CloudEnabled() && boolOr(d.Tools[tool].Cloud, true)
}

// ToolSetup returns tools.<tool>.setup. The default is SetupManaged. A caller
// that gets a value other than SetupManaged and SetupOff reports the tool as
// unsupported and changes nothing for it.
func (d Document) ToolSetup(tool string) string {
	if s := d.Tools[tool].Setup; s != "" {
		return s
	}
	return SetupManaged
}

// StaleAfter returns cloud.stale_after. The default is 7 days. Load and
// Marshal refuse a value out of the range from 1 hour to 90 days.
func (d Document) StaleAfter() time.Duration {
	if v, err := parseStaleAfter(d.Cloud.StaleAfter); err == nil {
		return v
	}
	return defaultStaleAfter
}

// APIKeyFilePath returns cloud.api_key_file. The default is the API key file
// in the machine folder:
//   - Linux: /etc/safedep/cloud/api-key
//   - macOS: /Library/Application Support/safedep/cloud/api-key
//   - Windows: %ProgramData%\safedep\cloud\api-key
//
// It returns an error when the file sets no path and the machine folder
// cannot be found. Only Windows can fail so.
func (d Document) APIKeyFilePath() (string, error) {
	if d.Cloud.APIKeyFile != "" {
		return d.Cloud.APIKeyFile, nil
	}
	dir, err := managedpath.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, apiKeyFileName), nil
}

// OutdatedFor reports whether cliVersion is older than min_cli_version. An
// older CLI applies the keys that it knows and reports that it is outdated.
// It is false when the file sets no min_cli_version, and when cliVersion is
// not a semantic version, such as the version of a development build. A
// leading "v" is accepted.
func (d Document) OutdatedFor(cliVersion string) bool {
	if d.MinCLIVersion == "" {
		return false
	}
	cli := "v" + strings.TrimPrefix(cliVersion, "v")
	if !semver.IsValid(cli) {
		return false
	}
	return semver.Compare(cli, "v"+d.MinCLIVersion) < 0
}

// isSemver accepts a semantic version with no leading "v", as min_cli_version
// holds it.
func isSemver(s string) bool {
	return semver.IsValid("v"+s) && semver.Canonical("v"+s) == "v"+s
}

func boolOr(b *bool, def bool) bool {
	if b == nil {
		return def
	}
	return *b
}

// maxStaleAfter is the upper end of the range of cloud.stale_after.
const maxStaleAfter = 90 * 24 * time.Hour

var errStaleAfterForm = errors.New("must be a count and a unit, h or d, such as 7d")

// parseStaleAfter reads a count and a unit: h for hours, d for days, as in
// 7d or 36h. The range is 1 hour to 90 days.
func parseStaleAfter(s string) (time.Duration, error) {
	if len(s) < 2 {
		return 0, errStaleAfterForm
	}
	unit := time.Hour
	switch s[len(s)-1] {
	case 'h':
	case 'd':
		unit = 24 * time.Hour
	default:
		return 0, errStaleAfterForm
	}
	digits := s[:len(s)-1]
	if digits[0] < '1' || digits[0] > '9' {
		return 0, errStaleAfterForm
	}
	n, err := strconv.ParseUint(digits, 10, 32)
	if err != nil {
		return 0, errStaleAfterForm
	}
	// The count is checked before the multiplication, so a large count
	// cannot overflow into a duration that passes the range. A count of at
	// least 1 is at least 1 hour.
	if n > uint64(maxStaleAfter/unit) {
		return 0, errors.New("must be from 1h to 90d")
	}
	return time.Duration(n) * unit, nil
}
