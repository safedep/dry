package malysisbundle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/oklog/ulid/v2"
	"github.com/safedep/dry/log"
)

// CacheToken identifies an active snapshot within one Store's lifetime. Only
// equality is meaningful. Its zero value represents no reader.
type CacheToken struct{ generation uint64 }

// State describes the reader currently serving this Store's lookups.
type State struct {
	Revision    uint64
	GeneratedAt time.Time
	Readable    bool
	// Generation is a comparable cache token local to this Store's lifetime.
	// It changes on the first activation, a revision change, or a replacement
	// of the active bytes (including repair at the same revision). Updating
	// only GeneratedAt preserves it. Zero means there is no active reader.
	Generation CacheToken
}

// LookupResult identifies the exact snapshot that answered a lookup.
type LookupResult struct {
	State
	AnalysisID ulid.ULID
	Found      bool
}

// SyncResult describes the active reader on return. Changed means that Sync
// activated different bytes or a different revision on this Store.
type SyncResult struct {
	State
	Changed bool
}

// StoreOption configures a Store before its initial local read.
type StoreOption func(*Store)

// WithReaderRefreshInterval enables local polling. It is off by default and
// zero disables it. A healthy poll detects an external publication at the next
// tick. Lookups use the new reader once verification and the swap finish.
// A failed poll keeps the active reader and retries at a later tick.
func WithReaderRefreshInterval(interval time.Duration) StoreOption {
	return func(s *Store) { s.interval = interval }
}

// WithDownloadTransport supplies the HTTP transport for the signed HTTPS
// object download. API credentials belong only on the manifest RPC client.
func WithDownloadTransport(transport http.RoundTripper) StoreOption {
	return func(s *Store) { s.transport = transport }
}

const defaultMaxBaseDownloadBytes int64 = 1 << 30

// WithMaxBaseDownloadBytes sets the maximum size in bytes of a downloaded
// full base, including its header and fanout table. The default is 1 GiB.
// NewStore returns an error if maxBytes is zero or negative.
func WithMaxBaseDownloadBytes(maxBytes int64) StoreOption {
	return func(s *Store) { s.maxBaseDownloadBytes = maxBytes }
}

// Store owns the active reader for one local bundle directory. It is safe
// for concurrent use. Create it with NewStore and call Close when finished.
type Store struct {
	dir                  string
	interval             time.Duration
	transport            http.RoundTripper
	maxBaseDownloadBytes int64
	ctx                  context.Context
	cancel               context.CancelFunc
	watcher              sync.WaitGroup

	// Close cancels and joins both the watcher and active Sync calls.
	lifetime sync.RWMutex
	// Writers read and publish in order. Readers keep using the old snapshot
	// during download, hashing and header validation.
	refreshMu        sync.Mutex
	lastRefreshError string // protected by refreshMu
	mu               sync.RWMutex
	reader           *Reader
	disk             diskState
	state            State
	closed           bool
}

// NewStore opens the published bundle and checks its header and dimensions.
// The directory must be dedicated to Malysis bundles; other Malysis Stores
// can share it. A missing or unusable cache creates an empty Store for Sync
// to repair. By default only an explicit Sync updates the local reader.
func NewStore(dir string, options ...StoreOption) (*Store, error) {
	if dir == "" {
		return nil, errors.New("missing Malysis bundle directory")
	}
	s := &Store{dir: dir, transport: http.DefaultTransport, maxBaseDownloadBytes: defaultMaxBaseDownloadBytes}
	for _, opt := range options {
		opt(s)
	}
	if s.interval < 0 || s.transport == nil {
		return nil, errors.New("invalid Malysis bundle store options")
	}
	if s.maxBaseDownloadBytes <= 0 {
		return nil, errors.New("maximum Malysis base download size must be positive")
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.refresh(openPublished)
	if s.interval > 0 {
		s.watcher.Add(1)
		go s.watch()
	}
	return s, nil
}

func (s *Store) watch() {
	defer s.watcher.Done()
	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.refresh(openVerified)
		}
	}
}

// State returns the active reader's revision, age and local cache token.
func (s *Store) State() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

// Lookup uses a single snapshot for both the verdict and its State. A miss
// has Found=false and a nil error. Without an active reader it returns ErrNoFile.
func (s *Store) Lookup(query *packagev1.PackageVersion) (LookupResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := LookupResult{State: s.state}
	if s.closed {
		return result, os.ErrClosed
	}
	if s.reader == nil {
		return result, ErrNoFile
	}
	var err error
	result.AnalysisID, result.Found, err = s.reader.Lookup(query)
	return result, err
}

// Close stops and joins the local watcher, cancels ongoing syncs, and closes
// the current reader once any in-flight lookups finish.
func (s *Store) Close() error {
	s.cancel()
	s.watcher.Wait()
	s.lifetime.Lock()
	defer s.lifetime.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return os.ErrClosed
	}
	s.closed = true
	s.state = State{}
	if s.reader == nil {
		return nil
	}
	err := s.reader.Close()
	s.reader = nil
	return err
}

// refresh serializes local activation with Sync. Only NewStore uses the
// header-only opener; the watcher verifies each newly adopted file.
func (s *Store) refresh(open func(string, string) (*Reader, error)) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	st, err := readState(s.dir)
	if err == nil {
		err = s.refreshFrom(st, open)
	} else if s.reader == nil && errors.Is(err, os.ErrNotExist) {
		s.lastRefreshError = ""
		return
	}
	if err != nil && err.Error() != s.lastRefreshError {
		s.lastRefreshError = err.Error()
		log.Warnf("cannot refresh Malysis bundle in %q (active revision %d): %v", s.dir, s.disk.Revision, err)
	}
}

// A concurrent publisher can retire the first file between readState and
// open. Follow a changed digest once so a short-lived Store can still load it.
func (s *Store) refreshFrom(st diskState, open func(string, string) (*Reader, error)) error {
	for attempt := 0; ; attempt++ {
		if err := s.disk.checkRevision(st.Revision); err != nil {
			return err
		}
		if st.Digest == s.disk.Digest {
			info, _ := os.Lstat(filepath.Join(s.dir, st.Digest))
			if sameObject(s.reader, info) {
				s.activate(st, nil)
				return nil
			}
		}
		reader, err := open(s.dir, st.Digest)
		if err == nil {
			s.activate(st, reader)
			return nil
		}
		if attempt == 0 {
			latest, stateErr := readState(s.dir)
			if stateErr == nil && latest.Digest != st.Digest {
				st = latest
				continue
			}
		}
		return fmt.Errorf("opening revision %d: %w", st.Revision, err)
	}
}

// activate runs under refreshMu. A nil reader means reuse the active handle.
func (s *Store) activate(st diskState, reader *Reader) SyncResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := reader != nil || st.Revision != s.disk.Revision
	if changed {
		s.state.Generation.generation++
	}
	if reader != nil {
		if s.reader != nil {
			if err := s.reader.Close(); err != nil {
				log.Warnf("closing superseded Malysis bundle reader: %v", err)
			}
		}
		s.reader = reader
	}
	s.lastRefreshError = ""
	s.disk = st
	s.state.Revision = st.Revision
	s.state.GeneratedAt = st.GeneratedAt
	s.state.Readable = true
	return SyncResult{State: s.state, Changed: changed}
}
