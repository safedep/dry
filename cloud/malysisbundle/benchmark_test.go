package malysisbundle

import (
	"flag"
	"strconv"
	"testing"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

var benchmarkEntries = flag.Int("bundle-bench-entries", 300_000, "number of synthetic entries in the lookup benchmark")

func BenchmarkLookupFile(b *testing.B) {
	const samples = 1024
	require.GreaterOrEqual(b, *benchmarkEntries, samples*2)
	var w Writer
	for i := range *benchmarkEntries {
		pv := version(npm, "synthetic-"+strconv.Itoa(i), "1.0")
		if i%2 == 0 {
			require.NoError(b, w.SetVersion(pv, ulid.ULID{1}))
		} else {
			require.NoError(b, w.SetPackage(pv.Package, ulid.ULID{2}))
		}
	}
	path := storeFile(b, encode(b, &w))
	for _, tc := range []struct {
		name    string
		query   func(i int) *packagev1.PackageVersion
		wantHit bool
	}{
		{"Exact", func(i int) *packagev1.PackageVersion { return version(npm, "synthetic-"+strconv.Itoa(i*2), "1.0") }, true},
		{"Package", func(i int) *packagev1.PackageVersion { return version(npm, "synthetic-"+strconv.Itoa(i*2+1), "2.0") }, true},
		{"Miss", func(i int) *packagev1.PackageVersion { return version(npm, "absent-"+strconv.Itoa(i), "1.0") }, false},
		{"GoMiss", func(i int) *packagev1.PackageVersion {
			return version(golang, "example.com/Org/absent-"+strconv.Itoa(i), "v2")
		}, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var queries [samples]*packagev1.PackageVersion
			for i := range queries {
				queries[i] = tc.query(i)
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				_, hit, err := LookupFile(path, queries[i%samples])
				if err != nil || hit != tc.wantHit {
					b.Fatalf("hit = %t, err = %v", hit, err)
				}
				i++
			}
		})
	}
}
