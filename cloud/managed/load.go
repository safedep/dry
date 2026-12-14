package managed

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"

	"github.com/safedep/dry/cloud"
	"github.com/safedep/dry/cloud/endpointidentity"
	"github.com/safedep/dry/cloud/internal/managedpath"
	"github.com/safedep/dry/cloud/internal/usercloud"
	"github.com/safedep/dry/log"
	"github.com/safedep/dry/toolcontract"
)

// LoadedMode is the mode of this machine as Load finds it. It has one value
// more than Mode: invalid_config. A caller that switches on Mode never sees
// that value, because Detect does not return it.
type LoadedMode string

const (
	// LoadedManaged is a machine with a valid shared managed file that only
	// a system account controls.
	LoadedManaged LoadedMode = "managed"

	// LoadedInvalidConfig is a machine whose config does not apply: a
	// managed source that fails the owner check or the checks of the content,
	// a folder of the managed sources that cannot be found, or a user cloud
	// file that cloud.ReadUserCloudFile also refuses. Every tool drops the cloud layer, and the
	// user cloud file does not decide. Snapshot.Err says why.
	LoadedInvalidConfig LoadedMode = "invalid_config"

	// LoadedUser is a machine with no managed source and a valid user cloud
	// file that names a tenant.
	LoadedUser LoadedMode = "user"

	// LoadedUnconfigured is a machine with no managed source and no tenant
	// in a user cloud file.
	LoadedUnconfigured LoadedMode = "unconfigured"
)

// ErrInvalidConfig is the error of Snapshot.Err when the content of a file
// fails a check: it does not parse, its version is not 1, a value is not
// valid, it is too large or it is not a regular file. It is also the error
// when the folder of the managed sources cannot be found. A managed source
// that fails the owner check gives ErrUntrustedSource instead.
var ErrInvalidConfig = errors.New("cloud/managed: the config is not valid")

// ConfigError is a fault in the content of a file. It names the file, the
// line and the key, and never quotes a value, because a person can paste a
// secret into the file. Status output shows it, so that IT finds the fault.
//
// It wraps ErrInvalidConfig.
type ConfigError struct {
	// Source is the path of the file.
	Source string
	// Line is the line of the fault in a YAML file. It is 0 for a property
	// list and for a fault of the whole file.
	Line int
	// Key is the dotted path of the key, such as cloud.stale_after. It is
	// empty for a fault of the whole file. A key that is not a plain name
	// shows as "?".
	Key string
	// Reason says what is wrong, with no value of the file.
	Reason string
}

func (e *ConfigError) Error() string {
	if e.Key == "" {
		if e.Line > 0 {
			return fmt.Sprintf("%s %s at line %d", e.Source, e.Reason, e.Line)
		}
		return e.Source + " " + e.Reason
	}
	if e.Line > 0 {
		return fmt.Sprintf("%s: line %d: %s %s", e.Source, e.Line, e.Key, e.Reason)
	}
	return fmt.Sprintf("%s: %s %s", e.Source, e.Key, e.Reason)
}

// Unwrap returns ErrInvalidConfig.
func (e *ConfigError) Unwrap() error { return ErrInvalidConfig }

// Snapshot is the config of this machine at one time.
type Snapshot struct {
	Mode LoadedMode
	// Source is the path of the file that decides the mode. For a managed
	// source that fails the owner check, it is that source. It is empty in
	// unconfigured mode.
	Source string
	// Document is the content of the source in managed and user mode. In
	// unconfigured mode it is the content of a user cloud file that names
	// no tenant, so a caller can read its key storage. It is zero in
	// invalid_config mode.
	Document Document
	// Issues are the problems that do not stop the config: a value that this
	// version does not know, a second managed source, a user cloud file on a
	// managed endpoint.
	Issues []toolcontract.Issue
	// UnknownKeys are the dotted paths of the keys that version 1 does not
	// know. Load writes a warning to the log for each one, and check-in
	// carries them.
	UnknownKeys []string
	// Err is set in invalid_config mode only. It wraps ErrUntrustedSource for
	// a managed source that fails the owner check, and ErrInvalidConfig for
	// any other reason. A fault in the content of a managed source is a
	// *ConfigError. For the user cloud file, Err also wraps the error of
	// cloud.ReadUserCloudFile and cloud.ErrInvalidUserCloudFile.
	Err error
}

