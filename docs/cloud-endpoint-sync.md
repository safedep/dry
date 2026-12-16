# Cloud Endpoint Sync

Reliable event sync from SafeDep endpoint tools (PMG, Gryph, etc.) to SafeDep Cloud. Events are
persisted locally in a SQLite WAL, then delivered in batches via gRPC when the tool explicitly
triggers sync.

## Quick Start

```go
import (
    "context"

    "github.com/safedep/dry/cloud"
    "github.com/safedep/dry/cloud/endpointsync"
)

// 1. Resolve credentials (reads SAFEDEP_API_KEY, SAFEDEP_TENANT_ID)
resolver, err := cloud.NewEnvCredentialResolver()
if err != nil {
    log.Fatal(err)
}
creds, err := resolver.Resolve()
if err != nil {
    // No credentials configured, skip sync
    return
}

// 2. Create cloud connection
cloudClient, err := cloud.NewDataPlaneClient("pmg", creds)
if err != nil {
    log.Fatal(err)
}
defer cloudClient.Close()

// 3. Create sync client
transport := endpointsync.NewGrpcTransport(cloudClient.Connection())
identity := endpointsync.NewEndpointIdentityResolver(
    endpointsync.WithEndpointID("my-machine"),  // optional, falls back to hostname
)

syncClient, err := endpointsync.NewSyncClient("pmg", "1.2.3", transport, identity)
if err != nil {
    log.Fatal(err)
}
defer syncClient.Close()
```

## Emitting Events

`Emit()` writes an event to the local SQLite WAL and returns immediately. No network I/O. The tool
is never blocked by sync.

```go
import (
    controltowerv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/controltower/v1"
    packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
)

// Create an event (pre-fills event_id, tool_name, tool_version, timestamp)
event, err := syncClient.NewEvent()
if err != nil {
    log.Fatal(err)
}

// Set invocation context (same for all events in one command execution)
event.InvocationId = "inv-abc-123"
event.InvocationContext = &controltowerv1.EndpointInvocationContext{
    WorkingDirectory: "/home/dev/my-project",
    Command:          "npm install lodash",
}

// Set the tool-specific payload
event.PmgEvent = &controltowerv1.PmgEvent{
    EventType: controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
    SessionSummary: &controltowerv1.PmgSessionSummary{
        PackageManager: controltowerv1.PmgPackageManager_PMG_PACKAGE_MANAGER_NPM,
        FlowType:       controltowerv1.PmgFlowType_PMG_FLOW_TYPE_GUARD,
        TotalAnalyzed:  150,
        AllowedCount:   149,
        BlockedCount:   1,
        Outcome:        controltowerv1.PmgSessionOutcome_PMG_SESSION_OUTCOME_BLOCKED,
    },
}

// Persist to WAL
if err := syncClient.Emit(ctx, event); err != nil {
    if errors.Is(err, endpointsync.ErrWALFull) {
        // WAL is full, sync needs to run. Tool continues normally.
        log.Warn("Sync WAL is full, events will be dropped until sync runs")
    } else {
        log.Errorf("Failed to emit event: %v", err)
    }
}
```

### Emitting Multiple Events

All events from the same tool invocation share an `InvocationId`:

```go
invocationID := uuid.New().String()

// Session summary
summary, _ := syncClient.NewEvent()
summary.InvocationId = invocationID
summary.PmgEvent = &controltowerv1.PmgEvent{
    EventType:      controltowerv1.PmgEventType_PMG_EVENT_TYPE_SESSION_SUMMARY,
    SessionSummary: &controltowerv1.PmgSessionSummary{ /* ... */ },
}
syncClient.Emit(ctx, summary)

// Blocked package decision
decision, _ := syncClient.NewEvent()
decision.InvocationId = invocationID
decision.PmgEvent = &controltowerv1.PmgEvent{
    EventType: controltowerv1.PmgEventType_PMG_EVENT_TYPE_PACKAGE_DECISION,
    PackageDecision: &controltowerv1.PmgPackageDecision{
        PackageVersion: &packagev1.PackageVersion{
            Package: &packagev1.Package{
                Ecosystem: packagev1.Ecosystem_ECOSYSTEM_NPM,
                Name:      "evil-package",
            },
            Version: "1.0.0",
        },
        Action:     controltowerv1.PmgPackageAction_PMG_PACKAGE_ACTION_BLOCKED,
        AnalysisId: "analysis-abc-123",
        IsMalware:  true,
        IsVerified: true,
    },
}
syncClient.Emit(ctx, decision)
```

## Syncing Events

`Sync()` delivers pending events from the WAL to SafeDep Cloud. Call it explicitly when the tool is
ready to sync. Events are sent in batches (default: 100 per batch).

