# Release

The packages under `release` check the SafeDep tool releases that `pkg.safedep.io` serves, such as
pmg, vet and the SafeDep CLI. They do not check the open source packages that a user of the tools
installs. `pkgtool` in `safedep/packages` uses them to publish a release, and a client uses them to
install one. Both use the same rules, so a file that `pkgtool` publishes is a file that a client
accepts.

| Package | Holds |
| --- | --- |
| `release/schema` | The documents of the release pipeline and their JSON Schemas: the tool manifest, the release record, `products.yaml` and `release.lock` |
| `release/verifier` | The check of a Sigstore bundle, of the tool manifest and of each tool archive |
| `release/sigtest` | A private Sigstore that signs blobs for tests. Only tests import it |

```go
import "github.com/safedep/dry/release/verifier"

tr, err := verifier.FetchTrustedRoot() // the public-good trusted root, through TUF
v := verifier.New(tr)

// The zero policy reads stable at the current time.
m, err := v.VerifyManifest(manifestJSON, bundleJSON, verifier.ManifestPolicy{
	Stored: stored, // the highest serial that this reader saw, or nil
})

archive, err := v.VerifyArtifact(ctx, m, "pmg", m.Tools["pmg"].Version, "linux/amd64", pmgPin, fetcher)
```

## Rules

- The verifier checks offline, from bytes. It fetches only through the `Fetcher` that the caller
  gives. `FetchTrustedRoot`, `FetchTrustedRootWithCacheDir` and `FetchTrustedRootContext` are the
  only calls that use the network on their own. `FetchTrustedRootWithCacheDir` and
  `FetchTrustedRootContext` keep the TUF cache in a folder that the caller names.
- `FetchTrustedRoot` and `FetchTrustedRootWithCacheDir` have no deadline. The default fetcher of
  go-tuf sends each request with no context, through a client with no timeout, so a TUF server
  that stops in the middle of a reply blocks them forever. A program that must not wait forever
  calls `FetchTrustedRootContext(ctx, cacheDir, client)`. Each TUF download uses `ctx`, and the
  error of a fetch that `ctx` stops wraps `context.DeadlineExceeded` or `context.Canceled`. A nil
  `client` is `http.DefaultClient`. It does not change `http.DefaultClient`. The download reads at
  most the length that TUF names for the file and refuses a longer body.
- `FetchTrustedRootContext` tries a TUF download again after a transient failure before the
  response headers: a network error, a 429 or a 5xx other than 501. It tries at most 3 more times,
  with an exponential backoff from 1 second to 8 seconds. After a 429 or a 503 with a
  `Retry-After` header, it waits for that time, up to 8 seconds. Other statuses ignore
  `Retry-After`. The wait ends at once when `ctx` ends. The fetch does not read the body of a
  response that it tries again. A failure while the body is read, another 4xx, an error of `ctx` or
  of TLS, and a file that TUF refuses do not try again.
- On a machine with no network, the fetch fails after the backoff, about 3 to 7 seconds, and not
  at once. A caller that needs a faster error gives `ctx` a shorter deadline. The retry uses `httpretry` of `sigstore/sigstore`, which the default fetcher of
  sigstore-go also uses. It wraps the transport of `client` in a copy and does not change `client`.
- The verifier matches each field of the signing certificate exactly: the Subject Alternative Name,
  the issuer, the Source Repository Identifier, the Source Repository Ref and the Source Repository
  Digest. It uses no regular expression.
- Each transparency log entry of a bundle must carry a Rekor inclusion proof.
- `ManifestPin` is the only identity that signs the tool manifest. It accepts any commit of `main`,
  and the serial of the manifest binds the bytes instead.
- A tool pin names a repository id, a workflow and one ref kind. It names no version. The manifest
  names the commit of each release, and the certificate must name the same commit.
- `VerifyManifest` checks, in this order: the signature, the Rekor inclusion proof, the channel, the
  serial against the stored serial, and the expiry.
- A manifest whose serial equals the stored serial passes only with the same digest.
- An empty `ManifestPolicy.Channel` is `stable`. A reader of `edge` sets `Channel: schema.ChannelEdge`.
  The channel check always runs, so a reader that sets no channel refuses the manifest of `edge`.
- A zero `ManifestPolicy.Now` is the current time. The expiry check always runs unless `AllowExpired`
  is set, and only the resign job sets it.
- Each loader of `schema` checks the document against its JSON Schema first. A field that the schema
  does not name fails the load.
- A change to the JSON Schemas or to the checks changes what every client accepts. Change them in
  `pkgtool` and in the clients together.
