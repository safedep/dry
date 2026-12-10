# Environment

The `environment` package detects where a SafeDep tool runs: the host, such as a CI runner or a
Kubernetes Pod, and the AI agent that started the process, such as Claude Code. pmg, vet and the
other tools read the same signals in the same way, so they agree on the environment and on the
endpoint id that it gives.

The package reads the process environment, the host name and local files, and makes no network
call. It imports no SafeDep API type.
`cloud/endpointsync` maps the result to the API (see [cloud-endpoint-sync.md](cloud-endpoint-sync.md)).

## Use

```go
env := environment.Detect()

if ci, ok := env.CI(); ok {
    log.Infof("Running in %s for %s", ci.Provider, ci.Repository)
}
if k, ok := env.Kubernetes(); ok {
    log.Infof("Running in Pod %s of %s", k.PodName, k.WorkloadName)
}
switch h := env.Host().(type) { // the most specific host, never nil
case environment.Machine:
    log.Infof("Running on %s (%s/%s)", h.Hostname, h.OS, h.Arch)
}
if agent, ok := env.Agent(); ok {
    log.Infof("Started by %s", agent.Name)
}

// The endpoint id and the invocation context of a cloud event.
id, err := endpointsync.ResolveEndpointID(cfg.Cloud.EndpointID, env)
inv := endpointsync.InvocationContext(env)
```

Call `Detect` once at the start of a command and pass the result on. A nil `*Environment` is the
machine alone, with no agent.

A test builds the environment that it needs with `environment.New(hosts...)`. `New` runs no
detector. It keeps the given hosts in order, adds the machine last and has no agent, so the test
gives the same result on a laptop, on a CI runner and in a Kubernetes Pod.

## Hosts

A host is a place that a tool runs on. It implements `Host`:

```go
type Host interface {
    Kind() HostKind
    EndpointID() string // empty when the host has no stable name
}
```

`Detect` keeps every host that it finds, in this order: the detectors of the tool, the CI
providers, Kubernetes, the machine. A CI job can run in a Pod, and both hosts are then in
`env.Hosts()`. `env.Host()` returns the first host, which is the most specific one.
`ResolveEndpointID` takes the id of the first host whose `EndpointID` is not empty.

### Machine

The machine (`machine`) is always the last host. On a laptop, a desktop or a server it is the only
host. It holds the host name, `runtime.GOOS` and `runtime.GOARCH`. Its `EndpointID` is empty, so the
endpoint id falls back to the machine id, which `cloud/endpointidentity` reads.

`machine` means "no more specific host", not "a workstation". A CI runner or a Pod that no detector
knows is also the machine alone. SafeDep Cloud does not get the kind: the invocation context of an
event has no field for it.

### CI

| Provider | Detected when | Endpoint id |
| --- | --- | --- |
| GitHub Actions | `GITHUB_ACTIONS` and `GITHUB_RUN_ID` are set | `gh:<GITHUB_REPOSITORY>` on a hosted runner (`RUNNER_ENVIRONMENT=github-hosted`) |

- The machine id of a hosted runner changes on each job, so each job would make a new endpoint. A
  hosted runner gets an id that names the repository.
- A self-hosted runner gets no id. It is a persistent machine with a stable machine id, and it
  builds many repositories. An ephemeral self-hosted fleet sets `SAFEDEP_ENDPOINT_ID`.
- The id prefix of a provider must not change, because SafeDep Cloud stores the endpoints under the
  id.
- `CI` holds the run, the repository, the branch, the commit, the actor and the pull request
  number. `Metadata` holds the other values of the provider, such as the workflow and the job.

A new provider is one entry in `ciProviders` and in `ciProviderOrder` in `environment/ci.go`, with
its id prefix and a `read` function. Add its value to the API enum and to the map in
`cloud/endpointsync/invocation.go` too.

### Kubernetes

`Detect` finds a Pod from `KUBERNETES_SERVICE_HOST`, the service account namespace file, or
`KUBE_NAMESPACE` with `KUBE_POD_NAME` or `KUBE_WORKLOAD_NAME`. A namespace alone is not enough,
because a person can set `KUBE_NAMESPACE` for kubectl on a laptop.

