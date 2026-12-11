package cloud

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/safedep/dry/cloud/endpointidentity"
)

// The user cloud file gives every tool the tenant and the place of the
// credential. A wrong key storage hides the credential from the tools. The
// write keeps the keys that setup records there and the version of the
// file. It never replaces a file that the tools refuse or would misread.
func TestWriteUserCloudFile(t *testing.T) {
	tests := []struct {
		name     string
		existing string // empty means no user cloud file
		storage  KeyStorage

		wantContent string
		wantInvalid bool
		wantErrText string
		// marker is text of the file that the error must not show. A
		// person can paste an API key into the file, and the error goes to
		// stderr and to logs.
		marker string
	}{
		{
			name:    "a new file names the tenant and the keychain",
			storage: KeyStorageKeychain,
			wantContent: "# The SafeDep CLI writes this file. Do not edit it.\n\n" +
				"version: 1\ncloud:\n  tenant: acme.safedep.io\n  key_storage: keychain\n",
		},
		{
			name:    "a sign-in that saved the key in the plaintext file writes file",
			storage: KeyStorageFile,
			wantContent: "# The SafeDep CLI writes this file. Do not edit it.\n\n" +
				"version: 1\ncloud:\n  tenant: acme.safedep.io\n  key_storage: file\n",
		},
		{
			name:     "a file gets the new tenant and keeps its other keys and its version",
			existing: "version: 2\nuse_cases:\n  packages: {enabled: true}\ncloud:\n  tenant: old.safedep.io # set by setup\n  enabled: true\n",
			storage:  KeyStorageKeychain,
			wantContent: "version: 2\nuse_cases:\n  packages: {enabled: true}\n" +
				"cloud:\n  tenant: acme.safedep.io # set by setup\n  enabled: true\n  key_storage: keychain\n",
		},
		{
			// The decoder drops the comments of a file with no node, so the
			// edit must keep them itself.
			name:     "a file of comments keeps them below the header",
			existing: "# my notes\n#   about this machine\n",
			storage:  KeyStorageKeychain,
			wantContent: "# The SafeDep CLI writes this file. Do not edit it.\n\n# my notes\n#   about this machine\n\n" +
				"version: 1\ncloud:\n  tenant: acme.safedep.io\n  key_storage: keychain\n",
		},
		{
			// The reader reads a null document as empty.
			name:        "a file that holds only a document marker",
			existing:    "---\n",
			storage:     KeyStorageKeychain,
			wantContent: "version: 1\ncloud:\n  tenant: acme.safedep.io\n  key_storage: keychain\n",
		},
		{
			name:        "a cloud key with no value",
			existing:    "version: 1\ncloud:\n",
			storage:     KeyStorageFile,
			wantContent: "version: 1\ncloud:\n  tenant: acme.safedep.io\n  key_storage: file\n",
		},
		{
			name:        "a null cloud key keeps its comment",
			existing:    "cloud: ~ # set by setup\nother: 1\n",
			storage:     KeyStorageKeychain,
			wantContent: "cloud: # set by setup\n  tenant: acme.safedep.io\n  key_storage: keychain\nother: 1\nversion: 1\n",
		},
		{
			name:        "an invalid file stays and names itself",
			existing:    "cloud:\n  key_storage: vault\n",
			storage:     KeyStorageKeychain,
			wantInvalid: true,
			wantErrText: `cloud.key_storage is not "keychain" or "file"`,
		},
		{
			name:        "a file with a cloud key that is not a mapping stays",
			existing:    "cloud: linked\n",
			storage:     KeyStorageKeychain,
			wantInvalid: true,
		},
		{
			// The new value replaces the anchored node, and the alias then
			// names no anchor. No decoder reads such a file.
			name:        "a file with an alias of the tenant stays",
			existing:    "cloud: {tenant: &t old.safedep.io, key_storage: file}\nother: *t\n",
			storage:     KeyStorageFile,
			wantInvalid: true,
		},
		{
			// A second anchor of the same name would take the alias of the
			// replaced node. The edit would change copy to keep, and the
			// tools would still read the new tenant.
			name:        "a file with a second anchor of the name of the tenant anchor stays",
			existing:    "other: &t keep\ncloud:\n  tenant: &t old.safedep.io\ncopy: *t\n",
			storage:     KeyStorageFile,
			wantInvalid: true,
			wantErrText: "cannot replace the value of tenant, because it has a YAML anchor",
		},
		{
			// The decoder of the tools drops every field of the file when a
			// key such as 00 is in it, so the tools would read keychain.
			name:        "a file that the decoder of the tools misreads stays",
			existing:    "00: x\ncloud:\n  tenant: old.safedep.io\n",
			storage:     KeyStorageFile,
			wantInvalid: true,
			wantErrText: "do not read the new tenant and key storage",
		},
		{
			// A rewrite keeps only the first document.
			name:        "a file with a second YAML document stays",
			existing:    "cloud:\n  tenant: old.safedep.io\n---\nnotes: keep\n",
			storage:     KeyStorageKeychain,
			wantInvalid: true,
			wantErrText: "more than one YAML document",
		},
		{
			// The reader refuses a file above the read limit.
			name:        "a write that would pass the read limit stays",
			existing:    "# " + strings.Repeat("x", maxUserCloudFileSize-40) + "\ncloud:\n  tenant: a\n",
			storage:     KeyStorageKeychain,
			wantInvalid: true,
			wantErrText: "is larger than",
		},
		{
			// The edit would drop the anchor and break the alias. The
			// message of a YAML parser quotes the lines around an alias, so
			// the refusal must give fixed text only.
			name:        "a file whose alias the edit breaks stays and the error quotes no line of it",
			existing:    "cloud:\n  tenant: &t old.safedep.io\napi_key: sk-pasted-key-1234\nnote: *t\n",
			storage:     KeyStorageFile,
			wantInvalid: true,
			wantErrText: "because it has a YAML anchor",
			marker:      "sk-pasted-key-1234",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := isolateUserDirs(t)
			if tc.existing != "" {
				writeUserCloudFile(t, path, tc.existing)
			}

			err := WriteUserCloudFile("acme.safedep.io", tc.storage)

			if tc.wantInvalid {
				require.ErrorIs(t, err, ErrInvalidUserCloudFile)
				assert.ErrorContains(t, err, path)
				if tc.wantErrText != "" {
					assert.ErrorContains(t, err, tc.wantErrText)
				}
				if tc.marker != "" {
					assert.NotContains(t, err.Error(), tc.marker)
				}
				data, rerr := os.ReadFile(path)
				require.NoError(t, rerr)
				assert.Equal(t, tc.existing, string(data), "the refusal changed the file")
				return
			}

			require.NoError(t, err)
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, tc.wantContent, string(data))
			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
			}

			got, err := ReadUserCloudFile()
			require.NoError(t, err, "the tools read the file")
			assert.Equal(t, UserCloudFile{Path: path, Tenant: "acme.safedep.io", KeyStorage: tc.storage}, got)
		})
	}
}

