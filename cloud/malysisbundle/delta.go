package malysisbundle

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
)

const (
	deltaMagic   = "SDEPDELT"
	deltaVersion = 1
	deltaSet     = 1
	deltaRemove  = 2
)

// DeltaPack holds the ordered changes between consecutive publications for
// this bundle format and key version. Use NewDeltaPack or ReadDeltaPack.
// Finish appending or trimming before sharing a pack between readers.
type DeltaPack struct {
	from   uint64
	digest [sha256.Size]byte
	steps  []deltaStep
}

type deltaStep struct {
	started int64 // Unix milliseconds at the start of the export
	digest  [sha256.Size]byte
	changes []deltaChange // strictly increasing key order
}

type deltaChange struct {
	entry  [entrySize]byte // key followed by analysis ID for a set
	remove bool
}

// NewDeltaPack starts an empty history at the given full base.
func NewDeltaPack(revision uint64, digest [sha256.Size]byte) (*DeltaPack, error) {
	if revision == 0 {
		return nil, errors.New("a delta pack needs a positive starting revision")
	}
	return &DeltaPack{from: revision, digest: digest}, nil
}

// FromRevision is the earliest full base to which this pack applies.
func (p *DeltaPack) FromRevision() uint64 { return p.from }

// Revision is the newest full base described by the pack.
func (p *DeltaPack) Revision() uint64 { return p.from + uint64(len(p.steps)) }

func (p *DeltaPack) digestAt(rev uint64) [sha256.Size]byte {
	if rev == p.from {
		return p.digest
	}
	return p.steps[rev-p.from-1].digest
}

// Append compares two complete, sorted base files and adds the next revision.
// The previous file must match the current end of the pack. A failed append
// leaves the pack untouched. The exporter skips Append for unchanged bases.
func (p *DeltaPack) Append(revision uint64, startedAt time.Time, previous, next io.Reader) error {
	if p.from == 0 || revision == 0 || revision-1 != p.Revision() || startedAt.IsZero() {
		return errors.New("expected the next delta revision and an export start time")
	}
	previousHash, nextHash := sha256.New(), sha256.New()
	old, err := scanBase(io.TeeReader(previous, previousHash))
	if err != nil {
		return err
	}
	current, err := scanBase(io.TeeReader(next, nextHash))
	if err != nil {
		return err
	}
	step := deltaStep{started: startedAt.UnixMilli()}
	for old.err == nil && current.err == nil && (old.ok || current.ok) {
		switch old.compareKey(current) {
		case -1:
			step.changes = append(step.changes, deltaChange{entry: old.entry, remove: true})
			old.advance()
		case 1:
			step.changes = append(step.changes, deltaChange{entry: current.entry})
			current.advance()
		default:
			if old.entry != current.entry {
				step.changes = append(step.changes, deltaChange{entry: current.entry})
			}
			old.advance()
			current.advance()
		}
	}
	if err := errors.Join(old.err, current.err); err != nil {
		return err
	}
	if [sha256.Size]byte(previousHash.Sum(nil)) != p.digestAt(p.Revision()) {
		return errors.New("previous base SHA-256 differs from the end of the delta pack")
	}
	if len(step.changes) == 0 {
		return errors.New("delta revision has no changed entries")
	}
	step.digest = [sha256.Size]byte(nextHash.Sum(nil))
	p.steps = append(p.steps, step)
	return nil
}

// TrimBefore drops history through the last step started before cutoff. The
// digest of that step becomes the new starting digest. Cutoffs are compared
// at the wire precision of one millisecond. An empty pack is valid.
func (p *DeltaPack) TrimBefore(cutoff time.Time) {
	cutoffMillis := cutoff.UnixMilli()
	var drop int
	for i, step := range p.steps {
		if step.started < cutoffMillis {
			drop = i + 1
		}
	}
	if drop == 0 {
		return
	}
	p.digest = p.steps[drop-1].digest
	p.from += uint64(drop)
	clear(p.steps[:drop])
	p.steps = p.steps[drop:]
}

