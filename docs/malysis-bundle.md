# Malysis bundle

The `cloud/malysisbundle` package writes a deterministic file of malicious package verdicts.
Each entry identifies a package or one release and carries the binary ULID of its analysis.
The caller owns the path and the policy decision.

## Write and read

The zero value of `Writer` accepts a package-wide verdict through `SetPackage` and an exact
release through `SetVersion`. Both take raw SafeDep protobuf messages and a `ulid.ULID`.
Select the scope from the source record before normalizing a version. For example, an exact
PyPI release spelled `0.0.0` folds to `0` and remains exact. When several records have the
same canonical key, the writer retains the last ID set. The producer chooses that ID according
to the rules of its source. Call `Write` to serialize the selected verdicts in key order.

`LookupFile(path, packageVersion)` takes the raw message used for a package analysis query.
A hit returns the analysis ID and `found=true`. A miss returns `found=false` with a nil error.
Missing, unreadable, malformed, or incompatible files return an error matching `ErrNoFile`.
An invalid query returns a separate input error. A lookup opens and closes the file and reads
only the index and entries needed for the request. The caller verifies the full file digest
when it downloads or accepts a file.

## Binary layout

Integers use big-endian byte order. The fixed header prefix occupies 24 bytes.

| Offset | Size in bytes | Field | Initial value |
| --- | --- | --- | --- |
| 0 | 8 | Magic | ASCII `SDEPBNDL` |
| 8 | 2 | Format version | 1 |
| 10 | 2 | Header size | 24 |
| 12 | 2 | Content kind | 1 for verdicts on packages and releases |
| 14 | 2 | Key version | 1 |
| 16 | 4 | Entry size | 48 |
| 20 | 4 | Entry count | Number of distinct keys |

The header size locates the fanout table. It has 65,536 unsigned 32-bit counts. Count `i` is
the number of entries whose first two key bytes, read as an unsigned big-endian integer, are
at most `i`. Entries follow the table in ascending key order. Each starts with the full
32-byte SHA-256 key and a 16-byte analysis ULID. Header and entry sizes let readers skip
additive extensions. Only format version 1, content kind 1, and key version 1 are readable.
Changing the binary layout incompatibly raises the format version. Changing the hash inputs
or a registry identity rule raises the key version.

Hash the decimal ecosystem number, a zero byte, the canonical name, a zero byte, and the
canonical version (empty for a whole package). Use the identity rules in `api/pb`. A Go
lookup tries the name as supplied and its lower-case spelling, checking both for exact
releases before package-wide verdicts. The writer keeps the stored Go spelling. An exact
release hit supplies the report ID when both scopes match.

For a warm-cache local lookup benchmark with synthetic data, run
`go test ./cloud/malysisbundle -run '^$' -bench BenchmarkLookupFile -benchmem`.
Use `-args -bundle-bench-entries=N` to choose the number of entries.
