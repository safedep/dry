# Tool contract

Package `toolcontract` holds the contract between the SafeDep CLI and each SafeDep tool,
`safedep.tool/1`: the Go types and the JSON Schemas of the output of the fixed commands, the exit codes,
the version of the contract and the issue codes that several tools share. Package
`toolcontract/conformance` checks a tool binary against the contract.

The CLI and the tools ship together in one tested suite, so the CLI calls each command by its name, and
no tool describes its own argv.

## The fixed commands

| Command | Runs as | Output |
| --- | --- | --- |
| `<tool> version -o json` | any account | `Version` |
| `<tool> setup install --system -o json` | root | `Report` with `result` and `changed` |
| `<tool> setup remove --system -o json` | root | `Report` with `result` and `changed` |
| `<tool> setup install -o json` | the user | `Report` with `result` and `changed` |
| `<tool> setup remove -o json` | the user | `Report` with `result` and `changed` |
| `<tool> status -o json` | any account | `Report` with `state` |
| `<tool> config show --origin -o json` | any account | `ConfigShow` |

- A command prints one JSON document on stdout. Messages go to stderr.
- No command takes a path. A tool finds the shared managed file through `cloud/managed`.
- The status command reads only local state. It makes no network call, reads no keychain, shows no
  prompt and writes nothing outside the state and the cache folders of the tool.
- A setup action compares before it writes. It reports `changed: false` when nothing changed, and a
  second run touches no file.
- A system action makes no network call and calls each OS helper by its absolute path. It reads no
  `HOME`, `XDG_*` or tool variable.

## Version

```json
{ "tool": "pmg", "version": "2.4.0", "commit": "8957dc6", "os": "darwin", "arch": "arm64",
  "contract": "safedep.tool/1", "use_cases": ["packages"] }
```

`ParseContract` reads `contract`. An empty or missing value is a **legacy** binary, with no error: the
CLI reports its version and does not set it up. A legacy output needs only `tool` and `version`. An
output that names a contract also needs `os`, `arch` and `use_cases`. A value that is not the name and a major, such as `pmg/1`, is an
error. A well-formed contract of a major that the CLI does not support, such as `safedep.tool/9`, is no
error: `ParseContract` returns it, and the caller checks `Contract.Supported`. `Supported` is true for
the current major and the one before it.

`use_cases` lists the use case ids that the tool serves. `toolcontract` names the ids that the SafeDep
tools know: `packages` (`UseCasePackages`), `inventory` (`UseCaseInventory`) and `mcp` (`UseCaseMCP`).
The same ids are the keys of `use_cases` in `cloud.yml` and the use cases of the SafeDep CLI.

## Report

The setup commands and the status command print one report with the schema `safedep.tool.report/1`.

