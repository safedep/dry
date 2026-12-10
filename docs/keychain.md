# Keychain

Cross-platform secret storage for SafeDep CLI applications. Uses OS-native keychains (macOS Keychain, Linux Secret Service) with an optional insecure file-based fallback.

## Usage

```go
import "github.com/safedep/dry/keychain"

kc, err := keychain.New(keychain.Config{
    AppName: "vet",
})
if err != nil {
    log.Fatal(err)
}
defer kc.Close()

// Store a secret
err = kc.Set(ctx, "api-token", &keychain.Secret{Value: "sk-abc123"})

// Retrieve a secret
secret, err := kc.Get(ctx, "api-token")
if errors.Is(err, keychain.ErrNotFound) {
    // not stored yet
}

// Delete a secret
err = kc.Delete(ctx, "api-token")
```

## Insecure File Fallback

For environments without an OS keychain (CI, containers, headless servers), enable the plaintext file fallback:

```go
kc, err := keychain.New(keychain.Config{
    AppName:              "vet",
    InsecureFileFallback: true,
})
```

The file provider stores secrets in the per-user state directory:

| Platform | Default path |
|----------|--------------|
| Linux, macOS | `$XDG_STATE_HOME/<AppName>/creds.json`, default `~/.local/state/<AppName>/creds.json` |
| Windows | `%LOCALAPPDATA%\<AppName>\creds.json` |

An absolute `XDG_STATE_HOME` wins on every platform. A relative value is ignored.

A file that does not parse, or that holds a null secret such as
`{"version":1,"secrets":{"default/api_key":null}}`, is an error for `Get`, `Set` and `Delete`. The
error starts with `keychain: failed to parse credential file` and is not `ErrNotFound`. The error
names the file. For a file that does not parse, it gives the byte of the fault and tells the user
to remove the file and log in again. It never quotes the content, because the file holds the API
key. For a null secret, the error tells the user to remove the entry or the file and log in again.
It does not name the key, because a person can paste an API key as a key of the file. The provider
does not change the file.

Earlier releases used `$XDG_CONFIG_HOME/<AppName>/creds.json`, default
`~/.config/<AppName>/creds.json`, on Linux and `~/Library/Application Support/<AppName>/creds.json`
on macOS. On Windows the old and new paths are
the same, unless an absolute `XDG_STATE_HOME` is set.

When the old and new paths differ, a file at the old path moves to the new path on first use:

- The move never replaces a file at the new path.
- If both files exist, the provider uses the new file and logs a warning that names the old one.
- If the old file changes during the move, the provider keeps it and logs a warning.
- If the move fails, the provider uses the old path.
- If another user owns the old file, for example when root runs with sudo and keeps `HOME`, the
  provider uses the old path and does not move the file.
- If the state directory cannot be resolved, for example with `XDG_CONFIG_HOME` set and `HOME`
  unset, the provider uses the old path.

Override the path with `FilePath`:

```go
kc, err := keychain.New(keychain.Config{
    AppName:              "vet",
    InsecureFileFallback: true,
    FilePath:             "/custom/path/creds.json",
})
```

A warning is logged when `New` falls back to the file provider.

To use only the file, set `InsecureFileOnly`. `New` then never opens the OS keychain:

```go
kc, err := keychain.New(keychain.Config{
    AppName:          "safedep",
    InsecureFileOnly: true,
})
```

Use it when the secrets are known to be in the file. `New` then logs the path at debug level, not
as a warning, because the user chose the file. With `InsecureFileFallback`, a machine that
gets an OS keychain later, for example when a desktop session starts a D-Bus session bus, reads the
empty OS keychain and misses the secrets in the file.

## Platform Support

| Platform | Backend |
|----------|---------|
| macOS | Keychain (`/usr/bin/security`) |
| Linux | Secret Service (GNOME Keyring via D-Bus) |
| Windows | Windows Credential Manager |
| Others | File fallback only |

On Linux the OS keychain needs a D-Bus session bus that already runs. `New` finds it with the bus
discovery of godbus: `DBUS_SESSION_BUS_ADDRESS`, then `/run/user/<uid>/bus`, then
`/run/user/<uid>/dbus-session`. Without one, `New` treats the OS keychain as unavailable and uses
the file fallback when it is on. It does not start a bus. `dbus-launch` starts a daemon that
outlives the process, so a tool that runs many times on a headless host would leak one daemon each
time. A headless host that had a keyring only because each process started its own bus now uses
the file fallback.