// maxFileSize limits the read of a source. The file holds a few keys.
const maxFileSize = 1 << 20

// Load reads the config of this machine and decides its mode.
//
// The first managed source that is present decides, in the order of Sources,
// as Detect does. A source that passes the owner check is read: the macOS
// profile as a property list, every other source as YAML. When the content
// passes the checks of version 1, the mode is managed. Otherwise the mode is
// invalid_config, and Err says why. Load does not read the user cloud file
// on a machine with a managed source, and it reports a user cloud file that
// exists there as SHADOWED_USER_CLOUD_FILE. It reports a second managed
// source that is present as CONFIG_CONFLICT.
//
// With no managed source, the user cloud file decides. It has the keys of
// version 1, less the keys that only IT may set. Its reader is as lenient as
// cloud.ReadUserCloudFile: a file that cloud.ReadUserCloudFile refuses makes
// invalid_config, and any other fault is an issue that drops its key. A file
// with a tenant makes user mode. No file, or a file with no tenant, makes
// unconfigured. So Load and Detect agree on the mode of every user cloud
// file.
//
// Detect does not check the content of a managed source, so where Load
// returns invalid_config for a managed source, Detect returns managed.
func Load() Snapshot {
	source, err := probe.Find()
	if err != nil {
		return Snapshot{Mode: LoadedInvalidConfig, Source: source, Err: err}
	}
	if source == managedpath.UnresolvedSource {
		return Snapshot{Mode: LoadedInvalidConfig, Source: source,
			Err: fmt.Errorf("%w: cannot find the folder of %s", ErrInvalidConfig, source)}
	}
	if source != "" {
		return loadManaged(source)
	}
	return loadUser()
}

func loadManaged(source string) Snapshot {
	c, err := readDocument(source, scopeManaged)
	if err != nil {
		if !errors.Is(err, ErrInvalidConfig) {
			// The source went away after the owner check.
			err = fmt.Errorf("%w: %w", &ConfigError{Source: source, Reason: "cannot be read"}, err)
		}
		return Snapshot{Mode: LoadedInvalidConfig, Source: source, Err: err}
	}
	s := Snapshot{Mode: LoadedManaged, Source: source, Document: c.doc, Issues: c.issues, UnknownKeys: c.unknown}
	if others := probe.PresentAfter(source); len(others) > 0 {
		s.Issues = append(s.Issues, toolcontract.Issue{
			Code:   toolcontract.IssueConfigConflict,
			Detail: fmt.Sprintf("%s applies, and %s does not", source, strings.Join(others, ", ")),
		})
	}
	if path, err := cloud.UserCloudFilePath(); err == nil {
		if _, err := probe.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			s.Issues = append(s.Issues, toolcontract.Issue{
				Code:   toolcontract.IssueShadowedUserCloudFile,
				Detail: fmt.Sprintf("%s does not apply on a managed endpoint", path),
			})
		}
	}
	return s
}

// loadUserCloudFile is a variable so that a test can change the file
// between the read and the decode.
var loadUserCloudFile = usercloud.Load

