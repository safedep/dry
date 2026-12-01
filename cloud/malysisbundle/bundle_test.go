package malysisbundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/oklog/ulid/v2"
	"github.com/safedep/dry/api/pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	npm    = packagev1.Ecosystem_ECOSYSTEM_NPM
	pypi   = packagev1.Ecosystem_ECOSYSTEM_PYPI
	golang = packagev1.Ecosystem_ECOSYSTEM_GO
)

func version(eco packagev1.Ecosystem, name, ver string) *packagev1.PackageVersion {
	return &packagev1.PackageVersion{Package: &packagev1.Package{Ecosystem: eco, Name: name}, Version: ver}
}

func encode(t testing.TB, writer *Writer) []byte {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, writer.Write(&out))
	return out.Bytes()
}

func storeFile(t testing.TB, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bundle")
	require.NoError(t, os.WriteFile(path, data, 0600))
	return path
}

func TestFileFormat(t *testing.T) {
	pv := version(npm, "demo", "1.0")
	var w, reversed Writer
	pkgID, verID := ulid.ULID{15: 1}, ulid.ULID{15: 2}
	require.NoError(t, w.SetPackage(pv.Package, pkgID))
	require.NoError(t, w.SetVersion(pv, verID))
	require.NoError(t, reversed.SetVersion(pv, verID))
	require.NoError(t, reversed.SetPackage(pv.Package, pkgID))
	data := encode(t, &w)
	require.Equal(t, data, encode(t, &reversed))
	assert.Len(t, data, 24+65536*4+2*48)
	digest := sha256.Sum256(data)
	assert.Equal(t, "1391602d92f379d0c956cdc74b3a71ceda1ca503b84250ca63dc80d71ebd69f8", hex.EncodeToString(digest[:]))
}

func TestKeyVersionTracksRegistryRules(t *testing.T) {
	// These are the api/pb fold versions used by key version 1. A change
	// requires a new bundle key version so old readers cannot silently miss.
	require.Equal(t, 1, KeyVersion)
	versions := map[packagev1.Ecosystem]int{
		pypi: 1, packagev1.Ecosystem_ECOSYSTEM_CARGO: 1, packagev1.Ecosystem_ECOSYSTEM_NUGET: 1,
		packagev1.Ecosystem_ECOSYSTEM_PACKAGIST: 1, packagev1.Ecosystem_ECOSYSTEM_GOOGLE_CHROME_BROWSER_EXTENSION: 1,
		packagev1.Ecosystem_ECOSYSTEM_GITHUB_REPOSITORY: 1, packagev1.Ecosystem_ECOSYSTEM_GITHUB_ACTIONS: 1,
		packagev1.Ecosystem_ECOSYSTEM_BITBUCKET_REPOSITORY: 1, packagev1.Ecosystem_ECOSYSTEM_GITLAB_REPOSITORY: 1,
		packagev1.Ecosystem_ECOSYSTEM_HUGGINGFACE: 1,
	}
	for n := range packagev1.Ecosystem_name {
		eco := packagev1.Ecosystem(n)
		assert.Equal(t, versions[eco], pb.IdentityRuleVersion(eco), eco.String())
	}
}

