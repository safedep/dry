package cloud

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/goccy/go-yaml"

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

// userCloudFileYAML is the shape of the user cloud file. The file has more
// keys. The parse ignores them, so a newer writer does not break an older
// reader.
type userCloudFileYAML struct {
	Cloud struct {
		Tenant     string `yaml:"tenant"`
		KeyStorage string `yaml:"key_storage"`
		EndpointID string `yaml:"endpoint_id"`
	} `yaml:"cloud"`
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
	var f userCloudFileYAML
	if err := yaml.Unmarshal(data, &f); err != nil {
		return "", notValidYAML(path, err)
	}

	id := f.Cloud.EndpointID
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
	f, _, err := readUserCloudFileContent()
	return f, err
}

func init() {
	usercloud.Read = func() (usercloud.File, error) {
		f, data, err := readUserCloudFileContent()
		return usercloud.File{Path: f.Path, Tenant: f.Tenant, KeyStorage: string(f.KeyStorage), EndpointID: f.EndpointID, Data: data}, err
	}
}

// readUserCloudFileContent returns the result of ReadUserCloudFile and the
// content that it decoded.
func readUserCloudFileContent() (UserCloudFile, []byte, error) {
	path, err := UserCloudFilePath()
	if err != nil {
		return UserCloudFile{KeyStorage: KeyStorageKeychain}, nil, nil
	}

	data, err := readUserCloudFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return UserCloudFile{Path: path, KeyStorage: KeyStorageKeychain}, nil, nil
	}
	if err != nil {
		return UserCloudFile{}, nil, err
	}

	f, err := decodeUserCloudFile(path, data)
	if err != nil {
		return UserCloudFile{}, nil, err
	}
	f.Path = path
	return f, data, nil
}

// decodeUserCloudFile returns the tenant and the key storage of the content
// of a user cloud file. ReadUserCloudFile and WriteUserCloudFile both use
// it, so that the writer checks its edit with the decoder of the tools.
// name is the subject of the error, such as the path of the file. An error
// wraps ErrInvalidUserCloudFile.
func decodeUserCloudFile(name string, data []byte) (UserCloudFile, error) {
	var f userCloudFileYAML
	if err := yaml.Unmarshal(data, &f); err != nil {
		return UserCloudFile{}, notValidYAML(name, err)
	}

	var storage KeyStorage
	switch KeyStorage(f.Cloud.KeyStorage) {
	case "", KeyStorageKeychain:
		storage = KeyStorageKeychain
	case KeyStorageFile:
		storage = KeyStorageFile
	default:
		return UserCloudFile{}, fmt.Errorf("%w: %s: cloud.key_storage is not %q or %q",
			ErrInvalidUserCloudFile, name, KeyStorageKeychain, KeyStorageFile)
	}
	return UserCloudFile{Tenant: strings.TrimSpace(f.Cloud.Tenant), KeyStorage: storage, EndpointID: f.Cloud.EndpointID}, nil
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
				ErrInvalidUserCloudFile, name, tok.Position.Line, tok.Position.Column)
		}
	}
	return fmt.Errorf("%w: %s is not valid YAML", ErrInvalidUserCloudFile, name)
}

// readUserCloudFile reads a regular file of at most maxUserCloudFileSize
// bytes. It opens the file once and checks the type on the open handle, so
// the path cannot change to another file between the check and the read.
// The open does not wait on a FIFO. The file belongs to the user, so a
// symlink is followed.
func readUserCloudFile(path string) ([]byte, error) {
	f, err := openUserCloudFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalidUserCloudFile, path, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalidUserCloudFile, path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalidUserCloudFile, path)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxUserCloudFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read %s: %w", ErrInvalidUserCloudFile, path, err)
	}
	if len(data) > maxUserCloudFileSize {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrInvalidUserCloudFile, path, maxUserCloudFileSize)
	}
	return data, nil
}
