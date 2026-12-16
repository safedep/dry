package cloud

import (
	"strings"

	"github.com/safedep/dry/keychain"
)

const (
	// DefaultAppName is the shared keychain application name used by all SafeDep tools.
	DefaultAppName = "safedep"

	// DefaultProfile is the default credential profile name.
	DefaultProfile = "default"
)

// KeychainOption configures keychain-based credential store and resolver.
type KeychainOption func(*keychainConfig)

type keychainConfig struct {
	appName                  string
	profile                  string
	keychain                 keychain.Keychain
	insecureFileFallback     bool
	insecureFileFallbackPath string
	workloadExchangeAddr     string
}

// WithAppName overrides the default application name for the keychain.
func WithAppName(name string) KeychainOption {
	return func(c *keychainConfig) {
		c.appName = name
	}
}

// WithProfile selects a named credential profile. Defaults to "default".
// Empty or whitespace-only values are normalized to DefaultProfile.
func WithProfile(profile string) KeychainOption {
	return func(c *keychainConfig) {
		if strings.TrimSpace(profile) == "" {
			c.profile = DefaultProfile
			return
		}
		c.profile = profile
	}
}

// WithKeychainHandle injects an existing keychain instance.
// The caller owns the lifecycle (Close) when this option is used.
func WithKeychainHandle(kc keychain.Keychain) KeychainOption {
	return func(c *keychainConfig) {
		c.keychain = kc
	}
}

// WithInsecureFileFallback enables plaintext file storage
// when the OS keychain is unavailable.
func WithInsecureFileFallback() KeychainOption {
	return func(c *keychainConfig) {
		c.insecureFileFallback = true
	}
}

// WithInsecureFileFallbackPath sets a custom file path for the insecure
// file fallback. Implies WithInsecureFileFallback.
func WithInsecureFileFallbackPath(path string) KeychainOption {
	return func(c *keychainConfig) {
		c.insecureFileFallback = true
		c.insecureFileFallbackPath = path
	}
}

// WithWorkloadExchangeAddr sets the host:port that the workload identity
// exchange dials, such as the address of cloudtarget.DataPlaneAddr. The
// exchange, the refresh and the revocation of a workload credential use it.
// It wins over SAFEDEP_CLOUD_DATA_ADDR and over the default. An empty addr
// changes nothing. Only NewDefaultCredentialResolver reads it.
//
// The exchange sends the workload identity token of the job. So a tool that
// dials the data plane with WithDataPlaneAddr passes the same address here.
func WithWorkloadExchangeAddr(addr string) KeychainOption {
	return func(c *keychainConfig) {
		if addr != "" {
			c.workloadExchangeAddr = addr
		}
	}
}

func buildKeychainConfig(opts []KeychainOption) keychainConfig {
	cfg := keychainConfig{
		appName: DefaultAppName,
		profile: DefaultProfile,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

func (c *keychainConfig) keyForField(field string) string {
	return c.profile + "/" + field
}
