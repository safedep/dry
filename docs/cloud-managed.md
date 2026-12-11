# Cloud Managed

Package `cloud/managed` decides how a machine links to SafeDep Cloud. Every SafeDep tool calls it, so that
all tools on one machine agree on the mode. The mode comes from files only.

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
