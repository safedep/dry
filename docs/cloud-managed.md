# Cloud Managed

Package `cloud/managed` decides how a machine links to SafeDep Cloud, and reads `cloud.yml`: the shared
managed file that IT installs, or the user cloud file. Every SafeDep tool calls it, so that all tools on
one machine agree on the mode and on the config. The mode comes from files only.

The package imports no package of the SafeDep API, also not through another package of dry. vet reads
`cloud.yml` with it, and vet allows the API contract only in its enrichers and cloud plugins. A test
fails when the package gets such an import.

- `managed.Detect` returns the mode. It checks the owner of a managed source, and not its content.
- `managed.Load` returns the mode and the content, and checks the content. A tool that reads a key of
  `cloud.yml` uses `Load`. See [Load the config](#load-the-config).

```go
st, err := managed.Detect()
if errors.Is(err, managed.ErrUntrustedSource) {
	// A managed source is present, but another account can change it. Refuse a change of the
	// user setup, and show err. It names the source and the fix.
	return err
}
if err != nil {
	// err wraps cloud.ErrInvalidUserCloudFile and names the file. Show it to the user.
	return err
}
switch st.Mode {
case managed.ModeManaged:
	// IT controls SafeDep here. st.Source is the managed source.
case managed.ModeUser:
	// st.Tenant is cloud.tenant of the user cloud file at st.Source.
case managed.ModeUnconfigured:
	// No file links the machine to SafeDep Cloud.
}
```

## Modes

| Mode | Condition | `Source` | `Tenant` |
| --- | --- | --- | --- |
| `managed` | the first managed source that is present passes the check of the owner | that managed source | empty |
| `user` | no managed source, and the user cloud file has a `cloud.tenant` that is not blank | the user cloud file | `cloud.tenant`, with no white space at the start or the end |
| `unconfigured` | no managed source, and no tenant in a user cloud file | empty | empty |

- A managed source wins. `Detect` then does not read the user cloud file, so a broken user cloud
  file on a managed endpoint is no error.
- A managed source is trusted only when a system account controls it. `Detect` checks the first
  source that is present with `systemtrust.RequireManagedFile` (see
  [systemtrust.md](systemtrust.md)). A source that fails the check is an error that wraps
  `managed.ErrUntrustedSource`, and not a mode. See [Untrusted sources](#untrusted-sources).
- A managed source whose stat the OS refuses counts as present, and `Detect` checks it as any other
  source. A refused stat must not let a user setting win on a managed endpoint. It must not make a
  trusted source either. A standard user can plant a file with a DACL that refuses the stat to
  other accounts. The check then usually cannot inspect the file, and `Detect` returns an error
  that wraps `managed.ErrUntrustedSource` and `fs.ErrPermission`.
- A user cloud file that is not valid is an error that wraps `cloud.ErrInvalidUserCloudFile`. The
  error names the file and never quotes its content. See [keychain.md](keychain.md) for the rules
  of the user cloud file.
- `cloud.WriteUserCloudFile` writes the user cloud file and does not call `Detect`. A caller calls
  `Detect` first and does not write on a managed endpoint or when `Detect` returns an error. See
  [keychain.md](keychain.md#write-the-user-cloud-file).

## Managed sources

`managed.Sources()` returns the managed sources of the OS, in the order of the check. It returns
an error when the folder of the sources cannot be found:

| OS | Managed sources |
| --- | --- |
| Linux | `/etc/safedep/cloud.yml` |
| macOS | `/Library/Managed Preferences/io.safedep.cloud.plist`, then `/Library/Application Support/safedep/cloud.yml`, then `/etc/safedep/cloud.yml` |
| Windows | `%ProgramData%\safedep\cloud.yml`, with the folder from the shell, not from the variable |

- On Windows, the shell gives the ProgramData folder. When it gives no folder, dry does not guess
  `C:\ProgramData`, because a guess can check a path that a user controls. `Detect` then returns
  `managed` with the source `%ProgramData%\safedep\cloud.yml`, and `cloud.ReadKeyStorage`
  returns `keychain`.
- On macOS, only the device-scope profile counts. A per-user folder under `Managed Preferences`
  is not a managed source. The profile comes first, because it wins over the file.
- pmg treats `/etc/safedep/cloud.yml` as managed on macOS. Every tool does the same, or one tool
  follows IT while another tool writes user setup on the same machine.
- The shared managed file is in the folder of the endpoint id file
  (`endpointsync.ManagedEndpointIDFilePath`). The package `cloud/internal/managedpath` owns both
  paths, and `cloud`, `cloud/managed` and `cloud/endpointsync` read them from there.
- On Linux and macOS, only root can write the folders of the table by default.
- On Windows, `BUILTIN\Users` can create folders and files in `%ProgramData%` by default. So a
  standard user can create `%ProgramData%\safedep\cloud.yml` when the folder does not exist. The
  check of the owner refuses such a file. An administrator or the installer must create
  `%ProgramData%\safedep` first. Its ACL must let only `Administrators` and `SYSTEM` write. The
  same folder holds the endpoint id file.
- A user who creates `%ProgramData%\safedep` first owns the folder. `Detect` then returns an error
  for every account of the machine, and `ResolveManagedEndpointID` fails. The error stays until an
  administrator deletes the folder and the installer creates it again. dry does not delete the
  folder.
- The installer must create `%ProgramData%\safedep` with inheritance broken. A plain `mkdir` of an
  administrator inherits the entry `BUILTIN\Users:(CI)(WD,AD,WEA,WA)` of `%ProgramData%`. That
  entry lets every user create a file in the folder, so the check refuses the folder. For example,
  use the security descriptor
  `O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)`: `Administrators` own the folder,
  `SYSTEM` and `Administrators` have full control, `Users` can read, and `P` stops inheritance.
- `cloud.ReadKeyStorage` uses the same sources. On a managed endpoint it returns `keychain` and
  does not read the user cloud file.

## Untrusted sources

A managed source that is present fails the check when an account other than the system account
can change the file or its folder, or can replace the folder, or when the process cannot inspect
them. The system account is root on Linux and macOS, and `Administrators` or `SYSTEM` on
Windows. A standard user can plant such a file, so it must not make a managed endpoint.

| Function | Result |
| --- | --- |
| `managed.Detect` | an error that wraps `managed.ErrUntrustedSource` and the error of the check. The error names the source and the fix. |
| `cloud.ReadKeyStorage` | `keychain`, with no error. The keychain is the default of a managed endpoint, so no file that a user can write decides the storage. |

- `Detect` does not try the next source and does not read the user cloud file. A caller must
  refuse a change of the user setup and show the error, so that the user or IT fixes the owner or
  the ACL.
- When the process cannot inspect the source, the error also wraps `fs.ErrPermission`, and the
  fix is read access. Otherwise the error wraps `systemtrust.ErrNotSystemControlled`, and the fix
  is a new owner or a narrower ACL. `systemtrust.Remedy` gives the text of the fix.
- `Detect` and `ReadKeyStorage` write a warning to the log once for each such path in a process.

| Case | `Detect` | `ReadKeyStorage` | `ReadUserEndpointID` |
| --- | --- | --- | --- |
| no managed source | the mode of the user cloud file | `cloud.key_storage` of the user cloud file | `cloud.endpoint_id` of the user cloud file |
| a source that only a system account controls | `managed` | `keychain` | no id |
| a source that another account can change | error, `ErrUntrustedSource` | `keychain` | no id |
| a source that the process cannot inspect | error, `ErrUntrustedSource` and `fs.ErrPermission` | `keychain` | no id |
| a source whose stat the OS refuses | the result of the check, as in the rows above | `keychain` | no id |
| no ProgramData folder, so no path to check | `managed`, with the source `%ProgramData%\safedep\cloud.yml` | `keychain` | no id |

## Test seam

The seam is for test binaries only. A release build ignores the variable.

A user must never move the managed config, so dry has no option, flag or variable for the path of
the managed sources. The acceptance suite of a tool must still run the real binary against a fake
shared managed file. For that suite only, dry has a seam that exists only under a build tag.

| Item | Value |
| --- | --- |
| Build tag | `safedep_testseam` |
| Variable | `SAFEDEP_TEST_MANAGED_DIR`, a folder |

```bash
go build -tags safedep_testseam -o vet-test .
SAFEDEP_TEST_MANAGED_DIR=/tmp/acc/managed ./vet-test ...
```

- A binary built without the tag has no code that reads the variable. Set or not, the variable
  changes no source and no check. `go test ./cloud/...` proves this without the tag.
- With the tag and the variable set, `managed.Sources()` returns one source on every OS:
  `cloud.yml` in that folder. The macOS profile and `/etc/safedep/cloud.yml` are not sources then,
  so a managed install on the test machine does not change the result.
- With the tag, the file of the seam folder gets no check of the owner. A test cannot pass
  `systemtrust.RequireManagedFile` without root, because root must own each folder from `/`. The
  account that sets the variable already controls the test binary, so a check of the owner adds
  nothing. Every other path gets the full check.
- `managed.Detect`, `managed.Load` and `cloud.ReadKeyStorage` read the seam file as the shared managed
  file. A file that is not present in the seam folder gives the result of no managed source.
- The seam moves the shared managed file only. `endpointsync.ManagedEndpointIDFilePath` and the
  default of `cloud.api_key_file` stay in the machine folder. A test sets `cloud.api_key_file` in
  the fake file.
- Never ship a binary built with the tag.

## Load the config

```go
snap := managed.Load()
switch snap.Mode {
case managed.LoadedManaged, managed.LoadedUser:
	doc := snap.Document
	if doc.ToolCloud("pmg") {
		// Link to the tenant doc.Cloud.Tenant. Report snap.Issues and snap.UnknownKeys.
	}
case managed.LoadedInvalidConfig:
	// Drop the cloud layer. Show snap.Err: a *managed.ConfigError names the file, the line and the key.
case managed.LoadedUnconfigured:
	// No file links the machine to SafeDep Cloud.
}
```

`Snapshot.Gate(tool, useCase)` returns whether a tool and a use case link to SafeDep Cloud, with the
file and the key that decided. A tool reads its cloud gate with it, not with the raw fields of
`Document`.

| `GateState` | Condition | `Source` | `Key` | `ByDefault` |
| --- | --- | --- | --- | --- |
| `off` | the file sets `cloud.enabled: false`, `tools.<tool>.cloud: false` or `use_cases.<useCase>.enabled: false` | the file | that key | false |
| `off` | managed or user mode, and the use case is off by default and the file does not name it | the file | empty | true |
| `off` | `invalid_config` mode | `Snapshot.Source` | empty | false |
| `on` | managed or user mode, and no key turns the tool off | the file | empty | false |
| `no_config` | no file, or a user cloud file that names no tenant and no key that turns the tool off | empty | empty | false |

- The shared managed file and the user cloud file give the same answer for the same keys.
- `Key` always names a key that the file holds.
- A user cloud file with no tenant and no gate key, such as a file with only `cloud.key_storage`,
  gives the answer of no file, also for a use case that is off by default.
- A user cloud file with no tenant does not link the machine, but its keys can turn a tool off. `Load`
  sets `Document.Cloud.Enabled` to `false` there, so `Gate` reads `cloud.enabled` as the file holds it.
- An empty `useCase` checks the tool only.

`cloudtarget.Resolve` takes the snapshot and the login, and returns the tenant and the API address
that the file decides (see [Cloud Target](cloud-target.md)).

`Load` returns one `Snapshot`. It has a mode of its own, `LoadedMode`, with one value more than
`Mode`: `invalid_config`. `Detect` never returns that value, so code that switches on the three modes of
`Detect` does not change.

| `LoadedMode` | Condition | `Source` | `Err` |
| --- | --- | --- | --- |
| `managed` | the first managed source that is present passes the check of the owner and the checks of version 1 | that source | nil |
| `invalid_config` | the first managed source fails the check of the owner | that source | wraps `ErrUntrustedSource` |
| `invalid_config` | the first managed source fails a check of the content, or cannot be read | that source | `*ConfigError`, wraps `ErrInvalidConfig` |
| `invalid_config` | the folder of the managed sources cannot be found | `%ProgramData%\safedep\cloud.yml` | wraps `ErrInvalidConfig` |
| `invalid_config` | no managed source, and `cloud.ReadUserCloudFile` refuses the user cloud file | the user cloud file | wraps `ErrInvalidConfig` and `cloud.ErrInvalidUserCloudFile` |
| `user` | no managed source, and a valid user cloud file names a tenant | the user cloud file | nil |
| `unconfigured` | no managed source, and no user cloud file or no tenant in it | empty | nil |

- In `invalid_config` mode every tool drops the cloud layer, and the user cloud file does not decide.
- In `invalid_config` and `unconfigured` mode, `Load` sets `Document.Cloud.Enabled` to `false`. So
  `CloudEnabled` and `ToolCloud` return `false`, and a tool that reads them and skips the mode does not
  link to SafeDep Cloud.
- `Load` and `Detect` agree on the mode of a valid file. Where the content of a managed source is not
  valid, `Detect` returns `managed` and `Load` returns `invalid_config`. On a user cloud file they
  always agree: see [Scopes](#scopes).
- `Load` reads the macOS profile as a property list, in the XML or the binary form, and every other
  source as YAML. Both forms decode into one tree, and one validator checks the tree. So the profile
  and the file follow the same rules. A key twice in one map is an error in each form. A tree of more
  than 10000 values is an error, also when a binary property list refers to one array many times.
- In a binary property list, the strings and the data of the expanded tree can hold at most 1 MiB. The
  check counts a string once for each key and each reference to it, also when two objects share their
  bytes in the file. A small profile can otherwise make the library use gigabytes of memory.
- A managed source and the user cloud file must be a regular file of at most 1 MiB. `Load` does not
  wait on a FIFO.
- `Snapshot.Issues` holds the problems that do not stop the config, with the issue codes of
  `toolcontract`:

  | Code | When |
  | --- | --- |
  | `CONFIG_CONFLICT` | a second managed source is present. The first one applies. On macOS the profile wins over the file |
  | `SHADOWED_USER_CLOUD_FILE` | a user cloud file is present on a managed endpoint. No tool reads it there |
  | `UNSUPPORTED_VALUE` | a key has a valid value that this version does not know: a value of an enumerated key, and the entry that holds it does nothing, or a lock effect, and the lock holds its whole path |
  | `IGNORED_KEY` | the user cloud file sets a key that only the shared managed file may set, or a key with a value that is not valid. The tools ignore the key. A `cloud.tenant` that is not a tenant domain stays, because it decides the mode as in `Detect` |

- `Snapshot.UnknownKeys` holds the dotted path of each key that version 1 does not know. Check-in
  carries them. `Load` writes a warning to the log for each unknown key and each issue, once for each
  source in a process.

### Errors

A `*managed.ConfigError` names the file, the line and the key, as in
`/etc/safedep/cloud.yml: line 6: cloud.stale_after must be from 1h to 90d`. A property list has no lines,
so the error of the profile names only the key.

- An error never quotes a value. A person can paste an API key into the file, and status output and
  logs show the error.
- An error and `UnknownKeys` name a key only when it is a plain name: a lower case letter, then at
  most 31 lower case letters, digits and `_`, with no run of 8 or more hex digits. They show any other
  key as `?`, so a token that a person pasted as a key never reaches a log or the check-in.
- An error of `Marshal` against the JSON Schema names only the keys that fail, and not the text of the
  validator, which can quote a value.
- The parse errors of the YAML and the property list libraries can quote the file. `Load` keeps only
  the line.

### Version 1 of the file

```yaml
version: 1
min_cli_version: 1.8.0
cloud:
  enabled: true
  tenant: platform-eng.acme.safedep.io
  endpoint_url: https://api.safedep.io
  api_key_file: /etc/safedep/cloud/api-key
  stale_after: 7d
labels: { department: payments, deployment-kind: laptop, ring: canary }
use_cases:
  packages: { enabled: true }
  inventory: { enabled: true }
tools:
  pmg:
    cloud: true
    setup: managed
distribution:
  channel: stable
  suite: 26.11.412
network:
  proxy: http://proxy.acme.internal:3128
  ca_file: /etc/safedep/acme-tls-root.pem
support:
  contact: "#security-help on Slack"
  url: https://wiki.acme.dev/safedep
integrity:
  response: repair
lock:
  - { path: package_admission.cooldown.min_age }
  - { path: core.package_rules, effect: TRUST }
```

| Key | Values | Default (accessor) | Scope |
| --- | --- | --- | --- |
| `version` | `1` | required in the shared managed file. The user cloud file can leave it out | both |
| `min_cli_version` | a semantic version, such as `1.8.0` | none (`OutdatedFor`) | both |
| `cloud.enabled` | `true` or `false`. `false` turns the cloud link off for every tool | `true` (`CloudEnabled`) | both |
| `cloud.tenant` | a tenant domain, `<team>.<organization>.<host>` | required in the shared managed file when the cloud link is on | both |
| `cloud.endpoint_url` | an `https` URL with no user and no password | `https://api.safedep.io` | managed |
| `cloud.api_key_file` | an absolute path | `cloud/api-key` in the machine folder (`APIKeyFilePath`) | both |
| `cloud.stale_after` | a duration of `duration.Parse` with no white space at the ends and no bare `0` after the days, such as `36h`, `7d` or `1d12h`, from `1h` to `90d`. The JSON Schema checks the form and the tools check the range | `7d` (`StaleAfter`) | both |
| `cloud.key_storage` | `keychain` or `file` | `keychain` | user |
| `cloud.endpoint_id` | an endpoint id | none | user |
| `labels.<name>` | text, at most 256 characters | none | managed |
| `use_cases.<id>.enabled` | `true` or `false` | `true` for `packages` and `inventory`, `false` for every other id (`UseCaseEnabled`) | both |
| `tools.<tool>.cloud` | `true` or `false` | `true`, and `false` when `cloud.enabled` is `false` (`ToolCloud`) | both |
| `tools.<tool>.setup` | `managed` or `off` | `managed` (`ToolSetup`) | both |
| `tools.<tool>.binary` | an absolute path | the stable path of the tool | managed |
| `distribution.channel` | `stable` | `stable` | managed |
| `distribution.suite` | a suite version, such as `26.11.412`, or `stable` | none | managed |
| `network.proxy` | an `http`, `https`, `socks5` or `socks5h` URL with no user and no password | none | managed |
| `network.ca_file` | an absolute path | none | managed |
| `support.contact` | text, at most 256 characters | none | managed |
| `support.url` | an `http` or `https` URL | none | managed |
| `integrity.response` | `repair` or `report` | `repair` | both |
| `lock[]` | a list of locks. See [Locks](#locks) | none | managed |

- The fields of `Document` hold the values of the file and nothing else. The defaults are in the
  accessors, and only the accessors are a stable API for the meaning of a key.
- A tenant domain has at least three parts that are not empty, because the server splits it at the
  first two dots and looks up the team and the organization by their slugs. A slug can hold `_` and
  has no length limit of a DNS label, so `my_team.acme-com.safedep.io` is valid. A tenant domain holds
  no white space, control or format character, and the API limits it to 253 characters. The limit
  counts characters, not bytes.
- A label name and a label value follow the rules of the API for the label `managed/<name>`, which the
  daemon sends: the name has at most 75 letters, digits and the characters `_ . $ # -`, and the value
  has at most 256 characters. The file holds at most 30 labels: the check-in takes 32, and every tool
  adds `reported/os` and `reported/arch`. The reader has a copy of these rules, because the package
  imports no package of the API. A test compares the copy with the `buf.validate` options of the API
  messages, so the file and the API cannot disagree.
- A number, a boolean or a YAML date is text where the key takes text, so `tier: 1` and
  `expiry: 2026-01-01` need no quotes. The text is the value as the file writes it. A YAML value with the
  tag `!!binary` is the text of its decoded bytes, as for the JSON Schema. Bytes that are not UTF-8 are
  no text. A date is not text where the key takes a string, such as `distribution.suite`.
- An absolute path is a Linux or macOS path, or a Windows path with a drive letter. The deploy kit
  writes a file for another OS, so the check does not depend on the OS that runs it.
- The use case ids that the tools know are constants of `toolcontract`: `packages`
  (`UseCasePackages`), `inventory` (`UseCaseInventory`) and `mcp` (`UseCaseMCP`). The version output
  of a tool and the SafeDep CLI use the same ids.
- A use case id matches `^[a-z][a-z0-9_]{1,40}$`, and a tool name matches `^[a-z][a-z0-9-]{1,30}$`. A
  new id or tool validates with the shape of the others, so the major stays 1.

### Rules for a newer file

IT keeps the file in MDM for years, so a newer file must work with an older tool:

| Case | Result |
| --- | --- |
| `version` is not 1 | `invalid_config`. A higher major can change what a key means |
| a key that version 1 does not know | a warning, and the dotted path in `UnknownKeys` |
| a key that is not a plain name | a warning, and `?` in its place in `UnknownKeys` |
| a value of `tools.<tool>.setup`, `integrity.response` or `distribution.channel` that this version does not know | `UNSUPPORTED_VALUE`. The value stays in the document, and the entry does nothing |
| a value of `lock[].effect` that this version does not know, or an effect on a path other than `core.package_rules` | `UNSUPPORTED_VALUE`. The entry stays as a lock on its whole path |
| a value that is not valid | `invalid_config` |
| a YAML alias, a key twice, or a second YAML document | `invalid_config` |

### Scopes

The user cloud file has the keys of version 1, less the keys that only IT may set: `distribution`,
`network`, `support`, `labels`, `lock`, `tools.<tool>.binary` and `cloud.endpoint_url`. A
label of the user could move the endpoint into a policy override that IT made for another group.

`cloud.key_storage` and `cloud.endpoint_id` are keys of the user cloud file only. In the shared managed
file they are unknown keys, so a later version can add them there.

`cloud.ReadUserCloudFile`, which `Detect` uses, decides on the user cloud file. A tool can read the
file with either function, and two tools on one machine must agree on user mode:

- `Detect` and `Load` read the user cloud file with the reader of `cloud.ReadUserCloudFile`.
- `Load` gives `invalid_config` exactly when `cloud.ReadUserCloudFile` returns an error: the file
  cannot be read, it is not a regular file, it is larger than 1 MiB, it does not parse, or it has an
  unknown `cloud.key_storage`. `Snapshot.Err` wraps that error and `cloud.ErrInvalidUserCloudFile`.
- The tenant, the key storage, the endpoint id and so the mode come from `cloud.ReadUserCloudFile`,
  as in `Detect`. A blank tenant is no tenant.
- The reader of version 1 adds only the other keys, the issues and the unknown keys. A fault of a key
  is the issue `IGNORED_KEY`, and the reader drops the key: a key that only IT may set, a `version`
  other than 1, or a value of the wrong type. A `cloud.endpoint_id` that is not valid is one
  `IGNORED_KEY` issue too, and `Document.Cloud.EndpointID` is then empty, as `cloud.ReadUserEndpointID`
  refuses it.
- When the reader of version 1 cannot read the file at all, for example a YAML form that it reads in
  another way, that is one issue. It never changes the mode or the tenant.

A test checks that `Load` and `Detect` agree on the mode and the tenant of about 90 odd files.

### Locks

```yaml
lock:
  - { path: package_admission.cooldown.min_age }
  - { path: core.package_rules, effect: TRUST }
```

A lock names a path of the policy contract. For each key of a tool that the tool binds to that path, the
value is the tool baseline: the value of the tool managed file, or the default. The tool drops the
value from the cloud and reports it as locked, and it refuses an environment variable or a flag for
the key.

- A lock is fixed. The value at its path never changes.
- `path` is a contract path, such as `package_admission.cooldown.min_age`. dry holds no list of the
  fields of the contract. A tool that cannot apply a lock drops the value from the cloud at that path.
- `effect` is allowed only on `core.package_rules`. With `TRUST` the tool drops the trust entries from
  the cloud and keeps the block entries. `TRUST` is the only effect. `Marshal` refuses an effect on
  another path.
- An empty `effect` is no effect.
- A lock entry with a key or an effect that this version does not know, or with an effect on another
  path, is still a lock on its whole path. The reader reports the key or the effect and keeps the lock,
  so a newer file never loosens a lock. Such an entry never makes `invalid_config`, because that drops
  every lock of the file.
- `Load` reads the locks and returns them in `Document.Lock`. A tool applies them through its binding
  table.

### Write the file

`managed.Marshal(doc)` writes the YAML of a shared managed file, with `version: 1` on the first line. The
deploy kit uses it. It is strict: the document must pass the JSON Schema and each check of `Load`, and
an unknown value of an enumerated key or a key of the user cloud file is an error. So a file that
`Marshal` writes loads with no issue. To install the file, use `systemtrust.WriteSystemFile`.

`managed.SchemaJSON()` returns the JSON Schema of version 1. The schema refuses a key that it does not
name, so an editor and the deploy kit catch a typo. The docs and the custom settings manifest of an MDM
use it.

### The update notice

`managed.Quiet()` reports whether a tool must turn off its own update check and its update notice. It
is true when a managed source is present, also one that fails the check of the owner, or when only a
system account can replace the binary of the tool (`systemtrust.RequireSystemBinary`). On Windows
that includes a tool that an MSI installed under `Program Files`. In both cases IT or the package
manager of the system owns the update, and a notice such as "run brew upgrade" sends the user to a fix
that they must not make. `Quiet` reads no content and makes no network call.
