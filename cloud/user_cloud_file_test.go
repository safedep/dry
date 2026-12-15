package cloud

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/cloud/endpointidentity"
	"github.com/safedep/dry/keychain"
	"github.com/safedep/dry/systemtrust"
)

// isolateUserDirs points the user config and state directories of every OS
// at a temp dir, so that a test never reads or writes the files of the
// person who runs it. It returns the path of the user cloud file.
func isolateUserDirs(t testing.TB) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("APPDATA", filepath.Join(root, "appdata"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "localappdata"))

	path, err := UserCloudFilePath()
	require.NoError(t, err)
	return path
}

// useManagedSources replaces the managed sources of this OS with paths. The
// test owns the files, so the check of the owner accepts every source unless
// a test replaces it.
func useManagedSources(t testing.TB, paths ...string) {
	t.Helper()
	orig := managedProbe
	t.Cleanup(func() { managedProbe = orig })
	managedProbe.Sources = func() ([]string, error) { return paths, nil }
	managedProbe.RequireSystemControlled = func(string) error { return nil }
}

func writeUserCloudFile(t testing.TB, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// fakeOSKeychain stands in for the OS keychain of the machine. A nil
// osKeychain means that the machine has none, as on headless Linux. The
// plaintext file of dry/keychain stays real.
func fakeOSKeychain(t *testing.T, osKeychain keychain.Keychain) {
	t.Helper()
	orig := newKeychain
	t.Cleanup(func() { newKeychain = orig })

	newKeychain = func(cfg keychain.Config) (keychain.Keychain, error) {
		switch {
		case cfg.InsecureFileOnly:
			return orig(cfg)
		case osKeychain != nil:
			return osKeychain, nil
		case cfg.InsecureFileFallback:
			cfg.InsecureFileOnly = true
			return orig(cfg)
		default:
			return nil, errors.New("keychain: OS keychain unavailable")
		}
	}
}

// saveToPlaintextFile saves an API key into the default plaintext file of
// dry/keychain, as `setup install --insecure-keychain-fallback` does on a
// machine with no keychain.
func saveToPlaintextFile(t *testing.T, apiKey, tenant string) {
	t.Helper()
	kc, err := keychain.New(keychain.Config{AppName: DefaultAppName, InsecureFileOnly: true})
	require.NoError(t, err)
	store, err := NewKeychainCredentialStore(WithKeychainHandle(kc))
	require.NoError(t, err)
	require.NoError(t, store.SaveAPIKeyCredential(apiKey, tenant))
	require.NoError(t, store.Close())
	require.NoError(t, kc.Close())
}

func clearCredentialEnv(t *testing.T) {
	t.Helper()
	t.Setenv(apiKeyEnvVar, "")
	t.Setenv(tenantEnvVar, "")
	t.Setenv(ProfileEnvVar, "")
}

// On a machine with no keychain, the CLI saves the key in the plaintext file
// and writes cloud.key_storage: file. pmg, vet and the CLI then find the key
// with no flag or setting of their own. With keychain storage, a tool must
// never read the plaintext file, or a stale or foreign key in it would
// silently select another tenant.
func TestDefaultCredentialResolverFollowsKeyStorage(t *testing.T) {
	const fileKey, fileTenant = "sk-file", "file.safedep.io"
	const osKey, osTenant = "sk-os", "os.safedep.io"

	osKeychainWithKey := func() keychain.Keychain {
		return newMemKeychain(map[string]string{
			DefaultProfile + "/" + fieldAPIKey:       osKey,
			DefaultProfile + "/" + fieldTenantDomain: osTenant,
		})
	}

	cases := []struct {
		name       string
		cloudFile  string // empty means no user cloud file
		osKeychain func() keychain.Keychain
		opts       []KeychainOption
		wantKey    string
		wantTenant string
		wantErr    error
	}{
		{
			name: "file storage with no OS keychain returns the key of the file",
			cloudFile: "version: 1\ntenant: acme.safedep.io\nuse_cases: [packages]\n" +
				"cloud:\n  key_storage: file\n  tenant: acme.safedep.io\n",
			wantKey:    fileKey,
			wantTenant: fileTenant,
		},
		{
			name:       "file storage reads the file even when an OS keychain is present",
			cloudFile:  "cloud:\n  key_storage: file\n",
			osKeychain: osKeychainWithKey,
			wantKey:    fileKey,
			wantTenant: fileTenant,
		},
		{
			name:       "keychain storage reads the OS keychain",
			cloudFile:  "cloud:\n  key_storage: keychain\n",
			osKeychain: osKeychainWithKey,
			wantKey:    osKey,
			wantTenant: osTenant,
		},
		{
			name:       "keychain storage never reads the file when the OS keychain has no key",
			cloudFile:  "cloud:\n  key_storage: keychain\n",
			osKeychain: func() keychain.Keychain { return newMemKeychain(nil) },
			wantErr:    ErrMissingCredentials,
		},
		{
			name:      "keychain storage never reads the file when there is no OS keychain",
			cloudFile: "cloud:\n  key_storage: keychain\n",
			wantErr:   ErrMissingCredentials,
		},
		{
			name:    "no user cloud file is keychain storage",
			wantErr: ErrMissingCredentials,
		},
		{
			name:       "a user cloud file with no key_storage is keychain storage",
			cloudFile:  "cloud:\n  tenant: acme.safedep.io\n",
			osKeychain: osKeychainWithKey,
			wantKey:    osKey,
			wantTenant: osTenant,
		},
		{
			name:       "an explicit fallback option still reads the file when there is no OS keychain",
			opts:       []KeychainOption{WithInsecureFileFallback()},
			wantKey:    fileKey,
			wantTenant: fileTenant,
		},
		{
			name:       "an unknown key_storage fails and reads neither store",
			cloudFile:  "cloud:\n  key_storage: plaintext\n",
			osKeychain: osKeychainWithKey,
			wantErr:    ErrInvalidUserCloudFile,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cloudFile := isolateUserDirs(t)
			clearCredentialEnv(t)
			saveToPlaintextFile(t, fileKey, fileTenant)
			if tc.cloudFile != "" {
				writeUserCloudFile(t, cloudFile, tc.cloudFile)
			}
			var osKeychain keychain.Keychain
			if tc.osKeychain != nil {
				osKeychain = tc.osKeychain()
			}
			fakeOSKeychain(t, osKeychain)

			r, err := NewDefaultCredentialResolver(CredentialTypeAPIKey, tc.opts...)
			require.NoError(t, err)
			defer func() { assert.NoError(t, r.Close()) }()

			creds, err := r.Resolve()
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.Nil(t, creds)
				return
			}
			require.NoError(t, err)
			apiKey, err := creds.GetAPIKey()
			require.NoError(t, err)
			tenant, err := creds.GetTenantDomain()
			require.NoError(t, err)
			assert.Equal(t, tc.wantKey, apiKey)
			assert.Equal(t, tc.wantTenant, tenant)
			assert.Equal(t, CredentialSourceKeychain, creds.Source())
		})
	}
}

