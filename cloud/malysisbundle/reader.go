package malysisbundle

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"strings"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/oklog/ulid/v2"
	"github.com/safedep/dry/api/pb"
	"github.com/safedep/dry/cloud/internal/cachefile"
)

// ErrNoFile identifies a missing, unreadable, malformed, or unsupported file.
// A readable file with no matching verdict returns found=false and a nil error.
var ErrNoFile = errors.New("no usable Malysis bundle")

// LookupFile looks up an unmodified package version in the file at path. It
// returns the analysis ID of the exact release in preference to a package-wide
// verdict. It closes the file after each call so readers see a replacement.
func LookupFile(path string, pv *packagev1.PackageVersion) (analysisID ulid.ULID, found bool, err error) {
	identity, err := versionIdentity(pv)
	if err != nil {
		return ulid.ULID{}, false, err
	}
	file, info, err := cachefile.OpenRegular(path, fs.ErrInvalid)
	if err != nil {
		return ulid.ULID{}, false, fmt.Errorf("%w: %w", ErrNoFile, err)
	}
	defer func() { _ = file.Close() }()

	analysisID, found, err = lookup(file, info.Size(), identity)
	if err != nil {
		return ulid.ULID{}, false, fmt.Errorf("%w: %w", ErrNoFile, err)
	}
	return analysisID, found, nil
}

type fileIndex struct {
	file        io.ReaderAt
	fanoutStart int64
	stride      int64
	count       uint32
}

func readIndex(file io.ReaderAt, size int64) (fileIndex, error) {
	var h [headerSize]byte
	if _, err := file.ReadAt(h[:], 0); err != nil {
		return fileIndex{}, err
	}
	if string(h[:8]) != magic || order.Uint16(h[8:]) != FormatVersion ||
		order.Uint16(h[12:]) != contentKind || order.Uint16(h[14:]) != KeyVersion {
		return fileIndex{}, errors.New("unsupported header, content kind or key version")
	}
	index := fileIndex{
		file: file, fanoutStart: int64(order.Uint16(h[10:])),
		stride: int64(order.Uint32(h[16:])), count: order.Uint32(h[20:]),
	}
	dataSize := size - index.fanoutStart - fanoutSize
	if index.fanoutStart < headerSize || index.stride < entrySize || dataSize < 0 ||
		dataSize/index.stride != int64(index.count) || dataSize%index.stride != 0 {
		return fileIndex{}, errors.New("invalid file dimensions")
	}
	var last [4]byte
	if _, err := file.ReadAt(last[:], index.fanoutStart+fanoutSize-4); err != nil {
		return fileIndex{}, err
	}
	if order.Uint32(last[:]) != index.count {
		return fileIndex{}, errors.New("fanout count differs from entry count")
	}
	return index, nil
}

func lookup(file io.ReaderAt, size int64, id pb.PackageVersion) (ulid.ULID, bool, error) {
	index, err := readIndex(file, size)
	if err != nil {
		return ulid.ULID{}, false, err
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
			analysisID, found, err := index.probe(key)
			if found || err != nil {
				return analysisID, found, err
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
		_, err = idx.file.ReadAt(counts[4:], idx.fanoutStart)
	} else {
		_, err = idx.file.ReadAt(counts[:], idx.fanoutStart+(bucket-1)*4)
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
