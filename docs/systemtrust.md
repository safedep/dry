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

## Check the binary of a tool

`RequireSystemBinary(path)` checks that only a system account can replace the binary of a tool. It
applies the rules of `RequireManagedFile`. On Windows it also accepts `TrustedInstaller` as the owner
and as a writer of the file, its folder and the folder above. `TrustedInstaller` owns `Program Files`
and has full control of each folder that an MSI installs there. A standard user cannot act as
`TrustedInstaller`.

- Use it for the binary of a tool, such as the update clause of `managed.Quiet`.
- Do not use it for a managed file. `TrustedInstaller` is not the account of IT, so a file that it
  owns does not make a machine managed.

## Write a system file

The writer side gives a file that passes the check of every reader. The SafeDep CLI and pmg write the
shared managed file and their other system files with it.

```go
res, err := systemtrust.PrepareSystemDir("/etc/safedep")
if err != nil {
	return err // the entry at the path cannot move aside, or the result still fails the check
}
if res.MovedAside != "" {
	// Report it: the entry at the path was not safe, and it now has this name.
}
changed, err := systemtrust.WriteSystemFile("/etc/safedep/cloud.yml", data)
```

### PrepareSystemDir

`PrepareSystemDir(path)` creates the folder, or makes it safe, so that only a system account controls
it. The folder above must exist, and only a system account may replace it. `PrepareSystemDir` does not
create or change that folder. It returns a `Prepared`: `Changed` says whether it created, moved or
changed a folder, and `MovedAside` is the new path of a folder, a file or a link that moved aside.

| Folder at the path | Linux and macOS | Windows |
| --- | --- | --- |
| none | a new folder: owner root, group 0 (wheel on macOS), mode `0755` | a new folder with the protected DACL `O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)`, set in the call that creates it |
| root does not own it | moves aside, and a new folder takes its place | |
| root owns it, but other accounts can change it | a repair in place: the group stays, no write bit for the group and other accounts, other bits kept, such as the setgid bit. On macOS the ACL is removed | |
| fails the check of a system folder | | moves aside, and a new folder takes its place |
| passes the check | no change | no change, or a read entry for `Users` when `Users` cannot read it. The other entries stay. A deny entry that still stops `Users` is an error |
| a link that root owns to a folder that passes the check | an error, and no change: a configuration tool can own the folder | |
| a link, a junction or a file | moves aside, and a new folder takes its place | moves aside, and a new folder takes its place |

- An entry moves aside to `<name>.untrusted-<UTC time>-<random>`, as
  `safedep.untrusted-20261211T145200Z-0badcafe`, in the same folder. The random part keeps a name that
  another account created first from blocking each run. The move never replaces an entry at the new
  name: Linux uses `renameat2` with `RENAME_NOREPLACE`, and macOS uses `renamex_np` with `RENAME_EXCL`.
  A file system or a system with no such rename first gets an empty entry of root at the new name,
  which fails when an entry is there. That entry is a folder for a folder, and a file for a file or a
  link, because a rename does not replace a folder with a file. The rename then replaces only that
  entry.
- A file, a link or a junction at the path moves aside as a folder that is not safe does. A standard
  user can create such an entry in `%ProgramData%` on Windows, or in a sticky folder on Linux and macOS.
  A refusal would stop each setup until an administrator deletes the entry. The move renames the link
  or the junction itself and never follows it, so its target does not change. On Linux and macOS the
  open of the path uses `O_NOFOLLOW`. On Windows the handle uses `FILE_FLAG_OPEN_REPARSE_POINT`.
- A folder of another account moves aside and is not repaired. That account can hold the folder open,
  and on Windows the handle can keep a right to delete the folder or to change its DACL. A new owner
  does not take that handle away.
- On Windows the check of a system folder is the check of a managed file on the folder: Administrators
  or SYSTEM own it, and no allow entry gives another account a right to write, delete or change it. No
  inheritable entry may give such a right to the entries in the folder either. `CREATOR OWNER` is no
  such account. pmg applies the same rule to its folders, so pmg and dry agree on one folder.
