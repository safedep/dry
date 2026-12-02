package malysisbundle

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/oklog/ulid/v2"
	"github.com/safedep/dry/api/pb"
	"github.com/safedep/dry/cloud/internal/cachefile"
	"github.com/safedep/dry/log"
)

// ErrNoFile identifies a missing, unreadable, malformed, or unsupported file.
// A readable file with no matching verdict returns found=false and a nil error.
var ErrNoFile = errors.New("no usable Malysis bundle")

// Reader owns an open, immutable bundle. A Reader may be used by concurrent
// lookups. The caller closes it when finished with this bundle revision.
type Reader struct {
	mu    sync.RWMutex
	file  *os.File
	index fileIndex
}

type readerOptions struct {
	cacheFanout bool
}

// ReaderOption configures a Reader when it is opened.
type ReaderOption func(*readerOptions)

// WithCachedFanout reads the 256 KiB fanout table once at open. Entries still
// come from the file. By default, a lookup reads only the counts it needs.
func WithCachedFanout() ReaderOption {
	return func(o *readerOptions) { o.cacheFanout = true }
}

// NewReader opens and validates the bundle header for repeated lookups.
// The reader stays on this file until Close, even if sync activates a new one.
func NewReader(path string, opts ...ReaderOption) (*Reader, error) {
	var options readerOptions
	for _, opt := range opts {
		opt(&options)
	}
	file, info, err := cachefile.OpenRegular(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoFile, err)
	}
	index, err := readIndex(file, info.Size())
	if err == nil && options.cacheFanout {
		data := make([]byte, fanoutSize)
		if _, err = index.fanout.ReadAt(data, 0); err == nil {
			index.fanout = bytes.NewReader(data)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoFile, errors.Join(err, file.Close()))
	}
	return &Reader{file: file, index: index}, nil
}

// Close waits for active lookups and returns any error from closing the file.
// Subsequent lookups of valid package versions and repeated calls to Close
// return an error matching os.ErrClosed.
func (r *Reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return os.ErrClosed
	}
	err := r.file.Close()
	r.file = nil
	r.index = fileIndex{}
	return err
}

// Lookup finds the exact release or package-wide verdict for a raw package
// version. An exact hit takes precedence. A miss returns found=false and nil.
// A valid lookup after Close returns os.ErrClosed.
func (r *Reader) Lookup(pv *packagev1.PackageVersion) (ulid.ULID, bool, error) {
	identity, err := versionIdentity(pv)
	if err != nil {
		return ulid.ULID{}, false, err
	}
	return r.lookup(identity)
}

// LookupFile opens the given bundle for one lookup and closes it before
// returning. A close failure is logged on a hit and returned otherwise.
// For a batch of lookups in one revision, use NewReader.
func LookupFile(path string, pv *packagev1.PackageVersion) (analysisID ulid.ULID, found bool, err error) {
	identity, err := versionIdentity(pv)
	if err != nil {
		return ulid.ULID{}, false, err
	}
	r, err := NewReader(path)
	if err != nil {
		return ulid.ULID{}, false, err
	}
	return r.lookupAndClose(identity)
}

func (r *Reader) lookupAndClose(identity pb.PackageVersion) (ulid.ULID, bool, error) {
	analysisID, found, err := r.lookup(identity)
	if closeErr := r.Close(); closeErr != nil {
		if found {
			log.Warnf("closing Malysis bundle after a verified hit: %v", closeErr)
		} else {
			err = errors.Join(err, fmt.Errorf("%w: %w", ErrNoFile, closeErr))
		}
	}
	return analysisID, found, err
}

type fileIndex struct {
	file        io.ReaderAt
	fanout      io.ReaderAt
	fanoutStart int64
	stride      int64
	count       uint32
}

func readIndex(file io.ReaderAt, size int64) (fileIndex, error) {
	var h [headerSize]byte
	if _, err := file.ReadAt(h[:], 0); err != nil {
		return fileIndex{}, err
	}
	index, expected, err := decodeHeader(h)
	if err != nil {
		return fileIndex{}, err
	}
	if size != expected {
		return fileIndex{}, errors.New("invalid file dimensions")
	}
	index.file = file
	index.fanout = io.NewSectionReader(file, index.fanoutStart, fanoutSize)
	var last [4]byte
	if _, err := index.fanout.ReadAt(last[:], fanoutSize-4); err != nil {
		return fileIndex{}, err
	}
	if order.Uint32(last[:]) != index.count {
		return fileIndex{}, errors.New("fanout count differs from entry count")
	}
	return index, nil
}