| Field | From |
| --- | --- |
| `Cluster` | `KUBE_CLUSTER_NAME` |
| `Namespace` | the service account namespace file, else `KUBE_NAMESPACE` |
| `PodName` | `KUBE_POD_NAME`, else the host name |
| `WorkloadName` | `KUBE_WORKLOAD_NAME`, else derived from the Pod name |
| `WorkloadKind` | `KUBE_WORKLOAD_KIND`, the kind of the Kubernetes API such as `Deployment` |
| `PodUID` | `KUBE_POD_UID` |

The endpoint id is `k8s:<cluster>/<namespace>/<workload>`, or `k8s:<namespace>/<workload>` with no
cluster. All replicas of one workload share the id.

- With no `KUBE_WORKLOAD_NAME`, the detector removes the generated suffix of a Deployment,
  StatefulSet, Job, CronJob or DaemonSet Pod name. It logs a warning when it finds no known suffix.
- With `KUBE_WORKLOAD_KIND=DaemonSet`, the detector removes only the random suffix of five
  characters, which is the form of a DaemonSet Pod.
- With `KUBE_WORKLOAD_KIND=StatefulSet`, the detector removes only the ordinal. The StatefulSet
  `db-245678` with the Pod `db-245678-24567` keeps its whole name.
- With no `KUBE_WORKLOAD_KIND`, a StatefulSet whose name ends in a segment of 6 to 10 characters of
  the generated alphabet or a number, such as `db-245678`, must set `KUBE_WORKLOAD_KIND` or
  `KUBE_WORKLOAD_NAME`. An ordinal of five characters from the generated alphabet, such as `24567`,
  has the form of the random suffix of a Deployment Pod. The Pod `db-245678-24567` then gives `db`,
  and the Pod `db-245678-24570` gives `db-245678`, so the replicas get two ids.
- With `KUBE_WORKLOAD_KIND=Pod`, the workload name is the Pod name. Two bare Pods `worker-1` and
  `worker-2` get two ids.
- With no `KUBE_WORKLOAD_KIND`, a DaemonSet whose name ends in `-<number>`, such as `scanner-2026`,
  or in a segment of 6 to 10 characters of the generated alphabet, such as `scanner-bcdfgh`, must
  set `KUBE_WORKLOAD_KIND` or `KUBE_WORKLOAD_NAME`. Its Pod name has the form of a CronJob Pod or a
  Deployment Pod, and the detector would remove the segment.
- A `/` in the cluster, the namespace or the workload name becomes `%2F`, and a `%` becomes `%25`.
  These values can come from free-text variables. Two different workloads always give two
  different ids. A name with neither character stays as it is.

## Agents

An agent is the AI agent that started the process. `Detect` keeps the first agent that it finds:
the detectors of the tool, then the built-in ones. One process has one agent.

| Agent | Detected when | Session |
| --- | --- | --- |
| Claude Code (`claude-code`) | `CLAUDECODE=1` | `CLAUDE_CODE_SESSION_ID` |

The agent names are the agent names of the SafeDep API.

## A host or an agent of a tool

A tool can detect a host or an agent that dry does not know. It implements `HostDetector` or
`AgentDetector` and passes it to `Detect`. The detectors of the tool run before the built-in
detectors.

```go
type vdiHost struct{ pool string }

func (h vdiHost) Kind() environment.HostKind { return "vdi" }
func (h vdiHost) EndpointID() string         { return "vdi:" + h.pool }

type vdiDetector struct{}

func (vdiDetector) DetectHost() (environment.Host, bool) {
    pool := os.Getenv("VDI_POOL")
    return vdiHost{pool: pool}, pool != ""
}

env := environment.Detect(environment.WithHostDetectors(vdiDetector{}))
```

`ResolveEndpointID` reports the `Kind` of the host as the source of the id, here `vdi`. A new host
type must not use a built-in kind or a source name of `endpointsync`: `ci`, `kubernetes`, `machine`,
`tool`, `variable` or `file`. A detector can return the `CI` or the `Kubernetes` type, but not a
`Machine`, because `Detect` adds the machine. A detector returns
`nil, false` when it finds no host, and `env.CI()` and `env.Kubernetes()` find a `CI` or a `*CI`. Move a
detector into dry when a second tool needs it, so that every tool reads it in one way.

A tool can return the `CI` type for a provider that dry does not know. `env.CI()` finds it, and
`InvocationContext` sends it with the provider `UNSPECIFIED`. Its `EndpointID` is empty, because the
id prefix of a provider is a rule of dry.