// A broken user cloud file is a setup error. If it matched
// ErrMissingCredentials, vet would run anonymously with no warning and the
// CLI would say "not logged in". Credentials in the environment do not
// depend on the file, so they still win.
func TestDefaultCredentialResolverReportsAnInvalidUserCloudFile(t *testing.T) {
	cases := []struct {
		name      string
		cloudFile string
	}{
		{"an unknown key_storage", "cloud:\n  key_storage: plaintext\n"},
		{"a file that does not parse", "cloud: [\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cloudFile := isolateUserDirs(t)
			clearCredentialEnv(t)
			writeUserCloudFile(t, cloudFile, tc.cloudFile)
			fakeOSKeychain(t, newMemKeychain(nil))

			r, err := NewDefaultCredentialResolver(CredentialTypeAPIKey)
			require.NoError(t, err)
			defer func() { assert.NoError(t, r.Close()) }()

			creds, err := r.Resolve()
			require.ErrorIs(t, err, ErrInvalidUserCloudFile)
			assert.NotErrorIs(t, err, ErrMissingCredentials)
			assert.ErrorContains(t, err, cloudFile)
			assert.Nil(t, creds)

			t.Setenv(apiKeyEnvVar, "sk-env")
			t.Setenv(tenantEnvVar, "env.safedep.io")
			creds, err = r.Resolve()
			require.NoError(t, err)
			assert.Equal(t, CredentialSourceEnvironment, creds.Source())
		})
	}
}

// A tool that saves a key, such as a login, must write it where the
// resolvers of the other tools read it.
func TestKeychainCredentialStoreSavesToTheFileUnderFileStorage(t *testing.T) {
	cloudFile := isolateUserDirs(t)
	writeUserCloudFile(t, cloudFile, "cloud:\n  key_storage: file\n")
	osKeychain := newMemKeychain(nil)
	fakeOSKeychain(t, osKeychain)

	store, err := NewKeychainCredentialStore()
	require.NoError(t, err)
	require.NoError(t, store.SaveAPIKeyCredential("sk-saved", "acme.safedep.io"))
	require.NoError(t, store.Close())

	assert.Empty(t, osKeychain.secrets)

	kc, err := keychain.New(keychain.Config{AppName: DefaultAppName, InsecureFileOnly: true})
	require.NoError(t, err)
	defer func() { assert.NoError(t, kc.Close()) }()
	secret, err := kc.Get(context.Background(), DefaultProfile+"/"+fieldAPIKey)
	require.NoError(t, err)
	assert.Equal(t, "sk-saved", secret.Value)
}

