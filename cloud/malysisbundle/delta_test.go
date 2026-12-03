package malysisbundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"math"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

// Changes include a withdrawal, a replacement and a later re-addition of the
// same key. The final revision deliberately reproduces an older full base.
func deltaBases(t testing.TB) [][]byte {
	t.Helper()
	files := make([][]byte, 0, 4)
	for _, rows := range [][][2]byte{
		{{1, 1}, {2, 2}},
		{{2, 3}, {3, 4}},
		{{1, 5}, {2, 0}},
		{{1, 1}, {2, 2}},
	} {
		var w Writer
		for _, row := range rows {
			w.set([32]byte{row[0]}, ulid.ULID{row[1]})
		}
		files = append(files, encode(t, &w))
	}
	return files
}

func packBytes(t testing.TB, pack *DeltaPack) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, pack.Write(&b))
	return b.Bytes()
}

func TestDeltaRoundTripAndWindow(t *testing.T) {
	files := deltaBases(t)
	now := time.UnixMilli(1700000000123)
	p, err := NewDeltaPack(10, sha256.Sum256(files[0]))
	require.NoError(t, err)
	for i := 1; i < len(files); i++ {
		require.NoError(t, p.Append(10+uint64(i), now.Add(time.Duration(i)*time.Hour), bytes.NewReader(files[i-1]), bytes.NewReader(files[i])))
	}
	wire := packBytes(t, p)
	// Pin the published layout independently of whether our own decoder agrees.
	sum := sha256.Sum256(wire)
	require.Equal(t, "0d3d49d4f5d091a0aac3174c0378385aed0ee1f5e97c8b9b42efb256ebacfe48", hex.EncodeToString(sum[:]))
	p, err = ReadDeltaPack(bytes.NewReader(wire))
	require.NoError(t, err)
	require.Equal(t, wire, packBytes(t, p))
	target := sha256.Sum256(files[3])
	for i := 0; i < 3; i++ {
		var result bytes.Buffer
		require.NoError(t, p.Apply(&result, 10+uint64(i), bytes.NewReader(files[i]), target))
		require.Equal(t, files[3], result.Bytes())
	}
	p.TrimBefore(now.Add(2*time.Hour + 700*time.Microsecond)) // retain the entire cutoff millisecond
	require.EqualValues(t, 11, p.FromRevision())
	require.EqualValues(t, 13, p.Revision())
	var out bytes.Buffer
	require.Error(t, p.Apply(&out, 10, bytes.NewReader(files[0]), target))
	require.NoError(t, p.Apply(&out, 11, bytes.NewReader(files[1]), target))
	require.Equal(t, files[3], out.Bytes())
	p.TrimBefore(now.Add(7 * 24 * time.Hour))
	require.EqualValues(t, 13, p.FromRevision())
	require.EqualValues(t, 13, p.Revision())
	require.Error(t, p.Apply(io.Discard, 13, bytes.NewReader(files[3]), target))
	p, err = ReadDeltaPack(bytes.NewReader(packBytes(t, p)))
	require.NoError(t, err)
	require.NoError(t, p.Append(14, now.Add(8*24*time.Hour), bytes.NewReader(files[3]), bytes.NewReader(files[1])))
	out.Reset()
	require.NoError(t, p.Apply(&out, 13, bytes.NewReader(files[3]), sha256.Sum256(files[1])))
	require.Equal(t, files[1], out.Bytes())
}