## Cloud Credential Store & Resolver

The `cloud` package provides a keychain-backed credential store and resolver for SafeDep Cloud. Configure once, use across all SafeDep tools.

```go
import "github.com/safedep/dry/cloud"

// Store credentials (e.g. during login)
store, err := cloud.NewKeychainCredentialStore()
if err != nil {
    return err
}
defer store.Close()
store.SaveAPIKeyCredential("sk-abc123", "my-tenant")

// Resolve credentials (any tool)
resolver, err := cloud.NewKeychainCredentialResolver(cloud.CredentialTypeAPIKey)
if err != nil {
    return err
}
defer resolver.Close()
creds, err := resolver.Resolve()

// Chain with env fallback
chain := cloud.NewChainCredentialResolver(resolver, envResolver)
```

### Shared resolver

`NewDefaultCredentialResolver` builds the chain that SafeDep tools share, so that one sign-in
serves every tool:

```go
resolver, err := cloud.NewDefaultCredentialResolver(cloud.CredentialTypeAPIKey)
if err != nil {
    return err
}
defer resolver.Close()
creds, err := resolver.Resolve()
if err != nil {
    return err
}
creds.Source() // cloud.CredentialSourceEnvironment or cloud.CredentialSourceKeychain
```

1. For `CredentialTypeAPIKey`, it reads `SAFEDEP_API_KEY` and `SAFEDEP_TENANT_ID` first. Both must
   be set, or neither.
2. Then it reads the keychain profile from `cloud.ResolveProfile("")`: `SAFEDEP_PROFILE`, else
   `default`. Pass `cloud.WithProfile(cloud.ResolveProfile(flagValue))` to let a `--profile` flag
   win.

A source that holds half a credential (an API key with no tenant) returns
`ErrIncompleteCredentials` and stops the chain. `ErrIncompleteCredentials` wraps
`ErrMissingCredentials`, so existing `errors.Is` checks still match.

A keychain that cannot open does not fail construction. The environment still works on a machine
with no keychain. `Resolve` reports the keychain error only when the environment has no
credentials.

Options: `WithProfile("staging")`, `WithAppName("custom")`, `WithInsecureFileFallback()`, `WithInsecureFileFallbackPath("/path")`, `WithKeychainHandle(kc)`.

### Key storage in the user cloud file

The SafeDep CLI writes the user cloud file. Its `cloud.key_storage` key says where the shared
credential is: `keychain` (the default) or `file`. On a machine with no OS keychain,
`safedep setup install --insecure-keychain-fallback` saves the key in the plaintext file and writes
`key_storage: file`. Every tool then finds the key with no flag or setting of its own.

| OS | User cloud file |
| --- | --- |
| Linux | `$XDG_CONFIG_HOME/safedep/cloud.yml`, default `~/.config/safedep/cloud.yml` |
| macOS | `~/Library/Application Support/safedep/cloud.yml` |
| Windows | `%APPDATA%\safedep\cloud.yml` |

```yaml
cloud:
  key_storage: file
```

`NewKeychainCredentialResolver`, `NewKeychainCredentialStore` and `NewDefaultCredentialResolver`
read the key when they open the keychain:

| `cloud.key_storage` | Keychain that opens |
| --- | --- |
| `file` | only the plaintext file (`keychain.Config.InsecureFileOnly`), at `WithInsecureFileFallbackPath` when it is set |
| `keychain`, no key, no file | the OS keychain. The plaintext file only when the OS keychain is unavailable and the caller set `WithInsecureFileFallback` |
| any other value | none. The constructor returns an error that wraps `ErrInvalidUserCloudFile` |

- `WithKeychainHandle` wins. The user cloud file is then not read.
- A caller that sets `key_storage: file` must write the user cloud file before it opens the
  credential store. Otherwise, on a machine with an OS keychain, `WithInsecureFileFallback` saves
  the key in the OS keychain, and the other tools look for it in the file.
- With `key_storage: file`, the keychain logs the path of the file at debug level. The warning is
  only for the fallback of `WithInsecureFileFallback`.
