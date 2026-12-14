//go:build unix

package systemtrust

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// maxLinkDepth limits the links that one walk follows, so a link loop fails
// and does not recurse.
const maxLinkDepth = 8

// The file system calls and the owner rule are variables, so that a test can
// describe a path chain that it cannot create without root, and can trust
// the account that runs the test.
var (
	lstat         = os.Lstat
	readlink      = os.Readlink
	readOnlyMount = isReadOnlyMount
	isSystemOwner = func(uid uint32) bool { return uid == 0 }
)

// requireExclusiveSystemDir refuses a folder in which an account other than
// the system account can create an entry. requireSystemControlled accepts a
// sticky folder that others can write, such as /tmp in a path. A folder that
// holds a managed file must refuse that too, or another account can create
// the file before the system account does.
func requireExclusiveSystemDir(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("failed to inspect %s: %w", path, err)
	}
	if !info.IsDir() {
		return notControlled("%s is not a directory", path)
	}
	// A folder on a read-only mount passes with write bits. See
	// validateSystemControl for the limit of that exception.
	if info.Mode().Perm()&0o022 != 0 && !readOnlyMount(path) {
		return notControlled("%s lets other accounts create files in it", path)
	}
	return nil
}

// requireNoReplace checks the folder above the folder of a managed file. The
// walk of requireSystemControlled for the folder of the file already checks
// it, with each folder from /. The walk accepts a sticky folder, in which
// another account can create an entry but cannot rename or remove the entry
// of root.
func requireNoReplace(string) error { return nil }

// requireSystemControlled walks every component from / down to path. A check
// of the last component alone trusts a file in a folder that another account
// can rename or replace.
func requireSystemControlled(path string) error {
	_, err := resolveSystemControlled(path)
	return err
}

// resolveSystemControlled checks path as requireSystemControlled does and
// returns the path with every link resolved.
func resolveSystemControlled(path string) (string, error) {
	return walkSystemControlled(path, 0)
}

// walkSystemControlled checks each component of path and returns the path
// with every link resolved. It walks the components without lexical
// cleaning, because ".." after a link names the parent of the link target,
// as the kernel resolves it. resolved holds no link, so its parent is exact.
func walkSystemControlled(path string, depth int) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s is not an absolute path", path)
	}
	resolved := "/"
	if _, err := inspectEntry(resolved); err != nil {
		return "", err
	}
	for _, name := range strings.Split(path, "/") {
		switch name {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, name)
		mode, err := inspectEntry(next)
		if err != nil {
			return "", err
		}
		if mode&os.ModeSymlink != 0 {
			if next, err = followLink(next, resolved, depth); err != nil {
				return "", err
			}
		}
		resolved = next
	}
	return resolved, nil
}

// followLink resolves a link that inspectEntry accepted, so root owns it. Its
// target must pass the same walk from /.
func followLink(link, parent string, depth int) (string, error) {
	if depth >= maxLinkDepth {
		return "", notControlled("%s: too many links", link)
	}
	target, err := readlink(link)
	if err != nil {
		return "", fmt.Errorf("failed to read the link %s: %w", link, err)
	}
	if !filepath.IsAbs(target) {
		target = parent + "/" + target
	}
	return walkSystemControlled(target, depth+1)
}

func inspectEntry(path string) (os.FileMode, error) {
	info, err := lstat(path)
	if err != nil {
		return 0, fmt.Errorf("failed to inspect %s: %w", path, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("failed to read the owner of %s", path)
	}
	readOnly := info.Mode().IsDir() && readOnlyMount(path)
	return info.Mode(), validateSystemControl(path, stat.Uid, info.Mode(), readOnly)
}

// validateSystemControl refuses all group write, also for gid 0. A Unix group
// write bit takes effect for each member without elevation. On Linux the
// group bits are also the mask of a POSIX ACL, so this rule also refuses an
// ACL entry that lets a named account write. A macOS ACL is not in the mode
// bits, and this check does not read it. Only root can set an ACL on a path
// that root owns.
//
// A sticky folder may be group or other writable, because then only the
// owner of an entry can rename or remove it, and the next component must be
// root owned. The mode of a link has no meaning, so only its owner counts.
//
// A folder on a read-only mount may have write bits, because no account can
// create or rename an entry through that mount. A Kubernetes ConfigMap volume
// is such a mount, and its folder has the mode 0777. A file gets no such
// exception: the source of a read-only bind mount can stay writable, so a
// file with write bits can change under the mount.
//
// The folder exception has the same limit. When the source of a read-only
// bind mount is a folder that another account can write on the host, that
// account can add or replace an entry under the mount. The check cannot see
// the source of a mount. The exception stays, because a Kubernetes ConfigMap
// volume needs it, and only the host or the kubelet controls its source.
func validateSystemControl(path string, uid uint32, mode os.FileMode, readOnly bool) error {
	if !isSystemOwner(uid) {
		return notControlled("%s is owned by uid %d, not by root", path, uid)
	}
	switch {
	case mode&os.ModeSymlink != 0:
		return nil
	case !mode.IsDir() && !mode.IsRegular():
		return notControlled("%s is not a directory or a regular file", path)
	case readOnly && mode.IsDir():
		return nil
	case mode.IsDir() && mode&os.ModeSticky != 0:
		return nil
	case mode.Perm()&0o020 != 0:
		return notControlled("%s lets its group write it", path)
	case mode.Perm()&0o002 != 0:
		return notControlled("%s lets every user write it", path)
	}
	return nil
}

// The system account is root, and Program Files has no counterpart.
func requireSystemBinary(path string) error { return RequireManagedFile(path) }
