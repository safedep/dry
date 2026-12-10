//go:build unix

package systemtrust

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The owner and mode rule for one entry. A managed file that a group or
// every user can write lets a standard user set the policy of the machine.
func TestValidateSystemControl(t *testing.T) {
	tests := []struct {
		name    string
		uid     uint32
		mode    os.FileMode
		wantErr string
	}{
		{name: "root file with mode 0644", uid: 0, mode: 0o644},
		{name: "root directory with mode 0755", uid: 0, mode: os.ModeDir | 0o755},
		{name: "root file with mode 0444", uid: 0, mode: 0o444},
		{name: "root directory with the setgid bit", uid: 0, mode: os.ModeDir | os.ModeSetgid | 0o755},
		{name: "root sticky directory every user may write", uid: 0, mode: os.ModeDir | os.ModeSticky | 0o777},
		{name: "root link", uid: 0, mode: os.ModeSymlink | 0o777},
		{name: "file of a user", uid: 1000, mode: 0o644, wantErr: "owned by uid 1000, not by root"},
		{name: "link of a user", uid: 1000, mode: os.ModeSymlink | 0o777, wantErr: "owned by uid 1000, not by root"},
		{name: "sticky directory of a user", uid: 501, mode: os.ModeDir | os.ModeSticky | 0o777, wantErr: "owned by uid 501, not by root"},
		{name: "root file the group may write", uid: 0, mode: 0o664, wantErr: "lets its group write it"},
		{name: "root directory the group may write", uid: 0, mode: os.ModeDir | 0o775, wantErr: "lets its group write it"},
		{name: "root file every user may write", uid: 0, mode: 0o646, wantErr: "lets every user write it"},
		{name: "root directory every user may write", uid: 0, mode: os.ModeDir | 0o757, wantErr: "lets every user write it"},
		{name: "root socket", uid: 0, mode: os.ModeSocket | 0o600, wantErr: "not a directory or a regular file"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSystemControl("/etc/safedep/cloud.yml", tc.uid, tc.mode, false)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, ErrNotSystemControlled)
			assert.ErrorContains(t, err, tc.wantErr)
			assert.ErrorContains(t, err, "/etc/safedep/cloud.yml")
		})
	}
}

type fakeEntry struct {
	mode     os.FileMode
	uid      uint32
	target   string
	readOnly bool
	err      error // the error of lstat
}

type fakeInfo struct {
	name  string
	entry fakeEntry
}

func (f fakeInfo) Name() string       { return f.name }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() os.FileMode  { return f.entry.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.entry.mode.IsDir() }
func (f fakeInfo) Sys() any           { return &syscall.Stat_t{Uid: f.entry.uid} }

// withFakeTree replaces the file system calls of the walk with a map from
// path to entry, so that a test can describe a tree that only root can
// create.
func withFakeTree(t *testing.T, tree map[string]fakeEntry) {
	t.Helper()
	origLstat, origReadlink, origReadOnly := lstat, readlink, readOnlyMount
	t.Cleanup(func() { lstat, readlink, readOnlyMount = origLstat, origReadlink, origReadOnly })
	readOnlyMount = func(path string) bool { return tree[path].readOnly }
	lstat = func(path string) (os.FileInfo, error) {
		entry, ok := tree[path]
		if !ok {
			return nil, &os.PathError{Op: "lstat", Path: path, Err: os.ErrNotExist}
		}
		if entry.err != nil {
			return nil, &os.PathError{Op: "lstat", Path: path, Err: entry.err}
		}
		return fakeInfo{name: filepath.Base(path), entry: entry}, nil
	}
	readlink = func(path string) (string, error) {
		entry, ok := tree[path]
		if !ok || entry.mode&os.ModeSymlink == 0 {
			return "", &os.PathError{Op: "readlink", Path: path, Err: os.ErrInvalid}
		}
		return entry.target, nil
	}
}

const (
	rootDir     = os.ModeDir | 0o755
	rootLink    = os.ModeSymlink | 0o777
	managedFile = "/etc/safedep/cloud.yml"
)

func rootTree() map[string]fakeEntry {
	return map[string]fakeEntry{
		"/":            {mode: rootDir},
		"/etc":         {mode: rootDir},
		"/etc/safedep": {mode: rootDir},
		managedFile:    {mode: 0o644},
	}
}

