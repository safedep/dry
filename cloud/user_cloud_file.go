package cloud

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/safedep/dry/cloud/endpointidentity"
	"github.com/safedep/dry/cloud/internal/managedpath"
	"github.com/safedep/dry/cloud/internal/usercloud"
	"github.com/safedep/dry/log"
)

// KeyStorage says where the shared credential of the SafeDep tools is. The
// value is cloud.key_storage in the user cloud file.
type KeyStorage string

const (
	// KeyStorageKeychain keeps the credential in the OS keychain. It is the
	// default.
	KeyStorageKeychain KeyStorage = usercloud.KeyStorageKeychain

	// KeyStorageFile keeps the credential in the plaintext file of
	// dry/keychain, for a machine with no OS keychain.
	KeyStorageFile KeyStorage = usercloud.KeyStorageFile
)

// ErrInvalidUserCloudFile is returned when the user cloud file exists but
// cannot be read, is not a regular file, is too large, does not parse, or
// holds an unknown cloud.key_storage. It does not wrap
// ErrMissingCredentials: the caller must show it, not treat it as a missing
// sign-in.
var ErrInvalidUserCloudFile = usercloud.ErrInvalid

const (
	userCloudDirName  = "safedep"
	userCloudFileName = "cloud.yml"

	maxUserCloudFileSize = usercloud.MaxSize
)

// UserCloudFile holds the keys of the user cloud file that the SafeDep
// tools read.
type UserCloudFile struct {
	// Path is the path of the user cloud file. It is empty when the user
	// config directory cannot be found.
	Path string
	// Tenant is cloud.tenant with no white space at the start or the end.
	// It is empty when the file does not exist or names no tenant.
	Tenant string
	// KeyStorage is cloud.key_storage. It is KeyStorageKeychain when the
	// file does not exist or has no cloud.key_storage.
	KeyStorage KeyStorage
	// EndpointID is cloud.endpoint_id as the file holds it. It is empty when
	// the file does not exist or names no endpoint id. ReadUserCloudFile does
	// not check it. ReadUserEndpointID does.
	EndpointID string
}

// managedProbe is a variable so that tests can replace the sources and the
// stat.
var managedProbe = managedpath.DefaultProbe()

// UserCloudFilePath returns the path of the user cloud file:
//   - Linux: $XDG_CONFIG_HOME/safedep/cloud.yml, default ~/.config/safedep/cloud.yml
//   - macOS: ~/Library/Application Support/safedep/cloud.yml
//   - Windows: %APPDATA%\safedep\cloud.yml
//
// The SafeDep CLI writes the file with WriteUserCloudFile. Other tools only
// read it.
func UserCloudFilePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cloud: failed to find the user config directory: %w", err)
	}
	return filepath.Join(dir, userCloudDirName, userCloudFileName), nil
}

// ReadKeyStorage returns where the shared credential of the SafeDep tools
// is.
//
// On a managed endpoint it returns KeyStorageKeychain and does not read the
// user cloud file. The shared managed file decides there, and it has no
// key_storage, because the daemon keeps the key in the API key file of the
// machine. A user setting must not move the credential on such a machine.
//
// A managed source that is present but that an account other than the
// system account can change also gives KeyStorageKeychain, with no error.
// cloud/managed reports that source as an error. The keychain is the
// default, so no file that a user can write decides the storage on a
// machine with a managed source.
//
// Otherwise it returns cloud.key_storage of the user cloud file, as
// ReadUserCloudFile reads it, with the same errors.
func ReadKeyStorage() (KeyStorage, error) {
	if source, err := managedProbe.Find(); source != "" {
		if err == nil {
			log.Debugf("cloud: %s makes a managed endpoint, so the user cloud file does not decide the key storage", source)
		}
		return KeyStorageKeychain, nil
	}

	f, err := ReadUserCloudFile()
	if err != nil {
		return "", err
	}
	return f.KeyStorage, nil
}

