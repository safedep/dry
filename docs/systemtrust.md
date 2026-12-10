# System trust

Package `systemtrust` checks that only a system account controls a managed file. A managed file
governs every account of a machine: the shared managed file of SafeDep Cloud, the endpoint id file,
or the managed config of a tool. A tool obeys such a file only when the check passes. Otherwise a
standard user can plant the file and make the machine look managed.

```go
if err := systemtrust.RequireManagedFile(path); err != nil {
	// Do not obey the file. Show the error and the fix.
	return fmt.Errorf("%s does not apply: %w. %s", path, err, systemtrust.Remedy(path, err))
}
data, err := os.ReadFile(path)
```

## Rules

The system account is root on Linux and macOS, and `Administrators` or `SYSTEM` on Windows.

- A system account owns the file, the folder of the file and the folder above that folder.
- No other account can write the file or its folder. No other account can create an entry in the
  folder of the file, also when the folder is sticky. Otherwise another account can create the
  file before the system account does.
- No other account can remove, rename or replace the folder of the file. Other accounts can
  create an entry in the folder above it. `%ProgramData%` on Windows lets every user create a
  folder, and a sticky folder on Linux and macOS lets every user create an entry. In both, a user
  cannot rename or remove the entry of another account.
- The path is a regular file.
- On Linux and macOS, root owns each folder from `/` down to the file, and no group or other
  account can write it. The rule applies also to a group with the id 0.
  - A sticky folder above the folder of the file is accepted, because only the owner of an entry
    can rename or remove it.
  - A link is followed only when root owns it. Its target must pass the same check. No other
    account can create an entry in the folder of the target file.
  - A folder on a read-only mount can have write bits, for example the folder of a Kubernetes
    ConfigMap volume. A file on a read-only mount gets no such exception.
  - The check cannot see the source of a mount. When the source of a read-only bind mount is a
    folder that another account can write on the host, that account can change an entry under
    the mount. Mount a managed file read-only only from a source that root controls. The kubelet
    controls the source of a ConfigMap volume.
  - The check does not read a macOS ACL. Only root can set an ACL on a path that root owns.
- On Windows, the file and the two folders are not a link or a junction. The check reads the
  owner and the DACL through a handle that does not follow a reparse point.
  - No allow entry of the DACL of the file or its folder gives an account other than
    `Administrators` or `SYSTEM` a write or a delete right.
  - No allow entry of the DACL of the folder above gives such an account a right to delete or
    rename an entry, or to change the owner or the DACL. A right to create an entry is accepted.
  - A deny entry and an inherit-only entry do not change the result. An inherited entry counts.
  - A missing DACL fails, because it gives every account full access. An entry of a type that
    the check does not evaluate, such as a conditional entry, fails.
  - The check reads three levels only: the file, its folder and the folder above. It does not
    read a folder higher up. For `%ProgramData%\safedep\cloud.yml` that folder is the root of
    the volume. Its owner and its DACL change between Windows versions and installs, so a fixed
    rule there can refuse a valid machine. On a default install, a standard user cannot rename
    or delete `%ProgramData%`. An install that gives other accounts that right is not safe.
- On another OS, no file passes.

## Errors

| Error | Meaning | Fix (`Remedy`) |
| --- | --- | --- |
| wraps `ErrNotSystemControlled` | another account can change the path, or the path is not a regular file, or the path is a link or a junction that the check refuses | make the system account the owner and remove write access for other accounts |
| wraps `fs.ErrPermission` | the account cannot inspect the file or a folder above it | give every account read access to the file and search access to the folders |
| wraps `fs.ErrNotExist` | the file or a folder above it does not exist | none. A caller checks that the file is present first |

- The error names the path that fails.
- `Remedy(path, err)` picks the text from the kind of the error. A caller does not need to test
  the kind.

## Use

- Check the file before you read it. The check of the folders makes sure that no other account
  can replace the file between the check and the read.
- `cloud/managed`, `cloud.ReadKeyStorage` and `endpointsync.ResolveManagedEndpointID` use the check.
  See [cloud-managed.md](cloud-managed.md) and [cloud-endpoint-sync.md](cloud-endpoint-sync.md).