// The CLI writes the user cloud file at this path, and every tool must read
// the same path.
func TestUserCloudFilePath(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg"))
	t.Setenv("APPDATA", filepath.Join(root, "appdata"))

	want := map[string]string{
		"linux":   filepath.Join(root, "xdg", "safedep", "cloud.yml"),
		"darwin":  filepath.Join(home, "Library", "Application Support", "safedep", "cloud.yml"),
		"windows": filepath.Join(root, "appdata", "safedep", "cloud.yml"),
	}[runtime.GOOS]
	if want == "" {
		t.Skipf("no user cloud file path is defined for %s", runtime.GOOS)
	}

	got, err := UserCloudFilePath()
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// Every tool takes the tenant and the place of the credential from this
// reader. A missing or partial file must not move the credential out of the
// OS keychain. A file that the reader cannot trust must fail, so that a tool
// does not guess where the credential is.
func TestReadUserCloudFile(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(t *testing.T, path string)
		want       KeyStorage
		wantTenant string
		wantErr    error
	}{
		{
			name:  "missing file is keychain",
			setup: func(*testing.T, string) {},
			want:  KeyStorageKeychain,
		},
		{
			name:  "empty file is keychain",
			setup: func(t *testing.T, path string) { writeUserCloudFile(t, path, "") },
			want:  KeyStorageKeychain,
		},
		{
			name:  "keychain",
			setup: func(t *testing.T, path string) { writeUserCloudFile(t, path, "cloud:\n  key_storage: keychain\n") },
			want:  KeyStorageKeychain,
		},
		{
			name: "the tenant and file",
			setup: func(t *testing.T, path string) {
				writeUserCloudFile(t, path, "version: 1\ncloud:\n  tenant: acme.safedep.io\n  key_storage: file\n")
			},
			want:       KeyStorageFile,
			wantTenant: "acme.safedep.io",
		},
		{
			name: "a tenant with no key_storage is keychain",
			setup: func(t *testing.T, path string) {
				writeUserCloudFile(t, path, "cloud:\n  tenant: acme.safedep.io\n")
			},
			want:       KeyStorageKeychain,
			wantTenant: "acme.safedep.io",
		},
		{
			name: "white space around the tenant is not part of it",
			setup: func(t *testing.T, path string) {
				writeUserCloudFile(t, path, "cloud:\n  tenant: ' acme.safedep.io\t'\n")
			},
			want:       KeyStorageKeychain,
			wantTenant: "acme.safedep.io",
		},
		{
			name:    "a tenant that is not a string",
			setup:   func(t *testing.T, path string) { writeUserCloudFile(t, path, "cloud:\n  tenant: [a, b]\n") },
			wantErr: ErrInvalidUserCloudFile,
		},
		{
			name: "file, with keys that this reader does not know",
			setup: func(t *testing.T, path string) {
				writeUserCloudFile(t, path, "version: 1\nfuture: {a: b}\ncloud:\n  key_storage: file\n  link: on\n")
			},
			want: KeyStorageFile,
		},
		{
			name:    "a value in another case is unknown",
			setup:   func(t *testing.T, path string) { writeUserCloudFile(t, path, "cloud:\n  key_storage: File\n") },
			wantErr: ErrInvalidUserCloudFile,
		},
		{
			name:    "a key_storage that is not a string",
			setup:   func(t *testing.T, path string) { writeUserCloudFile(t, path, "cloud:\n  key_storage: [file]\n") },
			wantErr: ErrInvalidUserCloudFile,
		},
		{
			name:    "a file that does not parse",
			setup:   func(t *testing.T, path string) { writeUserCloudFile(t, path, "cloud: [\n") },
			wantErr: ErrInvalidUserCloudFile,
		},
		{
			name: "a path that cannot be read",
			setup: func(t *testing.T, path string) {
				if runtime.GOOS == "windows" {
					t.Skip("Windows reports a file in the parent path as a missing path")
				}
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Dir(path)), 0o700))
				require.NoError(t, os.WriteFile(filepath.Dir(path), nil, 0o600))
			},
			wantErr: ErrInvalidUserCloudFile,
		},
		{
			name:    "a directory at the path",
			setup:   func(t *testing.T, path string) { require.NoError(t, os.MkdirAll(path, 0o700)) },
			wantErr: ErrInvalidUserCloudFile,
		},
		{
			name: "a file larger than the limit",
			setup: func(t *testing.T, path string) {
				writeUserCloudFile(t, path, "cloud:\n  key_storage: file\n#"+strings.Repeat("x", maxUserCloudFileSize))
			},
			wantErr: ErrInvalidUserCloudFile,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := isolateUserDirs(t)
			tc.setup(t, path)

			got, err := ReadUserCloudFile()
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.ErrorContains(t, err, path)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, UserCloudFile{Path: path, Tenant: tc.wantTenant, KeyStorage: tc.want}, got)
		})
	}
}

