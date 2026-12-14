// Package usercloud reads and decodes the user cloud file. Package cloud and
// package cloud/managed both read the file through it, so both apply the
// same limits and decode the same bytes with the same rules.
package usercloud

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/goccy/go-yaml"
)

// ErrInvalid is the error of a user cloud file that exists but cannot be
// read, is not a regular file, is too large, does not parse, or holds an
// unknown cloud.key_storage.
var ErrInvalid = errors.New("cloud: invalid user cloud file")

// MaxSize limits the read. The file holds a few keys.
const MaxSize = 1 << 20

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

// Load reads the file at path once and decodes it. It returns the content
// with the keys, so that a caller that reads more keys decodes the same
// bytes. A file that does not exist gives KeyStorageKeychain and nil data.
func Load(path string) (Keys, []byte, error) {
	data, err := ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Keys{KeyStorage: KeyStorageKeychain}, nil, nil
	}
	if err != nil {
		return Keys{}, nil, err
	}
	k, err := Decode(path, data)
	if err != nil {
		return Keys{}, nil, err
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

// ReadFile reads a regular file of at most MaxSize bytes. It opens the file
// once and checks the type on the open handle, so the path cannot change to
// another file between the check and the read. The open does not wait on a
// FIFO. The file belongs to the user, so a symlink is followed.
func ReadFile(path string) ([]byte, error) {
	f, err := openFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalid, path, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalid, path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalid, path)
	}

	data, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalid, path, err)
	}
	if len(data) > MaxSize {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrInvalid, path, MaxSize)
	}
	return data, nil
}