func TestDeltaRejectsInvalidBaseAndRevision(t *testing.T) {
	files := deltaBases(t)
	now := time.Now()
	p, err := NewDeltaPack(20, sha256.Sum256(files[0]))
	require.NoError(t, err)
	mutate := func(src []byte, edit func([]byte)) []byte {
		b := bytes.Clone(src)
		edit(b)
		return b
	}
	for _, tc := range []struct {
		name      string
		revision  uint64
		old, next []byte
	}{
		{"wrong predecessor bytes", 21, files[2], files[1]},
		{"unchanged", 21, files[0], files[0]},
		{"revision gap", 22, files[0], files[1]},
		{"stale revision", 20, files[0], files[1]},
		{"truncated next", 21, files[0], files[1][:len(files[1])-1]},
		{"trailing bytes", 21, files[0], append(bytes.Clone(files[1]), 0)},
		{"wrong kind", 21, files[0], mutate(files[1], func(b []byte) { b[13]++ })},
		{"bad fanout", 21, files[0], mutate(files[1], func(b []byte) { order.PutUint32(b[headerSize:], 2) })},
		{"wrong bucket", 21, files[0], mutate(files[1], func(b []byte) { b[headerSize+fanoutSize]++ })},
		{"duplicate key", 21, files[0], mutate(files[1], func(b []byte) {
			entries := b[headerSize+fanoutSize:]
			copy(entries[entrySize:], entries[:sha256.Size])
		})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, p.Append(tc.revision, now, bytes.NewReader(tc.old), bytes.NewReader(tc.next)))
			require.EqualValues(t, 20, p.Revision())
		})
	}
	require.NoError(t, p.Append(21, now, bytes.NewReader(files[0]), bytes.NewReader(files[1])))
	target := sha256.Sum256(files[1])
	var out bytes.Buffer
	require.Error(t, p.Apply(&out, 19, bytes.NewReader(files[0]), target))
	require.Error(t, p.Apply(&out, 22, bytes.NewReader(files[0]), target))
	require.Error(t, p.Apply(&out, 20, bytes.NewReader(files[1]), target))
	require.Error(t, p.Apply(&out, 20, bytes.NewReader(files[0]), [32]byte{}))
	require.Empty(t, out.Bytes())
	// A well-formed pack with a changed analysis ID must fail the final digest check.
	data := packBytes(t, p)
	data[len(data)-1] ^= 1
	bad, err := ReadDeltaPack(bytes.NewReader(data))
	require.NoError(t, err)
	require.ErrorContains(t, bad.Apply(&out, 20, bytes.NewReader(files[0]), target), "reconstructed base SHA-256")
	require.NotEqual(t, files[1], out.Bytes())
	fail := deltaFailWriter{}
	require.ErrorIs(t, p.Apply(fail, 20, bytes.NewReader(files[0]), target), io.ErrClosedPipe)
	require.ErrorIs(t, p.Write(fail), io.ErrClosedPipe)
}

type deltaFailWriter struct{}

func (deltaFailWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDeltaWireValidation(t *testing.T) {
	files := deltaBases(t)
	p, err := NewDeltaPack(3, sha256.Sum256(files[0]))
	require.NoError(t, err)
	require.NoError(t, p.Append(4, time.Unix(10, 0), bytes.NewReader(files[0]), bytes.NewReader(files[1])))
	data := packBytes(t, p)
	const firstOp = 64 + 56
	for _, tc := range []struct {
		name string
		edit func([]byte)
	}{
		{"magic", func(b []byte) { b[0]++ }},
		{"pack version", func(b []byte) { b[9]++ }},
		{"base format", func(b []byte) { b[11]++ }},
		{"kind", func(b []byte) { b[13]++ }},
		{"key version", func(b []byte) { b[15]++ }},
		{"zero start", func(b []byte) { clear(b[16:24]) }},
		{"revision overflow", func(b []byte) { order.PutUint64(b[56:], math.MaxUint64) }},
		{"step gap", func(b []byte) { b[71]++ }},
		{"empty step", func(b []byte) { clear(b[112:120]) }},
		{"untrusted count", func(b []byte) { order.PutUint64(b[112:], math.MaxUint64) }},
		{"operation", func(b []byte) { b[firstOp] = 99 }},
		{"duplicate key", func(b []byte) { b[firstOp+33+1] = b[firstOp+1] }},
		{"unsorted key", func(b []byte) { b[firstOp+33+1] = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := bytes.Clone(data)
			tc.edit(b)
			_, err := ReadDeltaPack(bytes.NewReader(b))
			require.Error(t, err)
		})
	}
	for n := range len(data) {
		_, err := ReadDeltaPack(bytes.NewReader(data[:n]))
		require.Error(t, err, "length %d", n)
	}
	_, err = ReadDeltaPack(bytes.NewReader(append(bytes.Clone(data), 0)))
	require.Error(t, err)
	_, err = ReadDeltaPack(io.MultiReader(bytes.NewReader(data), deltaFailReader{}))
	require.ErrorIs(t, err, io.ErrClosedPipe)
	_, err = NewDeltaPack(0, [32]byte{})
	require.Error(t, err)
}

type deltaFailReader struct{}

func (deltaFailReader) Read([]byte) (int, error) { return 0, io.ErrClosedPipe }

func FuzzReadDeltaPack(f *testing.F) {
	files := deltaBases(f)
	p, err := NewDeltaPack(1, sha256.Sum256(files[0]))
	require.NoError(f, err)
	f.Add(packBytes(f, p))
	require.NoError(f, p.Append(2, time.Unix(10, 0), bytes.NewReader(files[0]), bytes.NewReader(files[1])))
	f.Add(packBytes(f, p))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := ReadDeltaPack(bytes.NewReader(data))
		if err != nil {
			return
		}
		require.Equal(t, data, packBytes(t, p))
	})
}