func TestLookupScopesAndIdentity(t *testing.T) {
	pkgID, verID := ulid.ULID{1}, ulid.ULID{2}
	var w Writer
	require.NoError(t, w.SetPackage(version(pypi, "Foo_Bar", "").Package, pkgID))
	require.NoError(t, w.SetVersion(version(pypi, "foo.bar", "0.0.0"), ulid.ULID{3}))
	// The producer selected verID as the winner across these aliases.
	require.NoError(t, w.SetVersion(version(pypi, "FOO--BAR", "0.0"), verID))
	require.NoError(t, w.SetVersion(version(pypi, "zero", "0.0.0"), verID))
	require.NoError(t, w.SetPackage(version(npm, "JSONStream", "").Package, pkgID))
	require.NoError(t, w.SetPackage(version(golang, "example.com/Org/Module", "").Package, pkgID))
	require.NoError(t, w.SetVersion(version(golang, "example.com/org/module", "v2"), verID))
	require.NoError(t, w.SetPackage(version(golang, "example.com/org/lower", "").Package, pkgID))
	assert.Len(t, w.entries, 7)
	path := storeFile(t, encode(t, &w))

	for _, tt := range []struct {
		label string
		pv    *packagev1.PackageVersion
		want  ulid.ULID
	}{
		{"canonical exact wins", version(pypi, "FOO-BAR", "0"), verID},
		{"wildcard", version(pypi, "Foo.bar", "1"), pkgID},
		{"no wildcard from normalized zero", version(pypi, "zero", "1"), ulid.ULID{}},
		{"normalized zero", version(pypi, "Zero", "0"), verID},
		{"npm exact case", version(npm, "JSONStream", "1"), pkgID},
		{"npm different case", version(npm, "jsonstream", "1"), ulid.ULID{}},
		{"ecosystem differs", version(pypi, "JSONStream", "1"), ulid.ULID{}},
		{"Go lower exact wins over raw package", version(golang, "example.com/Org/Module", "v2"), verID},
		{"Go mixed spelling as stored", version(golang, "example.com/Org/Module", "v1"), pkgID},
		{"Go mixed spelling only matches as stored", version(golang, "example.com/ORG/MODULE", "v1"), ulid.ULID{}},
		{"Go lower package", version(golang, "example.com/ORG/Lower", "v1"), pkgID},
	} {
		t.Run(tt.label, func(t *testing.T) {
			got, found, err := LookupFile(path, tt.pv)
			require.NoError(t, err)
			assert.Equal(t, tt.want != (ulid.ULID{}), found)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReaderLifetime(t *testing.T) {
	pv := version(npm, "demo", "1")
	var w Writer
	id := ulid.ULID{1}
	require.NoError(t, w.SetVersion(pv, id))
	path := storeFile(t, encode(t, &w))

	for _, tc := range []struct {
		name string
		opts []ReaderOption
	}{
		{"on-disk fanout", nil},
		{"cached fanout", []ReaderOption{WithCachedFanout()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := NewReader(path, tc.opts...)
			require.NoError(t, err)

			for range 2 {
				got, found, err := r.Lookup(pv)
				require.NoError(t, err)
				assert.True(t, found)
				assert.Equal(t, id, got)
				_, found, err = r.Lookup(version(npm, "other", "1"))
				require.NoError(t, err)
				assert.False(t, found)
			}
			require.NoError(t, r.Close())
			_, found, err := r.Lookup(pv)
			assert.False(t, found)
			assert.ErrorIs(t, err, os.ErrClosed)
			assert.NotErrorIs(t, err, ErrNoFile)
			assert.ErrorIs(t, r.Close(), os.ErrClosed)
		})
	}
}

func TestReaderConcurrentLookupsAndClose(t *testing.T) {
	query := version(npm, "demo", "1")
	id := ulid.ULID{1}
	var w Writer
	require.NoError(t, w.SetPackage(query.Package, id))
	r, err := NewReader(storeFile(t, encode(t, &w)), WithCachedFanout())
	require.NoError(t, err)

	const workers = 8
	var ready, done sync.WaitGroup
	ready.Add(workers)
	start := make(chan struct{})
	for range workers {
		done.Go(func() {
			got, hit, err := r.Lookup(query)
			assert.NoError(t, err)
			assert.True(t, hit)
			assert.Equal(t, id, got)
			ready.Done()
			<-start
			got, hit, err = r.Lookup(query)
			if errors.Is(err, os.ErrClosed) {
				assert.False(t, hit)
				assert.NotErrorIs(t, err, ErrNoFile)
				return
			}
			assert.NoError(t, err)
			assert.True(t, hit)
			assert.Equal(t, id, got)
		})
	}
	ready.Wait()
	close(start)
	assert.NoError(t, r.Close())
	done.Wait()
}

func TestReaderCloseReturnsFileError(t *testing.T) {
	var w Writer
	r, err := NewReader(storeFile(t, encode(t, &w)))
	require.NoError(t, err)
	require.NoError(t, r.file.Close())
	var pathErr *os.PathError
	err = r.Close()
	assert.ErrorAs(t, err, &pathErr)
	assert.ErrorIs(t, err, os.ErrClosed)
}

func TestLookupAndCloseOnCloseError(t *testing.T) {
	query := version(npm, "demo", "1")
	id := ulid.ULID{1}
	var w Writer
	require.NoError(t, w.SetVersion(query, id))
	data := encode(t, &w)
	path := storeFile(t, data)

	for _, tc := range []struct {
		name string
		pv   *packagev1.PackageVersion
		hit  bool
	}{
		{"hit", query, true},
		{"miss", version(npm, "other", "1"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identity, err := versionIdentity(tc.pv)
			require.NoError(t, err)
			r, err := NewReader(path)
			require.NoError(t, err)
			// Keep reads working while forcing Close to report an OS error.
			require.NoError(t, r.file.Close())
			r.index, err = readIndex(bytes.NewReader(data), int64(len(data)))
			require.NoError(t, err)

			got, found, err := r.lookupAndClose(identity)
			assert.Equal(t, tc.hit, found)
			if tc.hit {
				require.NoError(t, err)
				assert.Equal(t, id, got)
			} else {
				assert.ErrorIs(t, err, os.ErrClosed)
				assert.ErrorIs(t, err, ErrNoFile)
				assert.Zero(t, got)
			}
		})
	}
}

func TestEmptyAndInvalidInputs(t *testing.T) {
	var w Writer
	query := version(npm, "demo", "1")
	path := storeFile(t, encode(t, &w))
	_, found, err := LookupFile(path, query)
	require.NoError(t, err)
	assert.False(t, found)
	_, _, err = LookupFile(path+"-missing", query)
	require.ErrorIs(t, err, ErrNoFile)
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, _, err = LookupFile(path+"-missing", nil)
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrNoFile)
	for _, pv := range []*packagev1.PackageVersion{nil, {}, version(npm, "", "1"), version(npm, "x", ""), version(npm, "x\x00y", "1"), version(npm, "x", "y\x001")} {
		assert.Error(t, w.SetVersion(pv, ulid.ULID{}))
		_, _, err = LookupFile(path, pv)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNoFile)
	}
	assert.Error(t, w.SetPackage(nil, ulid.ULID{}))
}

func TestMalformedOrUnsupportedFile(t *testing.T) {
	pv := version(npm, "demo", "1.0")
	var w Writer
	require.NoError(t, w.SetVersion(pv, ulid.ULID{1}))
	valid := encode(t, &w)
	for _, tt := range []struct {
		name string
		edit func([]byte) []byte
	}{
		{"wrong magic", func(b []byte) []byte { b[0] ^= 1; return b }},
		{"unsupported format", func(b []byte) []byte { b[9]++; return b }},
		{"wrong content kind", func(b []byte) []byte { b[13]++; return b }},
		{"unsupported key version", func(b []byte) []byte { b[15]++; return b }},
		{"short header", func(b []byte) []byte { return b[:12] }},
		{"undersized header", func(b []byte) []byte { b[11]--; return b }},
		{"undersized entry", func(b []byte) []byte { b[19]--; return b }},
		{"truncated entry", func(b []byte) []byte { return b[:len(b)-1] }},
		{"trailing bytes", func(b []byte) []byte { return append(b, 0) }},
		{"overflowing dimensions", func(b []byte) []byte {
			for i := 16; i < 24; i++ {
				b[i] = 255
			}
			return b
		}},
		{"wrong total", func(b []byte) []byte { b[headerSize+fanoutSize-1]++; return b }},
		{"invalid bucket", func(b []byte) []byte {
			key := entryKey(npm, "demo", "1.0")
			pos := headerSize + int(order.Uint16(key[:2]))*4
			order.PutUint32(b[pos:], 2)
			return b
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := storeFile(t, tt.edit(bytes.Clone(valid)))
			_, found, err := LookupFile(path, pv)
			assert.False(t, found)
			assert.ErrorIs(t, err, ErrNoFile)
		})
	}
}

func TestAdditiveExtensions(t *testing.T) {
	var w Writer
	wide, exact := ulid.ULID{1}, ulid.ULID{2}
	pv := version(npm, "demo", "1.0")
	require.NoError(t, w.SetPackage(pv.Package, wide))
	require.NoError(t, w.SetVersion(pv, exact))
	data := encode(t, &w)
	for _, padding := range []int{4, 5000} {
		header := bytes.Clone(data[:headerSize])
		order.PutUint16(header[10:], headerSize+8)
		order.PutUint32(header[16:], uint32(entrySize+padding))
		out := append(header, make([]byte, 8)...)
		out = append(out, data[headerSize:headerSize+fanoutSize]...)
		rows := data[headerSize+fanoutSize:]
		for len(rows) > 0 {
			out = append(out, rows[:entrySize]...)
			out = append(out, bytes.Repeat([]byte{255}, padding)...)
			rows = rows[entrySize:]
		}
		path := storeFile(t, out)
		for ver, want := range map[string]ulid.ULID{"1.0": exact, "new": wide} {
			got, found, err := LookupFile(path, version(npm, "demo", ver))
			require.NoError(t, err)
			assert.True(t, found)
			assert.Equal(t, want, got)
		}
	}
}

type measuredReader struct {
	*bytes.Reader
	largest int
	reads   int
}

func (r *measuredReader) ReadAt(p []byte, off int64) (int, error) {
	r.largest = max(r.largest, len(p))
	r.reads++
	return r.Reader.ReadAt(p, off)
}

func TestBoundedReadsAndPrefixEdges(t *testing.T) {
	var w Writer
	for _, prefix := range []uint16{0, 0xffff} {
		for i := range 1000 {
			var key [sha256.Size]byte
			order.PutUint16(key[:], prefix)
			order.PutUint32(key[28:], uint32(i))
			w.set(key, ulid.ULID{byte(i)})
		}
	}
	data := encode(t, &w)
	file := &measuredReader{Reader: bytes.NewReader(data)}
	idx, err := readIndex(file, int64(len(data)))
	require.NoError(t, err)
	for _, prefix := range []uint16{0, 0xffff} {
		for _, n := range []uint32{0, 34, 512, 999, 1001} {
			var key [sha256.Size]byte
			order.PutUint16(key[:], prefix)
			order.PutUint32(key[28:], n)
			file.reads = 0
			id, found, err := idx.probe(key)
			require.NoError(t, err)
			assert.Equal(t, n < 1000, found)
			if found {
				assert.Equal(t, ulid.ULID{byte(n)}, id)
			}
			assert.LessOrEqual(t, file.reads, 11)
			assert.LessOrEqual(t, file.largest, entrySize)
		}
	}
}

type failWriter struct{ err error }

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }

func TestWriteFailure(t *testing.T) {
	var w Writer
	assert.ErrorIs(t, w.Write(failWriter{io.ErrClosedPipe}), io.ErrClosedPipe)
	var maxOneByte failAfterHeader
	require.NoError(t, w.SetVersion(version(npm, "demo", "1"), ulid.ULID{1}))
	assert.ErrorIs(t, w.Write(&maxOneByte), io.ErrShortWrite)
}

type failAfterHeader struct{ writes int }

func (w *failAfterHeader) Write(data []byte) (int, error) {
	w.writes++
	if w.writes > 1 {
		return 1, nil
	}
	return len(data), nil
}