// A process with no user config directory, such as a service with no HOME,
// cannot have a user cloud file. It keeps the OS keychain, so it works as it
// does with no file.
func TestReadUserCloudFileWithNoUserConfigDirIsKeychain(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", "")

	got, err := ReadUserCloudFile()
	require.NoError(t, err)
	assert.Equal(t, UserCloudFile{KeyStorage: KeyStorageKeychain}, got)
}

// On a managed endpoint the daemon keeps the key in the API key file of the
// machine. A user cloud file there must not move the tools to the plaintext
// file, and a broken one must not stop them.
func TestReadKeyStorageIgnoresTheUserCloudFileOnAManagedEndpoint(t *testing.T) {
	cases := []struct {
		name       string
		managed    bool
		untrusted  bool // another account can change the managed source
		refused    bool // the stat of the managed source fails
		unresolved bool // the folder of the managed sources cannot be found
		userFile   string
		want       KeyStorage
		wantErr    error
	}{
		{name: "user mode follows the user cloud file", userFile: "cloud:\n  key_storage: file\n", want: KeyStorageFile},
		{name: "user mode fails on a broken user cloud file", userFile: "cloud:\n  key_storage: vault\n", wantErr: ErrInvalidUserCloudFile},
		{name: "a managed endpoint is keychain", managed: true, userFile: "cloud:\n  key_storage: file\n", want: KeyStorageKeychain},
		{name: "a managed endpoint does not read a broken user cloud file", managed: true, userFile: "cloud:\n  key_storage: vault\n", want: KeyStorageKeychain},
		{name: "a managed source that another account can change is keychain", managed: true, untrusted: true, userFile: "cloud:\n  key_storage: file\n", want: KeyStorageKeychain},
		{name: "a managed source that cannot be checked is keychain", refused: true, userFile: "cloud:\n  key_storage: file\n", want: KeyStorageKeychain},
		{name: "managed sources that cannot be found are keychain", unresolved: true, userFile: "cloud:\n  key_storage: file\n", want: KeyStorageKeychain},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeUserCloudFile(t, isolateUserDirs(t), tc.userFile)
			if tc.managed {
				shared := filepath.Join(t.TempDir(), "cloud.yml")
				require.NoError(t, os.WriteFile(shared, []byte("version: 1\n"), 0o600))
				useManagedSources(t, shared)
			}
			if tc.untrusted {
				managedProbe.RequireSystemControlled = func(path string) error {
					return fmt.Errorf("%w: %s lets its group write it", systemtrust.ErrNotSystemControlled, path)
				}
			}
			if tc.unresolved {
				useManagedSources(t)
				managedProbe.Sources = func() ([]string, error) { return nil, errors.New("no ProgramData folder") }
			}
			if tc.refused {
				useManagedSources(t, "cloud.yml")
				managedProbe.Lstat = func(path string) (fs.FileInfo, error) {
					return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
				}
			}

			got, err := ReadKeyStorage()
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// The stored endpoint id names the endpoint for every tool of the user. On a
// managed endpoint the daemon names it, and a file that a user can write must
// not move it. A stored id that is not valid fails visibly, and the error
// does not quote the file.
func TestReadUserEndpointID(t *testing.T) {
	cases := []struct {
		name     string
		userFile string
		managed  bool
		want     string
		wantErr  error
	}{
		{name: "no user cloud file names no endpoint"},
		{name: "a file with no endpoint id names no endpoint", userFile: "cloud:\n  tenant: acme.safedep.io\n"},
		{name: "the stored id names the endpoint", userFile: "cloud:\n  endpoint_id: box-1\n", want: "box-1"},
		{name: "a managed endpoint ignores the stored id", userFile: "cloud:\n  endpoint_id: box-1\n", managed: true},
		{name: "a stored id that is not valid is an error", userFile: "cloud:\n  endpoint_id: \"box 1\"\n", wantErr: endpointidentity.ErrInvalidEndpointID},
		{name: "a file that does not decode is an error", userFile: "cloud:\n  endpoint_id: [box 1]\n", wantErr: ErrInvalidUserCloudFile},
		{name: "a file that cannot be read is an error", userFile: "cloud:\n  endpoint_id: box-1\n" + strings.Repeat("#", maxUserCloudFileSize), wantErr: ErrInvalidUserCloudFile},
		// The key storage is the concern of the credential. A key storage
		// that is not valid must not also stop the check-in.
		{name: "a key storage that is not valid does not stop the id", userFile: "cloud:\n  key_storage: vault\n  endpoint_id: box-1\n", want: "box-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := isolateUserDirs(t)
			if tc.userFile != "" {
				writeUserCloudFile(t, path, tc.userFile)
			}
			if tc.managed {
				shared := filepath.Join(t.TempDir(), "cloud.yml")
				require.NoError(t, os.WriteFile(shared, []byte("version: 1\n"), 0o600))
				useManagedSources(t, shared)
			}

			got, err := ReadUserEndpointID()

			if tc.wantErr != nil {
				require.ErrorIs(t, err, ErrInvalidUserCloudFile)
				require.ErrorIs(t, err, tc.wantErr)
				assert.ErrorContains(t, err, path)
				assert.NotContains(t, err.Error(), "box 1")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// A person can paste an API key into the user cloud file by mistake. The
// tools print this error to logs and to a JSON status, so the error names
// the file and the place in it, and never quotes what the file holds.
func TestReadUserCloudFileErrorDoesNotQuoteTheFile(t *testing.T) {
	const secret = "sk_pasted_secret"
	cases := []struct {
		name    string
		content string
		wantEnd string // the end of the error text
	}{
		{
			name:    "an unknown key_storage",
			content: "cloud:\n  key_storage: " + secret + "\n",
			wantEnd: `cloud.key_storage is not "keychain" or "file"`,
		},
		{
			name:    "an alias with no anchor",
			content: "cloud:\n  key_storage: *" + secret + "\n",
			wantEnd: "is not valid YAML at line 2, column 17",
		},
		{
			// goccy gives no position for a merge key with an unknown alias.
			name:    "a merge key with an alias that has no anchor",
			content: "<<: *" + secret + "\ncloud:\n  key_storage: file\n",
			wantEnd: "cloud.yml is not valid YAML",
		},
		{
			name:    "a parse error after a line that holds the secret",
			content: "cloud:\n  tenant: " + secret + "\n  key_storage: [file\n",
			wantEnd: "is not valid YAML at line 3, column 16",
		},
		{
			name:    "a key_storage that is not a string",
			content: "cloud:\n  key_storage: [" + secret + "]\n",
			wantEnd: "is not valid YAML at line 2, column 16",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := isolateUserDirs(t)
			writeUserCloudFile(t, path, tc.content)

			_, err := ReadUserCloudFile()
			require.ErrorIs(t, err, ErrInvalidUserCloudFile)
			assert.NotContains(t, err.Error(), secret)
			assert.ErrorContains(t, err, path)
			assert.True(t, strings.HasSuffix(err.Error(), tc.wantEnd), "error %q does not end with %q", err, tc.wantEnd)
		})
	}
}

// fuzzMarker stands for a secret in the user cloud file. No fixed message
// of the reader and no temp path holds it.
const fuzzMarker = "Zq7SecretMarker"

// Each input holds the marker, in any place of any YAML text. The reader
// must give a result or an error, and the error must never quote the
// marker.
func FuzzReadUserCloudFileDoesNotQuoteTheFile(f *testing.F) {
	f.Add("cloud:\n  key_storage: ", "\n")
	f.Add("cloud:\n  key_storage: *", "\n")
	f.Add("cloud:\n  key_storage: &", " file\n")
	f.Add("<<: *", "\ncloud:\n  key_storage: file\n")
	f.Add("cloud:\n  tenant: ", "\n  key_storage: [file\n")
	f.Add("cloud: {key_storage: [", "]}\n")
	f.Add("", ": x\ncloud:\n  key_storage: file\n")
	f.Add("cloud:\n  key_storage: \"", "\n")
	f.Add("cloud:\n  tenant: !!", " x\n")
	path := isolateUserDirs(f)
	f.Fuzz(func(t *testing.T, before, after string) {
		writeUserCloudFile(t, path, before+fuzzMarker+after)

		_, err := ReadUserCloudFile()
		if err != nil {
			assert.ErrorIs(t, err, ErrInvalidUserCloudFile)
			assert.NotContains(t, err.Error(), fuzzMarker)
		}
	})
}