// The walk checks every component from / down to the file, and follows only
// a link that root owns. A check of the file alone trusts a file in a folder
// that another account can rename or replace.
func TestResolveSystemControlled(t *testing.T) {
	tests := []struct {
		name         string
		change       func(tree map[string]fakeEntry)
		wantResolved string
		wantErr      string
		wantKind     error // the error that the result wraps
	}{
		{name: "root tree", change: func(map[string]fakeEntry) {}, wantResolved: managedFile},
		{
			name:     "group writable directory at the top",
			change:   func(tree map[string]fakeEntry) { tree["/etc"] = fakeEntry{mode: os.ModeDir | 0o775} },
			wantErr:  "/etc lets its group write it",
			wantKind: ErrNotSystemControlled,
		},
		{
			name:     "directory of a user",
			change:   func(tree map[string]fakeEntry) { tree["/etc/safedep"] = fakeEntry{mode: rootDir, uid: 1000} },
			wantErr:  "/etc/safedep is owned by uid 1000, not by root",
			wantKind: ErrNotSystemControlled,
		},
		{
			name:     "file every user may write",
			change:   func(tree map[string]fakeEntry) { tree[managedFile] = fakeEntry{mode: 0o666} },
			wantErr:  managedFile + " lets its group write it",
			wantKind: ErrNotSystemControlled,
		},
		{
			name:     "missing directory",
			change:   func(tree map[string]fakeEntry) { delete(tree, "/etc/safedep") },
			wantErr:  "failed to inspect /etc/safedep",
			wantKind: fs.ErrNotExist,
		},
		{
			name:     "directory that the account cannot inspect",
			change:   func(tree map[string]fakeEntry) { tree["/etc/safedep"] = fakeEntry{err: syscall.EACCES} },
			wantErr:  "failed to inspect /etc/safedep",
			wantKind: fs.ErrPermission,
		},
		{
			name: "sticky directory every user may write",
			change: func(tree map[string]fakeEntry) {
				tree["/etc/safedep"] = fakeEntry{mode: os.ModeDir | os.ModeSticky | 0o777}
			},
			wantResolved: managedFile,
		},
		{
			name: "directory every user may write on a mount that is not read-only",
			change: func(tree map[string]fakeEntry) {
				tree["/etc/safedep"] = fakeEntry{mode: os.ModeDir | 0o777}
			},
			wantErr:  "/etc/safedep lets its group write it",
			wantKind: ErrNotSystemControlled,
		},
		{
			name: "file every user may write on a read-only mount",
			change: func(tree map[string]fakeEntry) {
				tree[managedFile] = fakeEntry{mode: 0o666, readOnly: true}
			},
			wantErr:  managedFile + " lets its group write it",
			wantKind: ErrNotSystemControlled,
		},
		{
			name: "user file on a read-only mount",
			change: func(tree map[string]fakeEntry) {
				tree[managedFile] = fakeEntry{mode: 0o666, uid: 1000, readOnly: true}
			},
			wantErr:  managedFile + " is owned by uid 1000, not by root",
			wantKind: ErrNotSystemControlled,
		},
		{
			name: "directory in the chain is a link of a user",
			change: func(tree map[string]fakeEntry) {
				tree["/etc/safedep"] = fakeEntry{mode: rootLink, uid: 1000, target: "/opt/safedep"}
				tree["/opt"] = fakeEntry{mode: rootDir}
				tree["/opt/safedep"] = fakeEntry{mode: rootDir}
				tree["/opt/safedep/cloud.yml"] = fakeEntry{mode: 0o644}
			},
			wantErr:  "/etc/safedep is owned by uid 1000, not by root",
			wantKind: ErrNotSystemControlled,
		},
		{
			name: "file is a link of a user",
			change: func(tree map[string]fakeEntry) {
				tree[managedFile] = fakeEntry{mode: rootLink, uid: 1000, target: "/etc/safedep/real.yml"}
				tree["/etc/safedep/real.yml"] = fakeEntry{mode: 0o644}
			},
			wantErr:  managedFile + " is owned by uid 1000, not by root",
			wantKind: ErrNotSystemControlled,
		},
		{
			name: "root link at the top, relative, as /etc on macOS",
			change: func(tree map[string]fakeEntry) {
				tree["/etc"] = fakeEntry{mode: rootLink, target: "private/etc"}
				tree["/private"] = fakeEntry{mode: rootDir}
				tree["/private/etc"] = fakeEntry{mode: rootDir}
				tree["/private/etc/safedep"] = fakeEntry{mode: rootDir}
				tree["/private/etc/safedep/cloud.yml"] = fakeEntry{mode: 0o644}
			},
			wantResolved: "/private/etc/safedep/cloud.yml",
		},
		{
			name: "root link to the Nix store, as NixOS environment.etc",
			change: func(tree map[string]fakeEntry) {
				tree["/etc/safedep"] = fakeEntry{mode: rootLink, target: "/etc/static/safedep"}
				tree["/etc/static"] = fakeEntry{mode: rootLink, target: "/nix/store/abc-etc/etc"}
				tree["/nix"] = fakeEntry{mode: rootDir}
				tree["/nix/store"] = fakeEntry{mode: os.ModeDir | os.ModeSticky | 0o775}
				tree["/nix/store/abc-etc"] = fakeEntry{mode: os.ModeDir | 0o555}
				tree["/nix/store/abc-etc/etc"] = fakeEntry{mode: os.ModeDir | 0o555}
				tree["/nix/store/abc-etc/etc/safedep"] = fakeEntry{mode: rootLink, target: "/nix/store/def-safedep"}
				tree["/nix/store/def-safedep"] = fakeEntry{mode: os.ModeDir | 0o555}
				tree["/nix/store/def-safedep/cloud.yml"] = fakeEntry{mode: 0o444}
			},
			wantResolved: "/nix/store/def-safedep/cloud.yml",
		},
		{
			name: "root links of a Kubernetes ConfigMap volume on a read-only mount",
			change: func(tree map[string]fakeEntry) {
				tree["/etc/safedep"] = fakeEntry{mode: os.ModeDir | 0o777, readOnly: true}
				tree[managedFile] = fakeEntry{mode: rootLink, target: "..data/cloud.yml"}
				tree["/etc/safedep/..data"] = fakeEntry{mode: rootLink, target: "..2026_10_30_01_02_03.123"}
				tree["/etc/safedep/..2026_10_30_01_02_03.123"] = fakeEntry{mode: rootDir, readOnly: true}
				tree["/etc/safedep/..2026_10_30_01_02_03.123/cloud.yml"] = fakeEntry{mode: 0o644, readOnly: true}
			},
			wantResolved: "/etc/safedep/..2026_10_30_01_02_03.123/cloud.yml",
		},
		{
			name: "parent of a relative target is the parent of the resolved link",
			change: func(tree map[string]fakeEntry) {
				tree["/etc/safedep"] = fakeEntry{mode: rootLink, target: "/opt/safedep/conf"}
				tree["/opt"] = fakeEntry{mode: rootDir}
				tree["/opt/safedep"] = fakeEntry{mode: rootDir}
				tree["/opt/safedep/conf"] = fakeEntry{mode: rootDir}
				tree["/opt/safedep/conf/cloud.yml"] = fakeEntry{mode: rootLink, target: "../real/cloud.yml"}
				tree["/opt/safedep/real"] = fakeEntry{mode: rootDir}
				tree["/opt/safedep/real/cloud.yml"] = fakeEntry{mode: 0o644}
			},
			wantResolved: "/opt/safedep/real/cloud.yml",
		},
		{
			name: "root link to a target a user may write",
			change: func(tree map[string]fakeEntry) {
				tree["/etc/safedep"] = fakeEntry{mode: rootLink, target: "/opt/safedep"}
				tree["/opt"] = fakeEntry{mode: rootDir}
				tree["/opt/safedep"] = fakeEntry{mode: os.ModeDir | 0o777}
			},
			wantErr:  "/opt/safedep lets its group write it",
			wantKind: ErrNotSystemControlled,
		},
		{
			name: "root link to a target of a user",
			change: func(tree map[string]fakeEntry) {
				tree[managedFile] = fakeEntry{mode: rootLink, target: "/home/alice/cloud.yml"}
				tree["/home"] = fakeEntry{mode: rootDir}
				tree["/home/alice"] = fakeEntry{mode: rootDir, uid: 1000}
				tree["/home/alice/cloud.yml"] = fakeEntry{mode: 0o644, uid: 1000}
			},
			wantErr:  "/home/alice is owned by uid 1000, not by root",
			wantKind: ErrNotSystemControlled,
		},
		{
			name: "link loop",
			change: func(tree map[string]fakeEntry) {
				tree["/etc/safedep"] = fakeEntry{mode: rootLink, target: "/etc/safedep"}
			},
			wantErr:  "too many links",
			wantKind: ErrNotSystemControlled,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tree := rootTree()
			tc.change(tree)
			withFakeTree(t, tree)

			resolved, err := resolveSystemControlled(managedFile)
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				assert.ErrorIs(t, err, tc.wantKind)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantResolved, resolved)
		})
	}
}