- A file that exists but is not a regular file, is larger than 1 MiB, does not parse, or cannot be
  read is an error that wraps `ErrInvalidUserCloudFile`. The tool does not guess where the
  credential is.
- The error names the file. For a file that does not decode, it gives only the line and the
  column. For an unknown `cloud.key_storage`, it says that the value is not `keychain` or `file`.
  It never quotes the content of the file, because a person can paste an API key into it, and a
  tool prints the error to logs and to a status report.
- The reader ignores the keys of the file that it does not know.
- On a managed endpoint, the user cloud file does not decide. The shared managed file
  (`/etc/safedep/cloud.yml` on Linux, `/Library/Application Support/safedep/cloud.yml` or
  `/etc/safedep/cloud.yml` on macOS, `%ProgramData%\safedep\cloud.yml` on Windows) or, on macOS, the
  profile `/Library/Managed Preferences/io.safedep.cloud.plist` makes a managed endpoint (see
  [cloud-managed.md](cloud-managed.md)). A path that the process cannot stat counts as present and
  gets the check of the owner. There the storage is `keychain`, and the reader does not read the
  user cloud file, so a broken file is no error. A managed source that another account can change
  also gives `keychain`, so that no file that a user can write decides the storage. The shared
  managed file has no `key_storage`, because the daemon keeps the key in the API key file of the
  machine.
- With no user config directory, for example with no `HOME`, the storage is `keychain`.
- `NewDefaultCredentialResolver` does not fail on the error. Credentials in the environment
  (`SAFEDEP_API_KEY` and `SAFEDEP_TENANT_ID`, or a workload identity) do not depend on the file, so
  they still win. With no credentials in the environment, `Resolve` returns an error that matches
  `ErrInvalidUserCloudFile` and does not match `ErrMissingCredentials`.
- A caller must show an `ErrInvalidUserCloudFile` error to the user. It is a setup error, not a
  missing sign-in. Do not report it as "not logged in" and do not run anonymously without a
  warning.
- `cloud.ReadKeyStorage()` returns the value for a status report, with the rule of a managed
  endpoint. `cloud.ReadUserCloudFile()` returns the path, `cloud.tenant` and `cloud.key_storage`
  of the user cloud file, with the same errors, and reads the file also on a managed endpoint.
  `cloud.UserCloudFilePath()` returns the path. The CLI owns the other keys of the file.

### Write the user cloud file

`cloud.WriteUserCloudFile(tenant, storage)` is the one writer of the user cloud file. The SafeDep
CLI calls it after a sign-in, with the key storage that the sign-in used:

```go
// The caller checks the mode first. The writer does not.
st, err := managed.Detect()
if err != nil {
	return err
}
if st.Mode == managed.ModeManaged {
	return fmt.Errorf("IT manages SafeDep on this machine through %s", st.Source)
}
if err := cloud.WriteUserCloudFile("acme.safedep.io", cloud.KeyStorageFile); err != nil {
	return err
}
```

- It sets `cloud.tenant` and `cloud.key_storage`. It keeps every other key, the comments and
  `version`. A file with no key, such as a new file, an empty file or a file of comments, gets
  `version: 1` and a header comment above its old comments.
- A null document, such as a file that holds only `---`, and a `cloud` key with no value count as
  empty mappings, as they do for the reader.
- It encodes the file again and does not keep the format. Blank lines between keys, the
  indentation (it writes 2 spaces), the style of a scalar, CRLF line ends (it writes LF), a byte
  order mark and a `---` marker at the start can change or go away.
- It reads the file as `ReadUserCloudFile` does: the same size limit, no file that is not a
  regular file, and it follows a symlink.
- It writes to the path of the user cloud file and never through a symlink. A link at the path
  becomes a regular file, and the target of the link does not change. A process with more rights,
  such as `sudo` with the `HOME` of the user, then cannot change a file that the link names.
  A link in place of the folder `safedep` is an error of `safefile.MkdirPrivate`, for the same
  reason.
- It does not replace a file that `ReadUserCloudFile` refuses, a file with more than one YAML
  document, or a file that is not a YAML mapping.
- It does not replace a file where `cloud.tenant` or `cloud.key_storage` has a YAML anchor. The new
  value has no anchor, so an alias of the old value would name no anchor, or another anchor of the
  same name. Another key would then change its value.
