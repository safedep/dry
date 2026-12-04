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

`NewReader(path)` opens one immutable bundle and checks its header once. Call
`reader.Lookup(packageVersion)` for each raw SafeDep package version and check
the error returned by `reader.Close()` when the batch finishes. Lookups can run
concurrently on the same reader. A hit returns the analysis ULID and
`found=true`. A miss returns `found=false` with a nil error. Unusable files
return an error matching `ErrNoFile`. A valid lookup on a closed reader returns
`os.ErrClosed`. An invalid query returns an input error.

The default reader fetches the needed fanout counts and entries at their file
offsets. For many lookups, `NewReader(path, WithCachedFanout())` reads the
256 KiB table once. Entries stay on disk in both modes. The caller verifies
the full file digest when it downloads or accepts the file.

A reader stays on the revision it opened. A service that follows updates from
another process can check the active state periodically. When it opens the new
revision, it must protect reader selection and lookup together so the old
reader can finish serving in-flight lookups before it closes. Release the old
handle before removing its file on Windows.

`LookupFile(path, packageVersion)` is the one-shot form. It opens the supplied
file, performs one lookup, and closes the file. If closing fails after a hit,
it logs the close error and returns the verified analysis ID with `found=true`
and a nil error. On a miss or read failure, the returned error includes the
close failure.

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

## Sync and local state

Give `NewStore(dir)` a directory dedicated to Malysis bundles, such as
`<cache>/malysis-bundle`. Multiple Malysis Stores can share it. Give the policy
cache (`cloud/configsync`) its own directory because both caches own `state.json`.

On startup, the Store opens the file named by local state and checks its header,
content kind, key version, dimensions, and final fanout count. This avoids reading
the entire file before the first lookup. A structurally valid file whose contents
changed on disk can serve lookups until a Sync verifies and repairs it.
The Store starts no goroutine by default. For a long-running process, pass
`WithReaderRefreshInterval(interval)` to poll the local state at an interval chosen by
the caller. For example, a daemon polling every five seconds normally detects an
external publication within five seconds. Lookups see the change after the poll
verifies the SHA-256 and swaps readers. This also applies to the first file
adopted after an empty startup. A failed poll keeps the
last active reader, warns when the cause changes, and retries at the next interval.
Missing state on an empty cache is normal. A metadata-only update keeps the open handle. These polls make no network requests.

Pass an authenticated `MalwareAnalysisServiceClient` to `store.Sync(ctx, client)`.
Sync validates the digest and header of the held bytes before advertising their revision.
A matching base digest reuses the bytes. For a newer revision with a changed digest,
Sync downloads the optional delta pack when its window covers the verified held revision.
It authenticates the downloaded pack against its SHA-256 before decoding it, checks both
revision endpoints, then reconstructs the base in a separate temporary file. Only bytes
matching the manifest's full-base SHA-256 can be published. A fresh install, same-revision
repair, or update outside the window downloads the full base directly. If the pack is
unavailable, unsupported, or fails verification, Sync tries the full base. If that fails
too, the old reader and state stay available. A lower revision cannot replace a verified
newer one.

The full base download checks the header, size, and SHA-256. Its size limit defaults
to 1 GiB. Pass `WithMaxBaseDownloadBytes(n)` to set another positive limit in bytes.
Sync rejects a full-base download whose header declares a larger file before writing any
bundle bytes. This option applies only to full-base downloads. Sync stops a delta pack
download that is larger than the held base, because such a pack costs more than the full
base. Sync then downloads the full base. The caller’s deadline
covers the lock wait, manifest requests, object downloads, and delta reconstruction,
including a retry. If the caller supplies no deadline, Sync sets one 30 minutes from the start.
Transport failures report the destination host and available DNS,
connection or TLS diagnostics without recording the signed URL. If a base or pack URL
expires, Sync requests a fresh manifest once. A second expired pack URL falls back to
the base from the refreshed manifest. It keeps URLs out of state and sends the API credential only on the RPC.
`ErrNotEntitled` identifies a plan exclusion and `ErrUpgradeRequired` identifies an
unsupported reader. Other RPC failures preserve their gRPC status.