// ReadUserEndpointID returns cloud.endpoint_id of the user cloud file. The
// SafeDep CLI writes it with WriteUserCloudEndpointID on a host where nothing
// else names the endpoint, such as a container with no machine id. Every tool
// and every scheduled job of the user then checks in as one endpoint, also
// with no SAFEDEP_ENDPOINT_ID in its environment.
//
// On a managed endpoint it returns no id and reads no file, as
// ReadKeyStorage does. The daemon names the endpoint there, and a file that a
// user can write must not move it.
//
// Otherwise it reads the file as ReadUserCloudFile does, with the same
// errors. It does not check cloud.key_storage. A key storage that is not
// valid stops the credential, and it must not also stop the endpoint id. An
// id that does not pass endpointidentity.ValidateEndpointID is an error that
// wraps ErrInvalidUserCloudFile and endpointidentity.ErrInvalidEndpointID.
// The error names the file and not the value, because a person can paste an
// API key into the file.
func ReadUserEndpointID() (string, error) {
	if source, err := managedProbe.Find(); source != "" {
		if err == nil {
			log.Debugf("cloud: %s makes a managed endpoint, so the user cloud file does not name the endpoint", source)
		}
		return "", nil
	}

	path, err := UserCloudFilePath()
	if err != nil {
		return "", nil
	}
	data, err := readUserCloudFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	k, err := usercloud.Parse(path, data)
	if err != nil {
		return "", err
	}

	id := k.EndpointID
	if id == "" {
		return "", nil
	}
	if endpointidentity.ValidateEndpointID(id) != nil {
		return "", fmt.Errorf("%w: %s: cloud.endpoint_id is not a valid endpoint id: %w",
			ErrInvalidUserCloudFile, path, endpointidentity.ErrInvalidEndpointID)
	}
	return id, nil
}

// ReadUserCloudFile returns the tenant and the key storage of the user
// cloud file. It reads the file also on a managed endpoint. A caller that
// must follow the mode of the machine uses cloud/managed.
//
// It returns no tenant and KeyStorageKeychain when the file does not
// exist, when the file has no such keys, and when the user config directory
// cannot be found. In these cases no file chose the plaintext storage, so
// the credential stays in the OS keychain.
//
// A file that exists but cannot be read, is not a regular file, is larger
// than 1 MiB, does not decode, or holds a cloud.key_storage other than
// "keychain" or "file", is an error that wraps ErrInvalidUserCloudFile. The
// caller then fails visibly. It does not guess the storage, because a wrong
// guess either reads a plaintext file that the user did not choose or hides
// the credential that the user saved. The error names the file and, for a
// file that does not decode, the line and the column. It never quotes the
// content of the file, because a person can paste an API key into it.
func ReadUserCloudFile() (UserCloudFile, error) {
	path, err := UserCloudFilePath()
	if err != nil {
		return UserCloudFile{KeyStorage: KeyStorageKeychain}, nil
	}
	k, _, err := usercloud.Load(path)
	if err != nil {
		return UserCloudFile{}, err
	}
	f := fromKeys(k)
	f.Path = path
	return f, nil
}

// decodeUserCloudFile decodes the content of a user cloud file with the
// decoder of ReadUserCloudFile, so that WriteUserCloudFile checks its edit
// as the tools read it. An error wraps ErrInvalidUserCloudFile.
func decodeUserCloudFile(name string, data []byte) (UserCloudFile, error) {
	k, err := usercloud.Decode(name, data)
	if err != nil {
		return UserCloudFile{}, err
	}
	return fromKeys(k), nil
}

func fromKeys(k usercloud.Keys) UserCloudFile {
	return UserCloudFile{Tenant: k.Tenant, KeyStorage: KeyStorage(k.KeyStorage), EndpointID: k.EndpointID}
}

func readUserCloudFile(path string) ([]byte, error) {
	return usercloud.ReadFile(path)
}