func TestRequireManagedFileRefusesARelativePath(t *testing.T) {
	assert.ErrorContains(t, RequireManagedFile("etc/safedep/cloud.yml"), "not an absolute path")
}

func TestRequireSystemControlledAcceptsRootPaths(t *testing.T) {
	for _, path := range []string{"/", "/usr"} {
		assert.NoError(t, requireSystemControlled(path), path)
	}
}

// trustCurrentUser makes the check accept the account that runs the test as
// a system account. A test cannot create a path that root owns unless it
// runs as root.
func trustCurrentUser(t *testing.T) {
	t.Helper()
	uid := uint32(os.Getuid())
	orig := isSystemOwner
	t.Cleanup(func() { isSystemOwner = orig })
	isSystemOwner = func(u uint32) bool { return u == 0 || u == uid }
}

// giveToAnotherAccount makes path belong to an account that the check does
// not trust. Root changes the owner. Another user stops trusting itself.
func giveToAnotherAccount(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		require.NoError(t, os.Lchown(path, 65534, 65534))
		return
	}
	orig := isSystemOwner
	t.Cleanup(func() { isSystemOwner = orig })
	isSystemOwner = func(u uint32) bool { return u == 0 }
}

// managedTree writes a managed file at <temp>/safedep/cloud.yml with the
// modes that an install sets, and trusts the account that runs the test.
func managedTree(t *testing.T) (dir, path string) {
	t.Helper()
	trustCurrentUser(t)
	dir = filepath.Join(t.TempDir(), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	path = filepath.Join(dir, "cloud.yml")
	require.NoError(t, os.WriteFile(path, []byte("version: 1\n"), 0o644))
	require.NoError(t, os.Chmod(dir, 0o755))
	require.NoError(t, os.Chmod(path, 0o644))
	return dir, path
}

// A tool obeys a managed file only when the system account owns the file and
// every folder above it, and no other account can write them or create the
// file in its folder. A link is followed only when the system account owns
// it.
func TestRequireManagedFileOnARealTree(t *testing.T) {
	tests := []struct {
		name    string
		change  func(t *testing.T, dir, path string)
		wantErr string
	}{
		{name: "the install modes", change: func(*testing.T, string, string) {}},
		{
			name:    "the group may write the folder above the folder of the file",
			change:  func(t *testing.T, dir, _ string) { require.NoError(t, os.Chmod(filepath.Dir(dir), 0o775)) },
			wantErr: "lets its group write it",
		},
		{
			name: "every user may create files in the sticky folder above the folder of the file",
			change: func(t *testing.T, dir, _ string) {
				require.NoError(t, os.Chmod(filepath.Dir(dir), 0o777|os.ModeSticky))
			},
		},
		{
			name:    "every user may write the folder of the file",
			change:  func(t *testing.T, dir, _ string) { require.NoError(t, os.Chmod(dir, 0o757)) },
			wantErr: "safedep lets every user write it",
		},
		{
			name:    "every user may create files in the sticky folder of the file",
			change:  func(t *testing.T, dir, _ string) { require.NoError(t, os.Chmod(dir, 0o777|os.ModeSticky)) },
			wantErr: "safedep lets other accounts create files in it",
		},
		{
			name:    "the group may write the file",
			change:  func(t *testing.T, _, path string) { require.NoError(t, os.Chmod(path, 0o664)) },
			wantErr: "cloud.yml lets its group write it",
		},
		{
			name:    "another account owns the file",
			change:  func(t *testing.T, _, path string) { giveToAnotherAccount(t, path) },
			wantErr: "not by root",
		},
		{
			name: "a link of the system account to a controlled file",
			change: func(t *testing.T, dir, path string) {
				require.NoError(t, os.Rename(path, filepath.Join(dir, "real.yml")))
				require.NoError(t, os.Symlink("real.yml", path))
			},
		},
		{
			name: "a link of the system account to a file the group may write",
			change: func(t *testing.T, dir, path string) {
				real := filepath.Join(dir, "real.yml")
				require.NoError(t, os.Rename(path, real))
				require.NoError(t, os.Chmod(real, 0o664))
				require.NoError(t, os.Symlink("real.yml", path))
			},
			wantErr: "real.yml lets its group write it",
		},
		{
			name: "a link of the system account to a file in a sticky folder every user may write",
			change: func(t *testing.T, dir, path string) {
				drop := filepath.Join(filepath.Dir(dir), "drop")
				require.NoError(t, os.Mkdir(drop, 0o755))
				require.NoError(t, os.Chmod(drop, 0o777|os.ModeSticky))
				require.NoError(t, os.Rename(path, filepath.Join(drop, "x.yml")))
				require.NoError(t, os.Symlink("../drop/x.yml", path))
			},
			wantErr: "drop lets other accounts create files in it",
		},
		{
			name: "a directory at the managed path",
			change: func(t *testing.T, _, path string) {
				require.NoError(t, os.Remove(path))
				require.NoError(t, os.Mkdir(path, 0o755))
			},
			wantErr: "is not a regular file",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir, path := managedTree(t)
			tc.change(t, dir, path)

			err := RequireManagedFile(path)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, ErrNotSystemControlled)
			assert.ErrorContains(t, err, tc.wantErr)
			assert.Contains(t, Remedy(path, err), "sudo chown root")
		})
	}
}