The server reports a failure per event only when a retry cannot fix it. It fails the whole RPC for a
failure that a retry can fix, and the events stay pending. So `Sync()` drops every event that the
server reports as failed, except `EVENT_ERROR_CODE_QUOTA_EXCEEDED`. That event stays pending for the
next `Sync()`, and a batch that holds only such events stops the sync round.

A tenant with no entitlement for endpoint sync fails the whole RPC with `PermissionDenied` and the
reason `ERROR_REASON_ENTITLEMENT_NOT_AVAILABLE`. A retry cannot fix that, and an expired
subscription would fill the WAL until `Emit()` returns `ErrWALFull`. So `Sync()` drops every pending
event of the WAL, writes one warning with the count, and returns an error that wraps
`ErrNotEntitled`.

- `Sync()` matches on the reason, not on the code alone. A `PermissionDenied` with no reason or with
  another reason, such as a key with no role, keeps the events pending, as every other RPC error does.
- The circuit breaker counts an entitlement denial as a success, because a healthy server sent it.
  So the breaker stays closed, and the first `Sync()` after a renewal sends at once.

```go
// Sync with a timeout
ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
defer cancel()

synced, err := syncClient.Sync(ctx)
if err != nil {
    log.Warnf("Sync incomplete: %v (synced %d events)", err, synced)
} else {
    log.Infof("Synced %d events", synced)
}
```

## Event Dedup

A tool can declare event dedup rules. Identical events collapse inside a time
window, before the WAL. The sync client persists the first event of a window
at once. Later events with an equal key are counted, and the last one
delivers the count as `DedupContext.repeat_count` when the window closes.
Totals stay exact:
`SUM(repeat_count)`, with an absent `DedupContext` as one, equals the raw
event count.

```go
client, err := endpointsync.NewEventEmitterClient("pmg", "1.2.3",
    endpointsync.WithDedupRules(endpointsync.DedupRule{
        Name:   "pmg-host-observation",
        Window: 15 * time.Minute,
        Key: func(e *servicev1.ToolEvent) ([]string, bool) {
            ho := e.GetPmgEvent().GetHostObservation()
            if ho == nil {
                return nil, false
            }
            return []string{ho.GetHostname(), ho.GetMethod()}, true
        },
    }),
)
```

- Rules are evaluated in declaration order. The first rule that returns
  ok=true claims the event. Events that match no rule sync unchanged.
- Client construction fails on an empty or duplicate rule name, a nil key
  function, or a window below one millisecond.
- `Sync()` and `Close()` flush closed windows. Each state row records its
  own expiry, so any client that opens the WAL flushes it on time, and a
  removed rule's count delivers at that recorded expiry.

## Check-In

`CheckIn(ctx)` reports that the endpoint is present, with no events. The tool decides when to call
it. An `Unimplemented` error means an older server, so treat it as a soft failure.

`CheckInWithOptions(ctx, opts...)` adds data to the same request. With no option, it sends the
request of `CheckIn`. `CheckIn` keeps its signature, because callers pass it as a
`func(context.Context) error` value.

```go
err := syncClient.CheckInWithOptions(ctx,
    // The cloud policy state of one tool. Each call adds one state.
    endpointsync.WithToolPolicy(toolPolicyState),

    // The "managed/" and "reported/" labels of the endpoint.
    endpointsync.WithLabels(endpointsync.ReportedLabels()),
)
```

`ReportedLabels()` returns `reported/os` and `reported/arch` with the values of `runtime.GOOS` and
`runtime.GOARCH`, as `darwin` and `arm64`. A policy can select endpoints by these labels, so every
tool sends them through this function, and the policy fetch of `cloud/configsync` sends the same
labels. See [cloud-configsync.md](cloud-configsync.md).

## Configuration Options

```go
syncClient, err := endpointsync.NewSyncClient("pmg", "1.2.3", transport, identity,
    // Events per batch (default: 100, max: 100)
    endpointsync.WithBatchSize(50),

    // Max pending events in WAL before Emit() returns ErrWALFull
    // (default: 100,000)
    endpointsync.WithMaxPending(50000),

    // Override WAL path (default: os.UserConfigDir()/safedep/<name>/sync.db)
    endpointsync.WithWALPath("/custom/path/sync.db"),

    // Collapse identical events inside a time window (see Event Dedup)
    endpointsync.WithDedupRules(rules...),
)
```

## Credential Resolution

The `cloud` package provides credential resolvers:

```go
// From environment variables (SAFEDEP_API_KEY, SAFEDEP_TENANT_ID)
resolver, err := cloud.NewEnvCredentialResolver()

// Chain multiple resolvers (first success wins)
chain := cloud.NewChainCredentialResolver(keychainResolver, envResolver)
creds, err := chain.Resolve()
```

## Endpoint Identity

The identity resolver determines how this endpoint is identified in SafeDep Cloud:

```go
// Operator-provided identifier
identity := endpointsync.NewEndpointIdentityResolver(
    endpointsync.WithEndpointID("bilbo-macbook"),
)

// No identifier -- falls back to hostname
identity := endpointsync.NewEndpointIdentityResolver()
```

The resolver automatically collects:

- OS and architecture (from `runtime.GOOS`, `runtime.GOARCH`)
- Hostname
- Machine ID (HMAC-SHA256 hash of OS-provided hardware UUID, unique per machine)

With `WithEndpointID`, the Machine ID is `endpointidentity.MachineID(id)`: the hex HMAC-SHA256 of
the configured ID with the key `safedep`. The `cloud/endpointidentity` package imports only the
standard library. Under a workload credential, SafeDep Cloud calls the same function to set the
Machine ID of the credential's endpoint, so an endpoint that an API key created with the same ID
keeps its history. The output is frozen.

### One endpoint id for every tool

Every SafeDep tool on one endpoint must send the same endpoint id. Otherwise SafeDep Cloud shows one
machine as many endpoints. A tool detects its environment with the `environment` package (see
[environment.md](environment.md)), resolves the id with `ResolveEndpointID`, and passes it to
`WithEndpointID`:

```go
env := environment.Detect()
identity := endpointsync.NewDefaultEndpointIdentityResolver(cfg.Cloud.EndpointID, env)

inv := endpointsync.InvocationContext(env) // the CI job, the Kubernetes Pod and the agent
inv.SetCommand(command)
```

`NewDefaultEndpointIdentityResolver` calls `ResolveEndpointID` on each `Resolve`, then builds the
identity with `WithEndpointID`. A tool that also shows where the id comes from, such as in a status
report, calls `ResolveEndpointID` itself and reads `Source`.

With no id from any step, the identity is the host name and the machine id. A host with no machine
id, such as a container with no `/etc/machine-id`, gives an error that wraps `ErrNoMachineID` and
says to set `SAFEDEP_ENDPOINT_ID`.

`ResolveEndpointID` serves an endpoint with no daemon. It takes the first step that gives an id:

| Step | Id | Source |
| --- | --- | --- |
| 1 | the tool's own id: a flag, a tool variable such as `PMG_CLOUD_ENDPOINT_ID`, or a tool config key | `tool` |
| 2 | `SAFEDEP_ENDPOINT_ID` | `variable` |
| 3 | `cloud.endpoint_id` of the user cloud file (`cloud.ReadUserEndpointID`) | `user-cloud-file` |
| 4 | the `EndpointID` of the first host of `env` that has one, in the order of `env.Hosts()` | the `Kind` of the host, such as `ci` or `kubernetes` |
| 5 | empty: the host name and the machine id of the host. The machine is the last host of `env.Hosts()`, and its `EndpointID` is empty | `machine` |

The built-in hosts give these ids. [environment.md](environment.md) has the rules.

| Host | Id |
| --- | --- |
| GitHub Actions, hosted runner | `gh:<GITHUB_REPOSITORY>` |
| Kubernetes Pod | `k8s:<cluster>/<namespace>/<workload>`, or `k8s:<namespace>/<workload>` with no `KUBE_CLUSTER_NAME` |

- Under a workload credential, SafeDep Cloud replaces the endpoint of each request with the endpoint
  of the credential (the `endpoint_id` of the token exchange). A tool resolves and sends its own
  id. It needs no rule for the workload, so a new identity provider needs no change in the tools.
- The tool id is used as given, because a tool already stores its endpoints under that value.
- `SAFEDEP_ENDPOINT_ID` must pass `ValidateEndpointID` when it is set: valid UTF-8, at most 200
  characters, and no white space, control character or format character (Unicode category `Cf`,
  such as a byte order mark or a zero width space). The resolver does not trim it. An invalid
  value is an error that wraps `ErrInvalidEndpointID`. The resolver does not skip to the next
  step, because the machine id would merge a pool of machines that share a cloned machine id.
- An empty `SAFEDEP_ENDPOINT_ID` is the same as an unset one, and the next step applies. The
  resolver writes a debug log line for it. A CI file such as `SAFEDEP_ENDPOINT_ID: ${{ vars.X }}`
  sets it to empty when the CI variable has no value, and that must not stop the check-in of every
  tool.
- `cloud.endpoint_id` of the user cloud file names the endpoint for every tool that a shell or a
  scheduler starts with no `SAFEDEP_ENDPOINT_ID`. The SafeDep CLI writes it at setup with
  `cloud.WriteUserCloudEndpointID`, on a host that nothing else names, such as a container with no
  `/etc/machine-id`. The writer checks the id with `ValidateEndpointID` and keeps every other key
  of the file. `WriteUserCloudFile` keeps the id.
