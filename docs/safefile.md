# Safe file

Package `safefile` reads and writes the files that a tool keeps in its own folders: caches,
credentials, receipts and installed binaries. Another user or program can place a symbolic link or a
special file at such a path. Use this package for these files. Do not write a temporary file and a
rename of your own.

```go
data, err := safefile.ReadRegular(path)  // refuses a link, a FIFO and a device
err = safefile.WriteFile(path, data, 0o600)
```

## Rules

- A read (`OpenRegular`, `ReadRegular`, `SHA256`) refuses a symbolic link and a special file with an
  `*UnsafeFileError`. On Unix the open uses `O_NOFOLLOW`. On Windows it compares the file that it
  opened with the result of `Lstat`.
- A write (`WriteFile`, `WriteFileFrom`) writes a temporary file in the same folder, syncs it and
  renames it over the path. A reader sees the old or the new bytes and never a part. The rename
  replaces a link at the path and never writes through it. On Windows the rename tries again for a
  short time when a reader holds the file open.
- `WriteFileFrom` runs the `verify` function of the caller before the rename. An installer uses it
  to check the digest of the bytes that it copied. When `verify` fails, the path keeps its old file.
- Each temporary file starts with `TempPrefix`. A process that stops during a write leaves one. A
  caller that cleans its folder removes old files with this prefix.
- `MkdirPrivate` creates a folder with the mode `0700`. It refuses a link or a file at the path,
  and an empty path.
- `RemoveIn(dir, path)` removes a file or a link in `dir` through an `os.Root`. It never removes
  the target of a link, and it refuses a path through a folder that turned into a link.
- On Windows the mode sets only the read-only flag, so a write keeps the default mode there.
