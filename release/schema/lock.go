package schema

import (
	"bytes"
	"fmt"
	"os"

	"go.yaml.in/yaml/v3"
)

// Lock is release.lock: for each tool of the next suite, the version and the SHA-256 of each artifact.
// It holds no min_version, revoked list or use case. products.yaml holds those.
type Lock struct {
	Schema int                 `yaml:"schema"`
	Tools  map[string]LockTool `yaml:"tools"`
}

// LockTool is the locked release of one tool.
type LockTool struct {
	Version string `yaml:"version"`
	// Commit is the commit of the tag v<version>. The certificate of the release bundle must name it in
	// the Source Repository Digest extension. A branch pin names no tag, so without this field an older
	// bundle of the same branch could stand for a newer version.
	Commit string `yaml:"commit"`
	// ChecksumsSHA256 is the digest of checksums.txt, the file that the release bundle signs.
	ChecksumsSHA256 string `yaml:"checksums_sha256"`
	// BundleSHA256 is the digest of checksums.txt.sigstore.json. publish.yml copies the bundle to
	// pkg.safedep.io, so the lock names the bytes of every file that the copy writes.
	BundleSHA256 string                  `yaml:"bundle_sha256"`
	Artifacts    map[string]LockArtifact `yaml:"artifacts"`
	// Scripts maps the file name of each install script of the release to its digest.
	Scripts map[string]string `yaml:"scripts,omitempty"`
}

// LockArtifact is one release archive.
type LockArtifact struct {
	Name   string `yaml:"name"`
	SHA256 string `yaml:"sha256"`
	// Files maps each regular file in the archive to its digest.
	Files map[string]string `yaml:"files"`
}

const lockHeader = "# The release lock of the next suite. pkgtool lock add writes it, and pkgtool lock verify checks\n" +
	"# each changed entry against the identity pin of its tool. Do not edit it by hand.\n"

// LoadLock reads and validates release.lock.
func LoadLock(path string) (Lock, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Lock{}, fmt.Errorf("read lock: %w", err)
	}
	l, err := ParseLock(data)
	if err != nil {
		return Lock{}, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

// ParseLock validates and decodes release.lock bytes.
func ParseLock(data []byte) (Lock, error) {
	var l Lock
	if err := decodeYAML(KindLock, data, &l); err != nil {
		return Lock{}, err
	}
	for name, t := range l.Tools {
		if err := checkVersion("tools."+name+".version", t.Version); err != nil {
			return Lock{}, err
		}
	}
	return l, nil
}

// LockVersions is the version of each tool that one release lock names.
type LockVersions map[string]string

// Versions returns the version of each tool of the lock.
func (l Lock) Versions() LockVersions {
	out := LockVersions{}
	for name, t := range l.Tools {
		out[name] = t.Version
	}
	return out
}

// ParseLockVersions reads only the tool versions of a release lock. The retention window reads locks
// from the git history, and an older lock can lack a field that the current schema needs. ParseLock
// would refuse that lock, and the build of the next manifest would stop.
func ParseLockVersions(data []byte) (LockVersions, error) {
	var l struct {
		Tools map[string]struct {
			Version string `yaml:"version"`
		} `yaml:"tools"`
	}
	if err := yaml.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}
	out := LockVersions{}
	for name, t := range l.Tools {
		if err := checkVersion("tools."+name+".version", t.Version); err != nil {
			return nil, err
		}
		out[name] = t.Version
	}
	return out, nil
}

// Marshal encodes the lock with its header. Map keys come out in order, so the same lock always gives
// the same bytes.
func (l Lock) Marshal() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(lockHeader)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(l); err != nil {
		return nil, fmt.Errorf("encode lock: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode lock: %w", err)
	}
	return buf.Bytes(), nil
}

// WriteLock validates the lock and writes it to path.
func WriteLock(path string, l Lock) error {
	data, err := l.Marshal()
	if err != nil {
		return err
	}
	if _, err := ParseLock(data); err != nil {
		return fmt.Errorf("refuse to write an invalid lock: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write lock: %w", err)
	}
	return nil
}