- After the edit, it decodes the new content with the decoder of `ReadUserCloudFile`. It does not
  write when the result does not give back the tenant and the key storage. A key such as `00`
  that makes the decoder drop every field causes this.
- Each refusal is an error that wraps `ErrInvalidUserCloudFile`, names the file and keeps the file
  as it is. The error gives a line and a column at most, and never quotes the content of the file.
- It replaces the file in one step (`safefile.WriteFile`) with the mode `0600`, and creates the
  folder with the mode `0700`.
- It does not check the mode of the machine. On a managed endpoint the shared managed file
  decides, so a caller on a managed endpoint must not call it. See [cloud-managed.md](cloud-managed.md).
- A tenant that is empty or has white space at the start or the end, and a key storage other than
  `keychain` or `file`, are errors. The writer then writes nothing.

### API key metadata

SafeDep Cloud returns the id and the expiry of an API key when it creates the key. Save them with
the key, so that a tool can tell an expired key from a valid one before it calls SafeDep Cloud, and
can revoke the key that it replaces:

```go
meta := cloud.APIKeyMetadata{KeyID: resp.GetKeyId()}
// AsTime on a missing timestamp returns 1970-01-01, which would read as expired.
if resp.GetExpiresAt() != nil {
    meta.ExpiresAt = resp.GetExpiresAt().AsTime()
}

err = store.SaveAPIKeyCredentialWithMetadata(apiKey, tenant, meta)

creds, err := resolver.Resolve()
if expiresAt, ok := creds.APIKeyExpiresAt(); ok && !expiresAt.After(time.Now()) {
    // The key has expired. Create a new one.
}
id, ok := creds.APIKeyID() // ok is false when the id is not known
```

- `SaveAPIKeyCredential` saves a key with no metadata. A key that a user pastes never carries the
  id or the expiry of an older key.
- An expiry that is not known (`ok` is false) does not mean that the key is valid or expired. Only
  SafeDep Cloud can tell. Keys from the environment, keys saved by `SaveAPIKeyCredential`, and keys
  saved by an older dry have no metadata.

The keychain fields of a profile:

| Field | Written by | Value |
| --- | --- | --- |
| `api_key` | API key saves | the API key |
| `api_key_metadata` | API key saves | JSON: the SHA-256 of `api_key`, its tenant, id and expiry |
| `token`, `refresh_token` | `SaveTokenCredential` | the OAuth tokens |
| `tenant_domain` | API key and token saves | the tenant of the last save |

The resolver reads the tenant and the metadata of the API key from `api_key_metadata` while its
SHA-256 matches `api_key`. Otherwise the key resolves as an older dry saved it: the tenant from
`tenant_domain` and no metadata. So:

- A token saved for another tenant rewrites `tenant_domain` but not the tenant of the API key.
- An older dry that replaces `api_key` leaves `api_key_metadata`. The SHA-256 no longer matches, so
  the new key never takes the tenant, the id or the expiry of the old key.
- API key saves still write `tenant_domain`, because older readers take the tenant of the API key
  from it.

The keychain has no transactions, so reads and writes are best effort. A read during a save, or two
saves at the same moment, can see the fields of two saves. A key whose SHA-256 does not match then
resolves as an older dry saved it, and the next read after the save sees one consistent key.

### Multi-Tenancy

Use named profiles to work with multiple tenants. Each profile is an isolated credential context. Inside a profile, only the API key keeps its own tenant (see [API key metadata](#api-key-metadata)). The token takes the tenant of the last save, and an API key save also writes that tenant.

```go
// Store credentials for different tenants
prodStore, _ := cloud.NewKeychainCredentialStore(cloud.WithProfile("prod"))
prodStore.SaveAPIKeyCredential("sk-prod-key", "prod.safedep.io")

stagingStore, _ := cloud.NewKeychainCredentialStore(cloud.WithProfile("staging"))
stagingStore.SaveAPIKeyCredential("sk-staging-key", "staging.safedep.io")

// Resolve from a specific profile
resolver, _ := cloud.NewKeychainCredentialResolver(
    cloud.CredentialTypeAPIKey,
    cloud.WithProfile("prod"),
)
```

The default profile is `"default"` when `WithProfile` is not specified.

## Security

The security boundary is the OS user session.