// loadUser reads the user cloud file once. The decoder of
// cloud.ReadUserCloudFile decides whether the file is valid, the tenant, the
// key storage and the endpoint id, and so the mode, exactly as Detect does:
// every tool on one machine then agrees on user mode. The reader of version
// 1 decodes the same bytes and adds only the other keys, the issues and the
// unknown keys. A file that it cannot read is one issue, and it never changes
// the mode or the tenant.
func loadUser() Snapshot {
	path, err := cloud.UserCloudFilePath()
	if err != nil {
		return Snapshot{Mode: LoadedUnconfigured}
	}
	f, data, err := loadUserCloudFile(path)
	if err != nil {
		return Snapshot{Mode: LoadedInvalidConfig, Source: path, Err: fmt.Errorf("%w: %w", ErrInvalidConfig, err)}
	}
	if data == nil {
		return Snapshot{Mode: LoadedUnconfigured}
	}
	s := Snapshot{Mode: LoadedUser, Source: path}
	c, err := checkDocument(path, data, scopeUser)
	switch {
	case err != nil:
		detail := "the reader of version 1 cannot read the file, so only the tenant, the key storage and the endpoint id apply: " + err.Error()
		warnOnce(path, detail)
		s.Issues = []toolcontract.Issue{{Code: toolcontract.IssueUnsupportedValue, Detail: detail}}
		s.Document.Version = 1
	default:
		s.Document, s.Issues, s.UnknownKeys = c.doc, c.issues, c.unknown
	}
	s.Document.Cloud.Tenant = f.Tenant
	s.Document.Cloud.KeyStorage = f.KeyStorage
	s.Document.Cloud.EndpointID = ""
	if f.EndpointID != "" {
		if endpointidentity.ValidateEndpointID(f.EndpointID) == nil {
			s.Document.Cloud.EndpointID = f.EndpointID
		} else if !slices.ContainsFunc(s.Issues, func(is toolcontract.Issue) bool { return strings.HasPrefix(is.Detail, "cloud.endpoint_id ") }) {
			s.Issues = append(s.Issues, toolcontract.Issue{Code: toolcontract.IssueUnsupportedValue,
				Detail: "cloud.endpoint_id is not a valid endpoint id. The tools ignore the key"})
		}
	}
	if f.Tenant == "" {
		s.Mode, s.Source = LoadedUnconfigured, ""
	}
	return s
}

// readDocument reads and checks the file at path. A missing file gives an
// error that wraps fs.ErrNotExist. Every other error wraps ErrInvalidConfig.
func readDocument(path string, sc scope) (*checker, error) {
	data, err := readSource(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		e := &ConfigError{Source: path, Reason: "cannot be read"}
		return nil, fmt.Errorf("%w: %w", e, err)
	}
	return checkDocument(path, data, sc)
}

// checkDocument checks the content of the file at path and warns once of
// each unknown key and each issue.
func checkDocument(path string, data []byte, sc scope) (*checker, error) {
	c, err := parse(path, data, sc, false)
	if err != nil {
		return nil, err
	}
	for _, k := range c.unknown {
		warnOnce(path, k+" is not a key of version 1 of the file. The tool ignores it")
	}
	for _, is := range c.issues {
		warnOnce(path, is.Detail)
	}
	return c, nil
}

// warned holds the warnings that this process wrote, by source. A tool can
// call Load many times in one run, and one warning for each is enough.
var warned sync.Map

func warnOnce(source, msg string) {
	if _, done := warned.LoadOrStore(source+"\x00"+msg, struct{}{}); !done {
		log.Warnf("cloud/managed: %s: %s", source, msg)
	}
}

// parse decodes and checks the content of the file at path. A fault is a
// *ConfigError.
func parse(path string, data []byte, sc scope, strict bool) (*checker, error) {
	var tree *node
	var err error
	if strings.HasSuffix(path, ".plist") {
		tree, err = decodePlist(data)
	} else {
		tree, err = decodeYAML(data, sc == scopeUser && !strict)
	}
	if err == nil {
		var c *checker
		if c, err = check(tree, sc, strict); err == nil {
			return c, nil
		}
	}
	var f *fault
	if !errors.As(err, &f) {
		f = &fault{reason: err.Error()}
	}
	return nil, &ConfigError{Source: path, Line: f.line, Key: f.key, Reason: f.reason}
}

// readSource reads a regular file of at most maxFileSize bytes. It opens the
// file once and checks the type on the open handle, so the path cannot change
// to another file between the check and the read. The open does not wait on a
// FIFO. A link is followed: the owner check of a managed source already
// accepts only a link that root owns, and the user cloud file belongs to the
// user.
func readSource(path string) ([]byte, error) {
	f, err := openSource(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileSize {
		return nil, fmt.Errorf("larger than %d bytes", maxFileSize)
	}
	return data, nil
}