- On Windows a folder that fails the check moves aside also when Administrators own it. A new DACL in
  place would apply to the entries in the folder and strip the inherited entries that let a user write
  them, so a file that the user wrote would look like a file of the system.
- On Windows the move goes through a handle that does not follow a link or a junction, so it moves the
  folder that the check read. The folder of another account can refuse `READ_CONTROL` to
  Administrators. The right to delete an entry of the folder above still gives `DELETE`, so the folder
  moves aside. A folder that refuses every right to Administrators does not open that way, because
  `CreateFile` also asks for `SYNCHRONIZE`. The setup then opens it with the backup and restore
  privileges of an administrator, and the folder moves aside. A process without these privileges stops,
  changes nothing, and names the commands that take the folder back: `takeown /f <folder> /r /d y`, then
  `rmdir /s /q <folder>`.
- On Windows a program can hold the folder open and refuse `DELETE` to other handles. A folder that
  passes the check is still read and kept. A folder that fails the check cannot move, so the setup
  stops and changes nothing.
- On Linux and macOS the owner comes from the open handle of the folder, not from its path. A sticky
  folder above passes the check, and the owner of an entry there can rename it or create it again.
  When a folder appears at the path after the move, `PrepareSystemDir` refuses it and does not make
  root its owner.
- A repair in place keeps the entries in the folder as they are. Each file keeps its own owner and
  mode, and a reader checks each file with `RequireManagedFile`.
- On macOS the check of the folder above does not read its ACL. An ACL that lets another account
  delete or add an entry there lets that account rename the folder. Only root can set an ACL on a
  folder that root owns.
- When the entry cannot move, `PrepareSystemDir` changes nothing and returns an error that names it.
  The person closes the programs that use it, or deletes it, and runs the setup again.
- Known limit on Windows: a folder does not move while a program holds a file in it open. A standard
  user can create a folder that fails the check, open a file in it, and keep the file open. The setup
  then stops with an error and changes nothing until that program closes the file. The person stops
  the program, or signs the user out, and runs the setup again.
- The folder lets every account read the files in it. Do not use it for the folder of the API key.
  That folder must not inherit the read entry of `Users`.

### WriteSystemFile

`WriteSystemFile(path, data)` writes a file that every account reads and only a system account
changes.

- It prepares only the folder of the file, and only when that folder does not exist. An existing
  folder must already pass the check, or the write fails with an error that wraps
  `ErrNotSystemControlled`. `WriteSystemFile` does not move or change an existing folder, because the
  folder can hold the files of other programs, such as `/usr/local/bin`. A caller that owns the folder
  calls `PrepareSystemDir` first. On macOS the existing folder must also have no ACL, because a new
  file takes the inheritable entries of its folder before the write sets its owner and mode.
  `PrepareSystemDir` removes the ACL.
- It writes the file only when it differs: other bytes, or an owner, a group or a mode other than root,
  0 and `0644` on Linux and macOS, an ACL on macOS, or on Windows an ACL that fails the check or does
  not let `Users` read the file. A write of the same
  bytes changes the time of the file, and on macOS that starts each launchd job that watches the path.
  So a second run with the same bytes writes nothing.
- It never replaces a link at the path and never writes its target. A configuration tool, such as the
  `environment.etc` option of NixOS, links the file to a target that it owns. A link at the path is an
  error that tells the person to change the target with that tool, or to delete the link.
- The write goes to a temporary file in the same folder. The temporary file gets the owner and the
  mode, or on Windows the protected DACL `O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;BU)`, before a
  rename replaces the path. The default owner of a file that an administrator creates can be the
  account and not `Administrators`, so the descriptor sets the owner.
- It reports whether it created the folder or wrote the file, so a setup report can say
  `changed: false` on a second run. It checks the result with `RequireManagedFile`.

Both functions run as root or as an elevated administrator. On another OS they return an error that
wraps `errors.ErrUnsupported`.
