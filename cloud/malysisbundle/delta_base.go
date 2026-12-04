package malysisbundle

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math"
	"slices"
)

// Delta v1 reconstructs the exact layout emitted by Writer. Other layouts
// need the full-base path.
type baseScan struct {
	r          *bufio.Reader
	fanout     []byte
	count, pos uint32
	entry      [entrySize]byte
	ok         bool
	err        error
}

func scanBase(src io.Reader) (*baseScan, error) {
	r := bufio.NewReaderSize(src, 32*1024)
	var header [headerSize]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	idx, _, err := decodeHeader(header)
	if err != nil {
		return nil, err
	}
	if idx.fanoutStart != headerSize || idx.stride != entrySize {
		return nil, errors.New("delta v1 needs the canonical base layout")
	}
	table := make([]byte, fanoutSize)
	if _, err := io.ReadFull(r, table); err != nil {
		return nil, err
	}
	var prev uint32
	for i := 0; i < len(table); i += 4 {
		n := order.Uint32(table[i:])
		if n < prev {
			return nil, errors.New("invalid base fanout order")
		}
		prev = n
	}
	if prev != idx.count {
		return nil, errors.New("invalid base fanout count")
	}
	scan := &baseScan{r: r, fanout: table, count: idx.count}
	scan.advance()
	return scan, scan.err
}

func (s *baseScan) advance() {
	s.ok = false
	if s.pos == s.count {
		s.err = expectEOF(s.r)
		return
	}
	previous := s.entry
	if _, s.err = io.ReadFull(s.r, s.entry[:]); s.err != nil {
		return
	}
	if s.pos != 0 && bytes.Compare(previous[:sha256.Size], s.entry[:sha256.Size]) >= 0 {
		s.err = errors.New("base keys are duplicated or out of order")
		return
	}
	offset := 4 * int(order.Uint16(s.entry[:2]))
	if s.pos >= order.Uint32(s.fanout[offset:]) || (offset > 0 && s.pos < order.Uint32(s.fanout[offset-4:])) {
		s.err = errors.New("base entry disagrees with fanout")
		return
	}
	s.pos++
	s.ok = true
}

// compareKey orders an exhausted input after a live one.
func (s *baseScan) compareKey(other *baseScan) int {
	if !s.ok {
		return 1
	}
	if !other.ok {
		return -1
	}
	return bytes.Compare(s.entry[:sha256.Size], other.entry[:sha256.Size])
}

// Apply reconstructs the newest full base in a separate destination. It
// verifies the held base for revision and the output against the supplied
// manifest base SHA-256. The caller discards dst on any error. The held
// file must remain immutable during both passes. Each pass reads from offset
// zero independently of any concurrent lookups or other readers.
func (p *DeltaPack) Apply(dst io.Writer, revision uint64, held io.ReaderAt, target [sha256.Size]byte) error {
	return p.apply(context.Background(), dst, revision, held, target)
}

// The Store supplies its Sync context so an addition-only pack can stop even
// after the held input is exhausted. Direct codec callers use Apply above.
func (p *DeltaPack) apply(ctx context.Context, dst io.Writer, revision uint64, held io.ReaderAt, target [sha256.Size]byte) error {
	if p.from == 0 || revision < p.from || revision >= p.Revision() {
		return errors.New("held revision is outside the delta update window")
	}
	if p.digestAt(p.Revision()) != target {
		return errors.New("delta target differs from the manifest base SHA-256")
	}
	// A later set or removal supersedes all earlier operations for one key.
	latest := make(map[[sha256.Size]byte]deltaChange)
	for _, step := range p.steps[revision-p.from:] {
		for _, change := range step.changes {
			if err := ctx.Err(); err != nil {
				return err
			}
			latest[[sha256.Size]byte(change.entry[:sha256.Size])] = change
		}
	}
	changes := make([]deltaChange, 0, len(latest))
	for _, change := range latest {
		if err := ctx.Err(); err != nil {
			return err
		}
		changes = append(changes, change)
	}
	slices.SortFunc(changes, func(a, b deltaChange) int {
		return bytes.Compare(a.entry[:sha256.Size], b.entry[:sha256.Size])
	})

	// The fanout precedes the entries. Count the result and verify the source
	// on the first pass, then stream the entries without holding a base in RAM.
	var buckets [1 << 16]uint32
	var count uint64
	heldHash := sha256.New()
	heldBytes := io.NewSectionReader(held, 0, math.MaxInt64)
	err := mergeBase(ctx, io.TeeReader(heldBytes, heldHash), changes, func(entry []byte) error {
		count++
		if count > math.MaxUint32 {
			return errors.New("too many entries for the Malysis bundle format")
		}
		buckets[order.Uint16(entry[:2])]++
		return nil
	})
	if err != nil {
		return err
	}
	if [sha256.Size]byte(heldHash.Sum(nil)) != p.digestAt(revision) {
		return errors.New("held base SHA-256 differs from the delta history")
	}

	result := sha256.New()
	w := bufio.NewWriter(io.MultiWriter(dst, result))
	if err := writeBaseIndex(w, &buckets); err != nil {
		return err
	}
	if err := mergeBase(ctx, io.NewSectionReader(held, 0, math.MaxInt64), changes, func(entry []byte) error {
		_, err := w.Write(entry)
		return err
	}); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if [sha256.Size]byte(result.Sum(nil)) != target {
		return errors.New("reconstructed base SHA-256 differs from the manifest")
	}
	return nil
}

func mergeBase(ctx context.Context, held io.Reader, changes []deltaChange, emit func([]byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := scanBase(held)
	if err != nil {
		return err
	}
	for source.err == nil && (source.ok || len(changes) != 0) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(changes) == 0 || (source.ok && bytes.Compare(source.entry[:sha256.Size], changes[0].entry[:sha256.Size]) < 0) {
			if err := emit(source.entry[:]); err != nil {
				return err
			}
			source.advance()
			continue
		}
		change := &changes[0]
		if source.ok && bytes.Equal(source.entry[:sha256.Size], change.entry[:sha256.Size]) {
			source.advance()
		}
		if !change.remove {
			if err := emit(change.entry[:]); err != nil {
				return err
			}
		}
		changes = changes[1:]
	}
	return source.err
}
