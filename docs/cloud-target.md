# Cloud Target

`cloudtarget.Resolve` returns the tenant and the SafeDep API address that a tool must use with its
login. The cloud config file wins over the login, so that the policy and the events of one machine
never split across two tenants. The tool passes the `managed.Load` snapshot that its cloud gate
reads, so both see the same files.

```go
snap := managed.Load()
target, err := cloudtarget.Resolve(snap, creds)
var mismatch *cloudtarget.TenantMismatchError
if errors.As(err, &mismatch) {
	// Show the error. Make no call with this login.
}
```

| Value | Managed mode | User mode | Unconfigured or `invalid_config` mode |
| --- | --- | --- | --- |
| Tenant | `cloud.tenant` of the shared managed file, else the login | `cloud.tenant` of the user cloud file | the login |
| API address | `cloud.endpoint_url` of the shared managed file, else the default | the default | the default |

## Rules

- The default address is `SAFEDEP_CLOUD_DATA_ADDR`, else `api.safedep.io:443`, as
  `cloud.NewDataPlaneClient` dials. `cloud.endpoint_url` wins over the variable, because a user can
  set the variable. The address takes the host and the port of the URL, with 443 as the default
  port.
- A file that names a tenant other than the tenant of the login gives a `*TenantMismatchError`. It
  wraps `ErrTenantMismatch` and names the file, both tenants and the source of the login. The tool
  never sends the credential of one tenant with the name of another.
- The tenants must match exactly. The function does not fold the case.
- `TenantSource`, `DataPlaneAddrSource` and `File` say what decided each value, so a tool can name the
  file in a message.
- In `invalid_config` mode the login decides, and the tool reports `Snapshot.Err` itself.
- `cloudtarget` is a package of its own. It joins `cloud`, which holds the login, and
  `cloud/managed`, which reads the files. The tests of `cloud/managed` import `cloud`, so `cloud`
  cannot import `cloud/managed`.
