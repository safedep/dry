package malysisbundle

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"math"
	"slices"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/oklog/ulid/v2"
)

// Writer collects the selected analysis ID for each canonical verdict key.
// Its zero value is ready to use. Setting a key again replaces its ID, so a
// producer with competing rows must select the winner or set it last.
type Writer struct {
	entries map[[sha256.Size]byte]ulid.ULID
}

// SetVersion adds the verdict for one release. Even a version that folds to
// "0" is an exact release here.
func (w *Writer) SetVersion(pv *packagev1.PackageVersion, analysisID ulid.ULID) error {
	id, err := versionIdentity(pv)
	if err != nil {
		return err
	}
	w.set(entryKey(id.Ecosystem(), id.Name(), id.Version()), analysisID)
	return nil
}

// SetPackage adds a verdict that applies to every release of the package.
func (w *Writer) SetPackage(pkg *packagev1.Package, analysisID ulid.ULID) error {
	id, err := packageIdentity(pkg, "")
	if err != nil {
		return err
	}
	w.set(entryKey(id.Ecosystem(), id.Name(), ""), analysisID)
	return nil
}

func (w *Writer) set(key [sha256.Size]byte, analysisID ulid.ULID) {
	if w.entries == nil {
		w.entries = make(map[[sha256.Size]byte]ulid.ULID)
	}
	w.entries[key] = analysisID
}

// Write writes a deterministic file containing the currently selected verdicts.
// The caller owns the destination and publishes it only after Write succeeds.
func (w *Writer) Write(dst io.Writer) error {
	if uint64(len(w.entries)) > math.MaxUint32 {
		return errors.New("too many entries for the Malysis bundle format")
	}
	keys := make([][sha256.Size]byte, 0, len(w.entries))
	var buckets [1 << 16]uint32
	for key := range w.entries {
		buckets[order.Uint16(key[:2])]++
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b [sha256.Size]byte) int { return bytes.Compare(a[:], b[:]) })

	out := bufio.NewWriter(dst)
	if err := writeBaseIndex(out, &buckets); err != nil {
		return err
	}
	for _, key := range keys {
		id := w.entries[key]
		if _, err := out.Write(key[:]); err != nil {
			return err
		}
		if _, err := out.Write(id[:]); err != nil {
			return err
		}
	}
	return out.Flush()
}

func writeBaseIndex(out io.Writer, buckets *[1 << 16]uint32) error {
	index := make([]byte, headerSize+fanoutSize)
	copy(index, magic)
	order.PutUint16(index[8:], FormatVersion)
	order.PutUint16(index[10:], headerSize)
	order.PutUint16(index[12:], contentKind)
	order.PutUint16(index[14:], KeyVersion)
	order.PutUint32(index[16:], entrySize)
	var end uint32
	for bucket, n := range buckets {
		end += n
		order.PutUint32(index[headerSize+bucket*4:], end)
	}
	order.PutUint32(index[20:], end)
	_, err := out.Write(index)
	return err
}