`State()` reports whether a reader is available, its published revision, and the time of
the exported data. `Lookup` returns that same snapshot's state with the verdict. Compare
`Generation` for equality when reusing a decision. This token is local to a Store and
changes on first install, a new revision, and same-revision byte replacement or repair.
Refreshing only the publication time preserves it. Call `Close` to stop and join polling
and close the reader after pending lookups complete.

Writers sharing a directory serialize through `sync.lock`. Data files use the lowercase
hex SHA-256 as their names. The Store also owns temporary names beginning with
`.bundle-`, `.state-`, and `.retired-`. Sync writes the file before replacing versioned `state.json`
in the same directory. An interrupted sync can leave an unused file. A later successful
sync reclaims it. A failed refresh preserves the last working reader.

On systems that support syncing a directory, the first sync flushes each new cache
directory’s entry in its parent before publishing. It assumes an existing cache ancestor
has been durably provisioned. If two processes create the directory tree for the first
time, one can observe a directory before its creator finishes that flush. A host power
loss in that interval can lose the first cache. Provision the cache root before starting
concurrent publishers when the first publication must survive that case. Later
publications use the existing cache and the usual atomic file and state replacements.

## Delta packs

A delta pack carries the ordered changes for one bundle format, content kind, and key
version. It has its own binary format version. The manifest always identifies the newest
complete base. Its optional pack descriptor gives the starting revision, the pack SHA-256,
and a signed download URL. This section describes the codec used by exporters and clients.

For the first publication, or when previous history is unavailable, create an empty pack
with `NewDeltaPack(revision, baseSHA256)`. For each changed base, call
`pack.Append(nextRevision, exportStartedAt, previousBase, nextBase)`. Both inputs are
complete files in the canonical layout emitted by `Writer`. Append scans the sorted files
and records additions, analysis-ID replacements, and withdrawals. It checks the previous
base digest before extending the pack. An unchanged publication reuses the previous pack.
Call `pack.TrimBefore(cutoff)` with the exporter’s retention cutoff (seven days by default),
then `pack.Write(dst)`. The cutoff uses the same millisecond precision as the recorded
start times. The exporter publishes the resulting pack digest and `pack.FromRevision()`.

On download, stage the pack and verify its SHA-256 against the descriptor before calling
`ReadDeltaPack`. The decoder keeps the actual changes in memory. Compare
`pack.FromRevision()` and `pack.Revision()` with the manifest's starting and target revisions.
For a covered revision, call `pack.Apply(dst, heldRevision, heldFile, manifestBaseSHA256)`
with an immutable `io.ReaderAt` source and a separate temporary destination. Apply counts the
result and verifies the held file on the first pass, then streams the canonical full file
and checks its digest on the second. It uses memory for the fanout tables and changed keys.
Publish the destination only after success. A client with unusable history, an unsupported
layout, or a failed verification discards the temporary output and uses the full base.

### Delta format version 1

All integers use big-endian order. Each fixed-size header below lists fields in wire order.

| Record | Fields |
| --- | --- |
| Pack header (64 bytes) | Magic `SDEPDELT` (8 bytes), pack version, base format, content kind and key version (four uint16s), starting revision (uint64), starting base SHA-256 (32 bytes), step count (uint64) |
| Step header (56 bytes) | Revision (uint64), export start in Unix milliseconds (int64), full base SHA-256 at this revision (32 bytes), operation count (uint64) |
| Set (49 bytes) | Tag 1 (one byte), canonical key (32 bytes), analysis ULID (16 bytes) |
| Remove (33 bytes) | Tag 2 (one byte), canonical key (32 bytes) |

A pack starts at a positive revision and contains zero or more consecutive steps.
Each step has at least one operation. Operations are strictly ordered by key within a
step. A set replaces the current value and a removal drops the key if present. The
last operation for a key across the applied steps determines its final value. Readers
reject unknown tags, truncated records, duplicate or unordered keys, and trailing bytes.
