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
  gives. `FetchTrustedRoot` and `FetchTrustedRootWithCacheDir` are the only calls that use the network
  on their own. `FetchTrustedRootWithCacheDir` keeps the TUF cache in a folder that the caller names.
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