// A wrong argument would write a file that the tools refuse or read as
// another tenant, so the writer refuses it and writes nothing.
func TestWriteUserCloudFileRefusesABadArgument(t *testing.T) {
	tests := []struct {
		name    string
		tenant  string
		storage KeyStorage
		wantErr string
	}{
		{name: "no tenant", tenant: " ", storage: KeyStorageKeychain, wantErr: "no tenant"},
		{name: "white space around the tenant", tenant: "acme.safedep.io ", storage: KeyStorageKeychain, wantErr: "white space"},
		{name: "an unknown key storage", tenant: "acme.safedep.io", storage: "vault", wantErr: `unknown key storage "vault"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := isolateUserDirs(t)

			err := WriteUserCloudFile(tc.tenant, tc.storage)

			require.ErrorContains(t, err, tc.wantErr)
			_, statErr := os.Stat(path)
			assert.ErrorIs(t, statErr, os.ErrNotExist, "the refusal wrote a file")
		})
	}
}

// Setup stores the endpoint id of a host that nothing else names, such as a
// container with no machine id. The write must keep the tenant and the key
// storage that the tools read, and a later sign-in must keep the id, or the
// tools check in as another endpoint.
func TestWriteUserCloudEndpointID(t *testing.T) {
	t.Run("a new file names only the endpoint", func(t *testing.T) {
		path := isolateUserDirs(t)

		require.NoError(t, WriteUserCloudEndpointID("box-1"))

		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "# The SafeDep CLI writes this file. Do not edit it.\n\n"+
			"version: 1\ncloud:\n  endpoint_id: box-1\n", string(data))
	})

	t.Run("the id and the sign-in keep each other", func(t *testing.T) {
		path := isolateUserDirs(t)
		writeUserCloudFile(t, path, "version: 2\ncloud:\n  tenant: acme.safedep.io # set by setup\n  key_storage: file\n")

		require.NoError(t, WriteUserCloudEndpointID("box-1"))
		got, err := ReadUserCloudFile()
		require.NoError(t, err)
		assert.Equal(t, UserCloudFile{Path: path, Tenant: "acme.safedep.io", KeyStorage: KeyStorageFile, EndpointID: "box-1"}, got)

		require.NoError(t, WriteUserCloudFile("other.safedep.io", KeyStorageKeychain))
		got, err = ReadUserCloudFile()
		require.NoError(t, err)
		assert.Equal(t, UserCloudFile{Path: path, Tenant: "other.safedep.io", KeyStorage: KeyStorageKeychain, EndpointID: "box-1"}, got)

		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Contains(t, string(data), "# set by setup")
	})

	t.Run("an invalid id writes nothing", func(t *testing.T) {
		path := isolateUserDirs(t)

		err := WriteUserCloudEndpointID("box 1")

		require.ErrorIs(t, err, endpointidentity.ErrInvalidEndpointID)
		_, statErr := os.Stat(path)
		assert.ErrorIs(t, statErr, os.ErrNotExist, "the refusal wrote a file")
	})
}

// A process with no user config directory has no place for the file. The
// error names the cause, so that the person can fix the environment.
func TestWriteUserCloudFileWithNoUserConfigDirNamesTheCause(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPDATA", "")
	_, cause := os.UserConfigDir()
	require.Error(t, cause)

	err := WriteUserCloudFile("acme.safedep.io", KeyStorageKeychain)

	assert.ErrorContains(t, err, cause.Error())
}

// The write reads the file as the reader does. A path that is not a regular
// file is not a user cloud file, and the write must not replace it.
func TestWriteUserCloudFileRefusesADirectoryAtThePath(t *testing.T) {
	path := isolateUserDirs(t)
	require.NoError(t, os.MkdirAll(path, 0o700))

	err := WriteUserCloudFile("acme.safedep.io", KeyStorageKeychain)

	require.ErrorIs(t, err, ErrInvalidUserCloudFile)
	assert.ErrorContains(t, err, "is not a regular file")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

// A link at the path of the user cloud file can point to a file that the
// user cannot write, such as a file of root. A write that runs with more
// rights, such as under sudo with the HOME of the user, must not change
// that file. The rename replaces the link and leaves the target as it was.
func TestWriteUserCloudFileReplacesASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink on Windows needs a privilege")
	}
	path := isolateUserDirs(t)
	const targetContent = "version: 2\nservice: {enabled: true}\n"
	target := filepath.Join(t.TempDir(), "daemon.yml")
	require.NoError(t, os.WriteFile(target, []byte(targetContent), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.Symlink(target, path))

	require.NoError(t, WriteUserCloudFile("acme.safedep.io", KeyStorageFile))

	info, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular(), "the link is still at the path")
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	data, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, targetContent, string(data), "the write changed the target of the link")
	targetInfo, err := os.Stat(target)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), targetInfo.Mode().Perm())

	got, err := ReadUserCloudFile()
	require.NoError(t, err)
	assert.Equal(t, UserCloudFile{Path: path, Tenant: "acme.safedep.io", KeyStorage: KeyStorageFile}, got)
}

// The write edits a file that a person can change. For any content it
// either refuses and keeps the file, or writes a file from which the reader
// of the tools gets the new tenant and key storage. Each input holds
// fuzzMarker in any place, and a refusal must never quote it. A check for
// any word of the file would also match the fixed text of an error, such
// as cloud.key_storage.
func FuzzWriteUserCloudFile(f *testing.F) {
	f.Add("version: 2\ncloud:\n  tenant: old.safedep.io\n  key_storage: file\n# ", "\n")
	f.Add("use_cases:\n  ", ": {enabled: true}\n")
	f.Add("cloud: ", "\n")
	f.Add("- ", "\n- b\n")
	f.Add("# ", "\n")
	f.Add("", "")
	f.Add("cloud: {tenant: &t old.safedep.io, key_storage: file}\n", ": *t\n")
	f.Add("00: ", "\ncloud:\n  tenant: old.safedep.io\n")
	f.Add("cloud:\n  tenant: old.safedep.io\n---\nnotes: ", "\n")
	f.Add("cloud:\n  tenant: &t old.safedep.io\napi_key: ", "\nnote: *t\n")
	f.Add("other: &t keep\ncloud:\n  tenant: &t old.safedep.io\n", ": *t\n")
	f.Add("---\n# ", "\n")
	f.Add("cloud: ~ # ", "\n")
	f.Add("\xef\xbb\xbf# a\r\n# ", "\r\n")
	f.Add("cloud:\n  key_storage: vault\n# cloud.key_storage ", "\n")
	path := isolateUserDirs(f)
	f.Fuzz(func(t *testing.T, before, after string) {
		existing := before + fuzzMarker + after
		writeUserCloudFile(t, path, existing)

		err := WriteUserCloudFile("acme.safedep.io", KeyStorageFile)

		if err != nil {
			require.ErrorIs(t, err, ErrInvalidUserCloudFile)
			assert.NotContains(t, err.Error(), fuzzMarker, "the error quotes the file")
			data, rerr := os.ReadFile(path)
			require.NoError(t, rerr)
			assert.Equal(t, existing, string(data), "the refusal changed the file")
			return
		}
		got, err := ReadUserCloudFile()
		require.NoError(t, err)
		assert.Equal(t, "acme.safedep.io", got.Tenant)
		assert.Equal(t, KeyStorageFile, got.KeyStorage)
	})
}

// The YAML library of the edit can name an anchor or a tag of the file in
// its message, and a person can paste an API key into the file. The writer
// checks the file with the reader first and refuses most such files, but
// the edit must not rely on that order. Its error gives a line or a fixed
// text only.
func TestEditUserCloudFileErrorQuotesNoContent(t *testing.T) {
	tests := []struct {
		name     string
		existing string
		marker   string
		wantText string
	}{
		{
			name:     "an unknown anchor",
			existing: "cloud:\n  tenant: *sk-pasted-key-1234\n",
			marker:   "sk-pasted-key-1234",
			wantText: "the edit cannot parse the file",
		},
		{
			name:     "an unknown anchor in a second document",
			existing: "cloud:\n  tenant: old.safedep.io\n---\nnote: *sk-pasted-key-1234\n",
			marker:   "sk-pasted-key-1234",
			wantText: "the edit cannot parse the file",
		},
		{
			name:     "a syntax error",
			existing: "cloud:\n  tenant: old.safedep.io\nsk-pasted-key-1234\n",
			marker:   "sk-pasted-key-1234",
			wantText: "line 3",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := editUserCloudFile([]byte(tc.existing), cloudValue{"tenant", "acme.safedep.io"}, cloudValue{"key_storage", string(KeyStorageKeychain)})

			require.Error(t, err)
			assert.NotContains(t, err.Error(), tc.marker)
			assert.ErrorContains(t, err, tc.wantText)
		})
	}
}