type deltaHeader struct {
	Magic                      [8]byte
	Version, Format, Kind, Key uint16
	From                       uint64
	Digest                     [sha256.Size]byte
	Steps                      uint64
}

type deltaStepHeader struct {
	Revision uint64
	Started  int64
	Digest   [sha256.Size]byte
	Changes  uint64
}

// Write serializes the pack deterministically. The caller publishes the
// resulting bytes and their SHA-256 only if Write succeeds.
func (p *DeltaPack) Write(dst io.Writer) error {
	if p.from == 0 {
		return errors.New("uninitialized delta pack")
	}
	w := bufio.NewWriter(dst)
	h := deltaHeader{
		Version: deltaVersion, Format: FormatVersion, Kind: contentKind, Key: KeyVersion,
		From: p.from, Digest: p.digest, Steps: uint64(len(p.steps)),
	}
	copy(h.Magic[:], deltaMagic)
	if err := binary.Write(w, order, h); err != nil {
		return err
	}
	for i, step := range p.steps {
		header := deltaStepHeader{
			Revision: p.from + uint64(i) + 1, Started: step.started,
			Digest: step.digest, Changes: uint64(len(step.changes)),
		}
		if err := binary.Write(w, order, header); err != nil {
			return err
		}
		for _, change := range step.changes {
			op, data := byte(deltaSet), change.entry[:]
			if change.remove {
				op, data = deltaRemove, data[:sha256.Size]
			}
			if err := w.WriteByte(op); err != nil {
				return err
			}
			if _, err := w.Write(data); err != nil {
				return err
			}
		}
	}
	return w.Flush()
}

// ReadDeltaPack decodes one complete pack and rejects unknown formats and
// trailing bytes. Stage downloaded bytes and verify the manifest's pack SHA-256
// before calling ReadDeltaPack. It holds the decoded changes in memory and
// grows storage only as it reads complete records.
func ReadDeltaPack(src io.Reader) (*DeltaPack, error) {
	r := bufio.NewReader(src)
	var h deltaHeader
	if err := binary.Read(r, order, &h); err != nil {
		return nil, err
	}
	if string(h.Magic[:]) != deltaMagic || h.Version != deltaVersion || h.Format != FormatVersion || h.Kind != contentKind || h.Key != KeyVersion {
		return nil, errors.New("unsupported delta pack header")
	}
	p, err := NewDeltaPack(h.From, h.Digest)
	if err != nil {
		return nil, err
	}
	if h.Steps > math.MaxUint64-h.From {
		return nil, errors.New("delta revision overflow")
	}
	for range h.Steps {
		var header deltaStepHeader
		if err := binary.Read(r, order, &header); err != nil {
			return nil, err
		}
		if header.Revision != p.Revision()+1 || header.Changes == 0 {
			return nil, errors.New("invalid delta revision or empty step")
		}
		step := deltaStep{started: header.Started, digest: header.Digest}
		for range header.Changes {
			change, err := readDeltaChange(r)
			if err != nil {
				return nil, err
			}
			if n := len(step.changes); n > 0 && bytes.Compare(step.changes[n-1].entry[:sha256.Size], change.entry[:sha256.Size]) >= 0 {
				return nil, errors.New("delta keys are duplicated or out of order")
			}
			step.changes = append(step.changes, change)
		}
		p.steps = append(p.steps, step)
	}
	if err := expectEOF(r); err != nil {
		return nil, err
	}
	return p, nil
}

func readDeltaChange(r *bufio.Reader) (change deltaChange, err error) {
	op, err := r.ReadByte()
	if err != nil {
		return change, err
	}
	data := change.entry[:]
	switch op {
	case deltaSet:
	case deltaRemove:
		change.remove, data = true, data[:sha256.Size]
	default:
		return change, fmt.Errorf("unknown delta operation %d", op)
	}
	_, err = io.ReadFull(r, data)
	return change, err
}

func expectEOF(r *bufio.Reader) error {
	_, err := r.ReadByte()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("unexpected trailing bytes")
}