func BenchmarkDeltaPack(b *testing.B) {
	const entries = 300_000
	var w Writer
	for i := range entries {
		var raw [8]byte
		binary.BigEndian.PutUint64(raw[:], uint64(i))
		w.set(sha256.Sum256(raw[:]), ulid.ULID{1})
	}
	old := encode(b, &w)
	// Exactly 100 replacements, 100 withdrawals, and 100 additions.
	for i := range 100 {
		var raw [8]byte
		binary.BigEndian.PutUint64(raw[:], uint64(i))
		w.set(sha256.Sum256(raw[:]), ulid.ULID{2})
		binary.BigEndian.PutUint64(raw[:], uint64(i+100))
		delete(w.entries, sha256.Sum256(raw[:]))
		binary.BigEndian.PutUint64(raw[:], uint64(entries+i))
		w.set(sha256.Sum256(raw[:]), ulid.ULID{2})
	}
	next := encode(b, &w)
	from, target := sha256.Sum256(old), sha256.Sum256(next)
	started := time.Unix(10, 0)
	p, err := NewDeltaPack(1, from)
	require.NoError(b, err)
	require.NoError(b, p.Append(2, started, bytes.NewReader(old), bytes.NewReader(next)))
	packSize := len(packBytes(b, p))
	b.Run("Append", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			p, err := NewDeltaPack(1, from)
			require.NoError(b, err)
			require.NoError(b, p.Append(2, started, bytes.NewReader(old), bytes.NewReader(next)))
		}
		b.ReportMetric(float64(packSize), "pack-bytes")
	})
	b.Run("Apply", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			require.NoError(b, p.Apply(io.Discard, 1, bytes.NewReader(old), target))
		}
		b.ReportMetric(float64(len(next)), "base-bytes")
	})
}

func TestDeltaEmptyBasesAndIndependentReads(t *testing.T) {
	empty := encode(t, &Writer{})
	full := deltaBases(t)[0]
	started := time.Unix(10, 0)
	for _, tc := range []struct {
		name         string
		base, target []byte
	}{
		{"from empty", empty, full},
		{"to empty", full, empty},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewDeltaPack(5, sha256.Sum256(tc.base))
			require.NoError(t, err)
			require.NoError(t, p.Append(6, started, bytes.NewReader(tc.base), bytes.NewReader(tc.target)))
			f, err := os.Open(storeFile(t, tc.base))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, f.Close()) })
			_, err = f.Seek(7, io.SeekStart)
			require.NoError(t, err)
			for i := range 3 {
				t.Run(strconv.Itoa(i), func(t *testing.T) {
					t.Parallel()
					var out bytes.Buffer
					require.NoError(t, p.Apply(&out, 5, f, sha256.Sum256(tc.target)))
					require.Equal(t, tc.target, out.Bytes())
					pos, err := f.Seek(0, io.SeekCurrent)
					require.NoError(t, err)
					require.EqualValues(t, 7, pos)
				})
			}
		})
	}
}
