// Package usercloud reads and decodes the user cloud file. Package cloud and
// package cloud/managed both read the file through it, so both apply the
// same limits and decode the same bytes with the same rules.
package usercloud

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/safedep/dry/cloud/internal/smallfile"
)

// ErrInvalid is the error of a user cloud file that exists but cannot be
// read, is not a regular file, is too large, does not parse, or holds an
// unknown cloud.key_storage.
var ErrInvalid = errors.New("cloud: invalid user cloud file")

const (
	KeyStorageKeychain = "keychain"
	KeyStorageFile     = "file"
)

// Keys holds the keys of the user cloud file that every SafeDep tool reads.
type Keys struct {
	Tenant     string
	KeyStorage string
	EndpointID string
}

// fileYAML is the shape of the user cloud file. The file has more keys. The
// parse ignores them, so a newer writer does not break an older reader.
type fileYAML struct {
	Cloud struct {
		Tenant     string `yaml:"tenant"`
		KeyStorage string `yaml:"key_storage"`
		EndpointID string `yaml:"endpoint_id"`
	} `yaml:"cloud"`
}

// Path returns the path of the user cloud file:
//   - Linux: $XDG_CONFIG_HOME/safedep/cloud.yml, default ~/.config/safedep/cloud.yml
//   - macOS: ~/Library/Application Support/safedep/cloud.yml
//   - Windows: %APPDATA%\safedep\cloud.yml
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cloud: failed to find the user config directory: %w", err)
	}
	return filepath.Join(dir, "safedep", "cloud.yml"), nil
}

// Load reads the file at path once and decodes it. It returns the content
// with the keys, so that a caller that reads more keys decodes the same
// bytes. A file that does not exist gives KeyStorageKeychain and nil data.
//
// When the content does not pass Decode, Load returns the content with the
// error. The reader of the endpoint id then reads the id with Parse, because
// a key storage that is not valid must not hide the endpoint id.
func Load(path string) (Keys, []byte, error) {
	data, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Keys{KeyStorage: KeyStorageKeychain}, nil, nil
	}
	if err != nil {
		return Keys{}, nil, err
	}
	k, err := Decode(path, data)
	if err != nil {
		return Keys{}, data, err
	}
	return k, data, nil
}

// Decode returns the keys of the content of a user cloud file and checks
// cloud.key_storage. name is the subject of the error, such as the path of
// the file. An error wraps ErrInvalid.
func Decode(name string, data []byte) (Keys, error) {
	k, err := Parse(name, data)
	if err != nil {
		return Keys{}, err
	}
	switch k.KeyStorage {
	case "":
		k.KeyStorage = KeyStorageKeychain
	case KeyStorageKeychain, KeyStorageFile:
	default:
		return Keys{}, fmt.Errorf("%w: %s: cloud.key_storage is not %q or %q",
			ErrInvalid, name, KeyStorageKeychain, KeyStorageFile)
	}
	return k, nil
}

// Parse returns the keys as the content holds them, with no check of
// cloud.key_storage. A reader of the endpoint id uses it, so that a wrong
// key storage does not hide the endpoint id.
func Parse(name string, data []byte) (Keys, error) {
	var f fileYAML
	if err := yaml.Unmarshal(data, &f); err != nil {
		return Keys{}, notValidYAML(name, err)
	}
	return Keys{Tenant: strings.TrimSpace(f.Cloud.Tenant), KeyStorage: f.Cloud.KeyStorage, EndpointID: f.Cloud.EndpointID}, nil
}

// notValidYAML returns the error of content that does not decode. It gives
// the line and the column of the fault and drops the text of the parser.
// That text can quote a name or a line of the file, and a person can paste
// an API key into the file. A tool prints this error to logs and to status.
func notValidYAML(name string, err error) error {
	var yerr yaml.Error
	if errors.As(err, &yerr) {
		if tok := yerr.GetToken(); tok != nil && tok.Position != nil {
			return fmt.Errorf("%w: %s is not valid YAML at line %d, column %d",
				ErrInvalid, name, tok.Position.Line, tok.Position.Column)
		}
	}
	return fmt.Errorf("%w: %s is not valid YAML", ErrInvalid, name)
}

// readFile reads the file at path with the limits of smallfile.Read. A
// missing file gives an error that wraps fs.ErrNotExist. Every other error
// wraps ErrInvalid and names the file.
func readFile(path string) ([]byte, error) {
	data, err := smallfile.Read(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalid, path, err)
	}
	return data, err
}
