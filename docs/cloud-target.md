# Cloud Target

`cloudtarget.Resolve` returns the tenant and the SafeDep API address that a tool must use with its
login. The cloud config file wins over the login, so that the policy and the events of one machine
never split across two tenants. The tool passes the `managed.Load` snapshot that its cloud gate
reads, so both see the same files.

A tool such as vet makes these calls in this order:

```go
snap := managed.Load()

// The address needs no login. The exchange of a workload credential must go
// to the same host as the data plane, so the resolver gets it first.
addr, _, err := cloudtarget.DataPlaneAddr(snap)
if err != nil {
	return err
}
resolver, err := cloud.NewDefaultCredentialResolver(cloud.CredentialTypeAPIKey,
	cloud.WithWorkloadExchangeAddr(addr))
if err != nil {
	return err
}
defer resolver.Close()
creds, err := resolver.Resolve()
if err != nil {
	return err
}

target, err := cloudtarget.Resolve(snap, creds)
var mismatch *cloudtarget.TenantMismatchError
switch {
case errors.As(err, &mismatch):
	// Show the error. Send no event and no sighting with this login.
	// A tool that still runs dials mismatch.DataPlaneAddr.
	return mismatch
case err != nil:
	return err
}

client, err := cloud.NewDataPlaneClientWithOptions("vet", creds, cloud.WithDataPlaneAddr(target.DataPlaneAddr))
if err != nil {
	return err
}
transport := endpointsync.NewGrpcTransport(client.Connection())
```

`cloudtarget.DataPlaneAddr` returns the address by the rules of `Resolve`, with no login.
`Target.DataPlaneAddr` is the same address. The tool passes it to the workload identity exchange with
`cloud.WithWorkloadExchangeAddr`, and to the client with `cloud.WithDataPlaneAddr`. The exchange, the
refresh and the revocation of a workload credential then go to the same host as the data plane.
Without the options the client and the exchange dial the variable or the default, and a
`cloud.endpoint_url` of the shared managed file has no effect. A sync
client, such as `endpointsync` or `configsync`, takes a transport that the tool builds on the
connection of that client.

| Value | Managed mode | User mode | Unconfigured or `invalid_config` mode |
| --- | --- | --- | --- |
| Tenant | `cloud.tenant` of the shared managed file, else the login | `cloud.tenant` of the user cloud file | the login |
| API address | `cloud.endpoint_url` of the shared managed file, else `api.safedep.io:443` | `SAFEDEP_CLOUD_DATA_ADDR`, else `api.safedep.io:443` | `SAFEDEP_CLOUD_DATA_ADDR`, else `api.safedep.io:443` |

## Rules

- Managed mode never reads `SAFEDEP_CLOUD_DATA_ADDR`. A user can set the variable, and it must not
  send the key and the events of the managed tenant to another host. With no `cloud.endpoint_url`
  the address is `api.safedep.io:443`.
- In the other modes the default address is `SAFEDEP_CLOUD_DATA_ADDR`, else `api.safedep.io:443`,
  as `cloud.NewDataPlaneClient` dials.
- The address takes the host and the port of `cloud.endpoint_url`, with 443 as the default port.
- A file that names a tenant other than the tenant of the login gives a `*TenantMismatchError`. It
  wraps `ErrTenantMismatch` and names the file, both tenants and the source of the login. It also
  holds `DataPlaneAddr` and `DataPlaneAddrSource`, as `Target` holds them on success.
- After a mismatch the tool sends no event and no sighting with that login, so the events of one
  machine do not split across two tenants. A tool that still runs, as `vet endpoint audit` does,
  dials the `DataPlaneAddr` of the error.
- `Resolve` checks `cloud.endpoint_url` before the tenants. A URL that is not valid is an error also
  when the tenants differ.
- The tenants must match exactly. The function does not fold the case.
- `TenantSource`, `DataPlaneAddrSource` and `File` say what decided each value, so a tool can name the
  file in a message.
- In `invalid_config` mode the login decides, and the tool reports `Snapshot.Err` itself.
- `cloudtarget` is a package of its own. It joins `cloud`, which holds the login, and
  `cloud/managed`, which reads the files. The tests of `cloud/managed` import `cloud`, so `cloud`
  cannot import `cloud/managed`.