// A managed file that the account cannot inspect is a different fault from a
// file that another account controls. The fix is read access, not a new
// owner.
func TestRequireManagedFileThatCannotBeInspectedIsAPermissionError(t *testing.T) {
	tree := rootTree()
	tree[managedFile] = fakeEntry{err: syscall.EACCES}
	withFakeTree(t, tree)

	err := RequireManagedFile(managedFile)
	require.ErrorIs(t, err, fs.ErrPermission)
	assert.NotErrorIs(t, err, ErrNotSystemControlled)
	assert.ErrorContains(t, err, managedFile)

	remedy := Remedy(managedFile, err)
	assert.Contains(t, remedy, "chmod go+r")
	assert.NotContains(t, remedy, "chown")
}

// Only root can give a file to another account, so this test checks the real
// owner rule without the trust of the current user.
func TestRequireManagedFileRejectsEntriesOfAnotherAccount(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can give a file to another account")
	}
	dir := filepath.Join(t.TempDir(), "safedep")
	require.NoError(t, os.Mkdir(dir, 0o755))
	file := filepath.Join(dir, "cloud.yml")
	require.NoError(t, os.WriteFile(file, []byte("version: 1\n"), 0o644))
	require.NoError(t, RequireManagedFile(file))

	link := filepath.Join(dir, "link.yml")
	require.NoError(t, os.Symlink(file, link))
	require.NoError(t, RequireManagedFile(link), "a root link is followed")

	require.NoError(t, os.Lchown(link, 65534, 65534))
	assert.ErrorContains(t, RequireManagedFile(link), "link.yml is owned by uid 65534, not by root")

	require.NoError(t, os.Chown(dir, 65534, 65534))
	assert.ErrorContains(t, RequireManagedFile(file), "safedep is owned by uid 65534, not by root")
}

// A user who is not root owns each file that the test creates, so the real
// owner rule refuses it.
func TestRequireManagedFileRejectsAFileOfTheCurrentUser(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root owns each file that it creates, so the test needs a user who is not root")
	}
	file := filepath.Join(t.TempDir(), "cloud.yml")
	require.NoError(t, os.WriteFile(file, []byte("version: 1\n"), 0o644))

	err := RequireManagedFile(file)
	assert.ErrorIs(t, err, ErrNotSystemControlled)
	assert.ErrorContains(t, err, "not by root")
}
