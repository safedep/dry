# Cloud Managed

Package `cloud/managed` decides how a machine links to SafeDep Cloud. Every SafeDep tool calls it, so that
all tools on one machine agree on the mode. The mode comes from files only.

```go
st, err := managed.Detect()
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
| `managed` | a managed source is present | the first managed source that is present | empty |
| `user` | no managed source, and the user cloud file has a `cloud.tenant` that is not blank | the user cloud file | `cloud.tenant`, with no white space at the start or the end |
| `unconfigured` | no managed source, and no tenant in a user cloud file | empty | empty |

- A managed source wins. `Detect` then does not read the user cloud file, so a broken user cloud
  file on a managed endpoint is no error.
- A managed source that the process cannot check, for example because the OS refuses the check,
  counts as present. A refused check must not let a user setting win on a managed endpoint.
  `Detect` writes a warning to the log once for each such path in a process.
- A user cloud file that is not valid is an error that wraps `cloud.ErrInvalidUserCloudFile`. The
  error names the file and never quotes its content. See [keychain.md](keychain.md) for the rules
  of the user cloud file.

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
- dry checks that a managed source is present. It does not check the owner of the file or of
  its folder. A person who can write the folder can make a managed endpoint.
- On Linux and macOS, only root can write the folders of the table by default.
- On Windows, `BUILTIN\Users` can create folders and files in `%ProgramData%` by default. So a
  standard user can create `%ProgramData%\safedep\cloud.yml` when the folder does not exist. An
  administrator or the installer must create `%ProgramData%\safedep` first. Its ACL must let only
  `Administrators` and `SYSTEM` write. The same folder holds the endpoint id file.
- `cloud.ReadKeyStorage` uses the same sources. On a managed endpoint it returns `keychain` and
  does not read the user cloud file.