| Field | Who fills it | Content |
| --- | --- | --- |
| `schema` | every command | `safedep.tool.report/1` |
| `tool` | every command | the name of the tool |
| `result`, `changed` | a setup command | `ok`, `failed`, `invalid_input`, `partial` or `not_supported`, and whether the command changed something |
| `state` | the status command | `ok`, `degraded`, `broken` or `not_set_up` |
| `issues` | every command, also when it is empty | `{code, detail}`. The code is upper case, as `CONFIG_LOCKED` |
| `checks` | the status command | `{name, category, status, message, fix}`, with the status `pass`, `warn`, `fail` or `off`. This is the shape that pmg already prints |
| `cloud` | the status command | `{enabled, source, tenant, fetcher, key_storage, apply_state, revision, locks}`. The fetcher is `daemon` or `tool`. The apply state is `APPLIED`, `STALE`, `REJECTED`, `DISABLED` or `NONE`. `locks` lists the entries `{path, effect}` of the lock list of `cloud.yml` that apply to the tool. No field is required, so a tool keeps the keys that it already publishes, such as the `policy` object of pmg. `Cloud.Enabled` is nil when the report leaves `enabled` out, so a reader that writes the report again does not add `false` |
| `updates` | the status command | `{self_update}`: `on`, or `off` when the tool does not run its own update check, as `managed.Quiet` decides |
| `wrote` | a setup command and the status command | `{kind, path, name, scope}` for each file, folder, unit, account and agent entry that the setup of the tool owns. The scope is `system` or `user`. The tamper check and the uninstall check of the CLI read it, so the CLI hard-codes no path of a tool. A `file` or a `directory` needs `path`, an absolute path that starts with `/`, a drive such as `C:\`, or a UNC share such as `\\server\share` |
| `tool_data` | any command | the keys of the tool |

- Within a major a tool only adds fields. So every object of each schema allows more properties, and
  `DecodeReport` takes a field that `Report` does not name. A key that a tool already publishes, such
  as the `health` of pmg, stays where it is.
- Within a major a tool can also add a value. `state`, `result`, `checks[].status`, `cloud.fetcher`,
  `cloud.apply_state`, `updates.self_update`, `wrote[].kind` and `wrote[].scope` are open sets. The
  schema checks only the form of the value, such as lower case with `_`. So an older CLI takes the
  report of a newer tool. `State.ExitCode` and `Result.ExitCode` map a value that they do not know
  to 1. A reader treats any other value that it does not know as unknown, and does not fail.
- Each of these fields has a named Go type with a constant for each value that the contract names:
  `State`, `Result`, `CheckStatus`, `Fetcher`, `ApplyState`, `SelfUpdate`, `WroteKind` and `Scope`
  (`ScopeUser`, `ScopeSystem`). Config show has `Layer` and `LockedBy`.
- `DecodeReport`, `DecodeVersion` and `DecodeConfigShow` check the output against its schema first.
  `Validate` does the check alone. It takes the kind of the output: `KindVersion` (`version`),
  `KindReport` (`report`) or `KindConfigShow` (`config_show`). An error names the kind, and
  `SchemaJSON` gives the schema of a kind. An output can be at most 4 MiB
  (`toolcontract.MaxOutputSize`).
  They refuse a key twice in one object. In an object that decodes into a struct of the contract, they
  also refuse a key that differs from the name of a field only in case. `encoding/json` matches a name
  with no regard to case, so `"Wrote"` would pass the schema as an extra property and fill the field
  `Wrote` with data that the schema did not check. An object that the tool owns, such as `tool_data`,
  can hold any key.
- `Report`, `Version` and `ConfigShow` write a nil list as `[]`, so the output of a tool with no issue
  passes the schema. Do not embed one of them in another struct: its `MarshalJSON` would write it
  alone and drop the fields of the outer struct.

## Exit codes

| Result | Exit code |
| --- | --- |
| `ok` | 0 |
| `failed` | 1 |
| `invalid_input` | 3 |
| `partial` | 10 |
| `not_supported` | 3 |

The status command exits by its `state`: `ok` 0, `degraded` 10, `broken` 1, `not_set_up` 1.
`State.ExitCode` gives the code. An unknown state or result maps to 1.

These are the exit codes of the SafeDep CLI: 3 is invalid input or a refusal with nothing changed.
`not_supported` changed nothing, so it exits with 3, and the CLI reads `result` to tell it from
`invalid_input`. `Result.ExitCode` gives the code.

## Config show

`<tool> config show --origin -o json` prints each key of the effective config with its origin. The CLI
renders it for `safedep config show <tool>`. `keys` is required, and `file` and `directories` are
optional.

```json
{
  "file": "/home/a/.config/pmg/config.yml",
  "directories": [{ "kind": "config", "path": "/home/a/.config/pmg", "origin": "XDG_CONFIG_HOME" }],
  "keys": [{
    "key": "cooldown.days", "value": 3,
    "origin": { "layer": "file", "source": "/home/a/.config/pmg/config.yml" },
    "locked": { "by": "lock", "source": "/etc/safedep/cloud.yml", "contract_path": "package_admission.cooldown.min_age" }
  }]
}
```

`layer` is an open set. The tools share `default`, `preset`, `managed`, `file`, `cloud`,
`shared_managed`, `env` and `flag`. A value from the cloud names its `contract_path` and its policy
`revision`. `locked` is absent on a key that nothing locks. `DecodeConfigShow` gives a number in
`value` as a `json.Number`, so an integer above 2^53 keeps each digit. `locked.by` is `lock` for a lock in
`cloud.yml`, or the name of the lockdown switch of the tool, such as `global_lockdown` of pmg or
`managed.lockdown` of vet.

## Issue codes

`IssueCodes()` is the registry of the codes that several tools and dry send:

| Code | Meaning |
| --- | --- |
| `CONFIG_LOCKED` | a lock in the shared managed file refused a value from the cloud, an environment variable or a flag |
| `CONFIG_CONFLICT` | more than one managed source is present. The first one applies |
| `SHADOWED_USER_CLOUD_FILE` | a user cloud file is present on a managed endpoint. No tool reads it there |
| `USER_CREDENTIAL_IGNORED` | a tool found a credential of the user on a managed endpoint and did not use it |
| `LOCK_WITHOUT_VALUE` | the shared managed file locks a contract path, and the tool managed file sets none of its keys. The tool keeps the default value |
| `UNSUPPORTED_VALUE` | a config value is valid, but this version does not know it. Its entry does nothing, except a lock entry, which still locks its whole path |
| `IGNORED_KEY` | the user cloud file sets a key that only the shared managed file may set, or a key with a value that is not valid. The tools ignore the key, except `cloud.tenant`, which still decides the mode and the tenant as `cloud.ReadUserCloudFile` reads it |

A tool can add a code of its own. A code never changes its meaning.

## Conformance

A tool runs the harness from its acceptance suite, against the real binary:

```go
func TestToolContract(t *testing.T) {
	conformance.Run(t, conformance.Tool{Binary: pmgBinary, Name: "pmg"})
}
```

`Run` runs one subtest for each case. The names of `conformance.CaseNames()` are stable, so a tool keeps
one row of its `catalog.yaml` for each name.

| Case | Check |
| --- | --- |
| `version` | `version -o json` exits with 0, matches the schema, names the tool and a contract that the CLI supports |
| `status` | `status -o json`, with the network denied, prints one report with a state and the name of the tool, and exits by that state. It writes no file or folder in the home folder outside the state and the cache folders. These are `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `~/Library/Caches`, `~/Library/Application Support` and `LOCALAPPDATA`. The case allows each of them on each OS |
| `setup` | `setup install -o json` twice, in a new home folder. Each command reports the result `ok`. Each file and folder in `wrote` exists after the first run. The second run reports `changed: false`, names the same files and folders in `wrote`, and does not change the bytes, the mode or the time of one of them. `setup remove -o json` removes each of them. The exit code of each command matches its `result`. When the first install reports `not_supported` and `changed: false`, the case skips |
| `system` | the `setup` case with `--system`, as root, with the network denied, a `HOME` that a user owns and a `PATH` of trap programs in a folder that a user owns. A trap that runs fails the case |

- The network denial is `unshare -n` as root and `unshare -cn` as another account on Linux, and
  `sandbox-exec` with a profile that denies IP traffic on macOS. Where neither works, the case skips
  and says why. On some Linux machines, such as Ubuntu 24.04, an account other than root cannot create
  a user namespace, so the `status` case skips there.
- With `SAFEDEP_CONFORMANCE_STRICT=1` (`conformance.StrictEnv`), a case that cannot deny the network
  fails instead of a skip. The `system` case also fails when the harness does not run as root. A tool
  sets it in the CI job that must run every case.
- With the network denied a connect fails. The harness sees the effect of the failure, such as a
  missing report, and not the connect itself.
- Each command must end in 60 seconds. The harness then stops the process group of the command on
  Linux and macOS, and a child that keeps stdout or stderr open does not hold the case. A command may
  write at most 4 MiB to stdout, the limit of the schema check, and 1 MiB to stderr.
- The `system` case runs only as root, on Linux and macOS. On Windows it always skips. It changes the machine as the managed
  install does. Run the harness in a disposable machine or container.
- The tests of the harness build a fake tool in `toolcontract/conformance/internal/faketool`. The link
  flag `-X main.bug=<rule>` makes it break one rule, and the case of each rule must fail on it.