- `cloud.ReadUserEndpointID` gives no id on a managed endpoint, as `cloud.ReadKeyStorage` gives
  `keychain` there (see [cloud-managed.md](cloud-managed.md)). The daemon names a managed
  endpoint, and a file that a user can write must not move it.
- `cloud.ReadUserEndpointID` does not check `cloud.key_storage`. A key storage that is not valid
  stops the credential, and it does not also stop the check-in.
- A user cloud file that cannot be read, or whose `cloud.endpoint_id` fails `ValidateEndpointID`,
  is an error that wraps `cloud.ErrInvalidUserCloudFile`, and `ErrInvalidEndpointID` for a bad id.
  It names the file and `SAFEDEP_ENDPOINT_ID`, and does not quote the value, because a person can
  paste an API key into the file. The resolver does not skip to the next step, for the reason
  above. `SAFEDEP_ENDPOINT_ID` comes before the file, so setting it is the fix.
- A host with an empty id, such as a self-hosted runner, lets the next host apply.
- A host id must pass `ValidateEndpointID`. `KUBE_CLUSTER_NAME` is free text, and a long cluster,
  namespace and workload name can make the id longer than 200 characters. An invalid id is an
  error that wraps `ErrInvalidEndpointID` and names the kind of the host and `SAFEDEP_ENDPOINT_ID`.
  The resolver does not skip to the next host or the machine id, for the reason above.
- A nil `env` has no host. A tool that does not detect passes nil.
- A tool whose config an administrator locks does not call `ResolveEndpointID`. A user sets
  `SAFEDEP_ENDPOINT_ID` and the variables of the hosts, and a user value must not move the
  endpoint. The tool calls `ResolveManagedEndpointID`, as the daemon does (see the next section).

### The endpoint id of a managed endpoint

On a managed endpoint, only the daemon checks in. It calls `ResolveManagedEndpointID`, which reads
the endpoint id file and else uses the machine id. It reads no variable, no CI or Kubernetes host
and no tool id, so a user cannot move the endpoint or merge it with another.

A tool whose config an administrator locks calls `ResolveManagedEndpointID` too, for the same
reason:

```go
var resolved endpointsync.ResolvedEndpointID
var err error
if cfg.Locked {
	resolved, err = endpointsync.ResolveManagedEndpointID()
} else {
	resolved, err = endpointsync.ResolveEndpointID(cfg.Cloud.EndpointID, env)
}
```

| OS | Endpoint id file (`ManagedEndpointIDFilePath`) |
| --- | --- |
| Linux | `/etc/safedep/endpoint-id` |
| macOS | `/Library/Application Support/safedep/endpoint-id` |
| Windows | `%ProgramData%\safedep\endpoint-id`, with the folder from the shell, not from the variable |

- No file: the machine id, with the source `machine`.
- On Windows, a ProgramData folder that the shell does not give is an error.
  `ManagedEndpointIDFilePath` then returns an empty path. The resolver does not guess
  `C:\ProgramData`, because a guess can read a file that a user wrote.
- The resolver removes one leading UTF-8 byte order mark, which PowerShell 5.1
  `Set-Content -Encoding UTF8` writes, and trims white space from the value. It then checks the
  value with `ValidateEndpointID`.
- A file that is invalid, is a symlink or not a regular file, is larger than 4 KiB, or cannot be
  read is an error. The resolver does not fall back to the machine id, because the file names one
  machine of a pool that shares a cloned machine id.
- dry does not write the file. The SafeDep CLI writes it at install, and checks the value with
  `ValidateEndpointID`.
- A file that is present must pass `systemtrust.RequireManagedFile`. A system account must own the
  file and the two folders above it. No other account can write the file or its folder, or
  replace the folder. Otherwise the resolver
  returns an error and never an id. The error wraps the error of the check and names the fix. On
  Windows a standard user can create folders and files in `%ProgramData%`. A planted file would
  move the endpoint of every account. See [systemtrust.md](systemtrust.md).
- The resolver checks the owner before it reads the file. A file that the daemon cannot inspect is
  an error that wraps `fs.ErrPermission`.

## Error Handling

| Error | Meaning | Action |
|-------|---------|--------|
| `ErrWALFull` | WAL has reached MaxPending limit | Run sync, then continue emitting |
| `ErrNotEntitled` | The tenant has no entitlement for endpoint sync. `Sync()` dropped every pending event | Tell the user. Do not retry at once |
| `ErrMissingTransport` | No transport provided to NewSyncClient | Programming error, fix caller |
| `ErrMissingIdentity` | No identity resolver provided | Programming error, fix caller |
| `ErrNoMachineID` | No step names the endpoint, and the resolver cannot read the machine id of the host | Set `SAFEDEP_ENDPOINT_ID`, or write the endpoint id file on a managed endpoint |
| `ErrWALOpen` | SQLite database cannot be opened | Check file permissions, disk space |
