package cloud

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/goccy/go-yaml"
)

// KeyStorage says where the shared credential of the SafeDep tools is. The
// value is cloud.key_storage in the user cloud file.
type KeyStorage string

const (
	// KeyStorageKeychain keeps the credential in the OS keychain. It is the
	// default.
	KeyStorageKeychain KeyStorage = "keychain"

	// KeyStorageFile keeps the credential in the plaintext file of
	// dry/keychain, for a machine with no OS keychain.
	KeyStorageFile KeyStorage = "file"
)

// ErrInvalidUserCloudFile is returned when the user cloud file exists but
// cannot be read, is not a regular file, is too large, does not parse, or
// holds an unknown cloud.key_storage. It does not wrap
// ErrMissingCredentials: the caller must show it, not treat it as a missing
// sign-in.
var ErrInvalidUserCloudFile = errors.New("cloud: invalid user cloud file")

const (
	userCloudDirName  = "safedep"
	userCloudFileName = "cloud.yml"

	// maxUserCloudFileSize limits the read. The file holds a few keys.
	maxUserCloudFileSize = 1 << 20
)

// userCloudFile holds the keys of the user cloud file that dry reads. The
// file has more keys, such as the tenant. The parse ignores them, so a
// newer writer does not break an older reader.
type userCloudFile struct {
	Cloud struct {
		KeyStorage string `yaml:"key_storage"`
	} `yaml:"cloud"`
}

// UserCloudFilePath returns the path of the user cloud file:
//   - Linux: $XDG_CONFIG_HOME/safedep/cloud.yml, default ~/.config/safedep/cloud.yml
//   - macOS: ~/Library/Application Support/safedep/cloud.yml
//   - Windows: %APPDATA%\safedep\cloud.yml
//
// The SafeDep CLI writes the file. Tools only read it.
func UserCloudFilePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cloud: failed to find the user config directory: %w", err)
	}
	return filepath.Join(dir, userCloudDirName, userCloudFileName), nil
}

// ReadKeyStorage returns cloud.key_storage from the user cloud file.
//
// It returns KeyStorageKeychain when the file does not exist, when the file
// has no cloud.key_storage, and when the user config directory cannot be
// found. In these cases no file chose the plaintext storage, so the
// credential stays in the OS keychain.
//
// A file that exists but cannot be read, or that holds a value other than
// "keychain" or "file", is an error that wraps ErrInvalidUserCloudFile. The
// caller then fails visibly. It does not guess the storage, because a wrong
// guess either reads a plaintext file that the user did not choose or hides
// the credential that the user saved. The error names the file and, for a
// file that does not decode, the line and the column. It never quotes the
// content of the file, because a person can paste an API key into it.
//
// It does not yet ignore the user cloud file on a managed endpoint, where
// the shared managed file decides. The reader of the shared managed file
// takes over that rule.
func ReadKeyStorage() (KeyStorage, error) {
	path, err := UserCloudFilePath()
	if err != nil {
		return KeyStorageKeychain, nil
	}

	data, err := readUserCloudFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return KeyStorageKeychain, nil
	}
	if err != nil {
		return "", err
	}

	var f userCloudFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return "", notValidYAML(path, err)
	}

	switch storage := KeyStorage(f.Cloud.KeyStorage); storage {
	case "", KeyStorageKeychain:
		return KeyStorageKeychain, nil
	case KeyStorageFile:
		return KeyStorageFile, nil
	default:
		return "", fmt.Errorf("%w: %s: cloud.key_storage is not %q or %q",
			ErrInvalidUserCloudFile, path, KeyStorageKeychain, KeyStorageFile)
	}
}

// notValidYAML returns the error of a file that does not decode. It gives
// the line and the column of the fault and drops the text of the parser.
// That text can quote a name or a line of the file, and a person can paste
// an API key into the file. A tool prints this error to logs and to status.
func notValidYAML(path string, err error) error {
	var yerr yaml.Error
	if errors.As(err, &yerr) {
		if tok := yerr.GetToken(); tok != nil && tok.Position != nil {
			return fmt.Errorf("%w: %s is not valid YAML at line %d, column %d",
				ErrInvalidUserCloudFile, path, tok.Position.Line, tok.Position.Column)
		}
	}
	return fmt.Errorf("%w: %s is not valid YAML", ErrInvalidUserCloudFile, path)
}

// readUserCloudFile reads a regular file of at most maxUserCloudFileSize
// bytes. The stat before the open keeps a FIFO at the path from blocking
// the tool. The file belongs to the user, so a symlink is followed.
func readUserCloudFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalidUserCloudFile, path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalidUserCloudFile, path)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalidUserCloudFile, path, err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxUserCloudFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalidUserCloudFile, path, err)
	}
	if len(data) > maxUserCloudFileSize {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrInvalidUserCloudFile, path, maxUserCloudFileSize)
	}
	return data, nil
}