// decodeHeader checks the layout once for both random-access reads and
// streamed downloads. It rejects dimensions that cannot fit an int64 offset.
func decodeHeader(h [headerSize]byte) (fileIndex, int64, error) {
	if string(h[:8]) != magic || order.Uint16(h[8:]) != FormatVersion ||
		order.Uint16(h[12:]) != contentKind || order.Uint16(h[14:]) != KeyVersion {
		return fileIndex{}, 0, errors.New("unsupported header, content kind or key version")
	}
	index := fileIndex{fanoutStart: int64(order.Uint16(h[10:])), stride: int64(order.Uint32(h[16:])), count: order.Uint32(h[20:])}
	start := index.fanoutStart + fanoutSize
	if index.fanoutStart < headerSize || index.stride < entrySize || int64(index.count) > (math.MaxInt64-start)/index.stride {
		return fileIndex{}, 0, errors.New("invalid file dimensions")
	}
	return index, start + int64(index.count)*index.stride, nil
}

func (r *Reader) lookup(id pb.PackageVersion) (ulid.ULID, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.file == nil {
		return ulid.ULID{}, false, os.ErrClosed
	}
	names := []string{id.Name()}
	if id.Ecosystem() == packagev1.Ecosystem_ECOSYSTEM_GO {
		if lower := strings.ToLower(id.Name()); lower != id.Name() {
			names = append(names, lower)
		}
	}
	for _, version := range [...]string{id.Version(), ""} {
		for _, name := range names {
			key := entryKey(id.Ecosystem(), name, version)
			analysisID, found, err := r.index.probe(key)
			if err != nil {
				return ulid.ULID{}, false, fmt.Errorf("%w: %w", ErrNoFile, err)
			}
			if found {
				return analysisID, true, nil
			}
		}
	}
	return ulid.ULID{}, false, nil
}

func (idx fileIndex) probe(key [sha256.Size]byte) (ulid.ULID, bool, error) {
	bucket := int64(order.Uint16(key[:2]))
	var counts [8]byte
	var err error
	if bucket == 0 {
		_, err = idx.fanout.ReadAt(counts[4:], 0)
	} else {
		_, err = idx.fanout.ReadAt(counts[:], (bucket-1)*4)
	}
	if err != nil {
		return ulid.ULID{}, false, err
	}
	first, end := order.Uint32(counts[:]), order.Uint32(counts[4:])
	if first > end || end > idx.count {
		return ulid.ULID{}, false, errors.New("invalid fanout range")
	}
	if first == end {
		return ulid.ULID{}, false, nil
	}

	entries := idx.fanoutStart + fanoutSize
	// Usually the bucket fits in one small read. A large bucket or an extended
	// entry must never turn a lookup into a file-sized allocation.
	size := int64(end-first) * idx.stride
	if size <= 4096 {
		data := make([]byte, size)
		if _, err := idx.file.ReadAt(data, entries+int64(first)*idx.stride); err != nil {
			return ulid.ULID{}, false, err
		}
		for offset := int64(0); offset < size; offset += idx.stride {
			if bytes.Equal(key[:], data[offset:offset+sha256.Size]) {
				return ulid.ULID(data[offset+sha256.Size : offset+entrySize]), true, nil
			}
		}
		return ulid.ULID{}, false, nil
	}

	var entry [entrySize]byte
	for first < end {
		mid := first + (end-first)/2
		if _, err := idx.file.ReadAt(entry[:], entries+int64(mid)*idx.stride); err != nil {
			return ulid.ULID{}, false, err
		}
		switch bytes.Compare(key[:], entry[:sha256.Size]) {
		case 0:
			return ulid.ULID(entry[sha256.Size:]), true, nil
		case -1:
			end = mid
		default:
			first = mid + 1
		}
	}
	return ulid.ULID{}, false, nil
}
