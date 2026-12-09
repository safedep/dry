package endpointsync

import (
	"maps"

	controltowerv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/controltower/v1"
	"github.com/safedep/dry/environment"
)

// InvocationContext returns the invocation context of an event with the CI
// job, the Kubernetes Pod and the agent of env. Every tool must send these
// fields in one form, so that SafeDep Cloud links the events of one CI run or
// one agent session across tools. The tool sets the other fields, such as the
// command and the working directory. A nil env gives an empty context.
func InvocationContext(env *environment.Environment) *controltowerv1.EndpointInvocationContext {
	ctx := &controltowerv1.EndpointInvocationContext{}

	if ci, ok := env.CI(); ok {
		c := &controltowerv1.EndpointCIContext{}
		c.SetProvider(ciProviders[ci.Provider])
		c.SetRunId(ci.RunID)
		c.SetRepository(ci.Repository)
		c.SetBranch(ci.Branch)
		c.SetCommitSha(ci.CommitSHA)
		c.SetActor(ci.Actor)
		c.SetPrNumber(ci.PRNumber)
		if len(ci.Metadata) > 0 {
			c.SetMetadata(maps.Clone(ci.Metadata))
		}
		ctx.SetCi(c)
	}

	if k, ok := env.Kubernetes(); ok {
		c := &controltowerv1.EndpointKubernetesContext{}
		c.SetCluster(k.Cluster)
		c.SetNamespace(k.Namespace)
		c.SetWorkloadName(k.WorkloadName)
		c.SetWorkloadKind(kubernetesWorkloadKinds[k.WorkloadKind])
		c.SetPodName(k.PodName)
		c.SetPodUid(k.PodUID)
		ctx.SetKubernetes(c)
	}

	if a, ok := env.Agent(); ok {
		c := &controltowerv1.EndpointAgentContext{}
		c.SetAgentName(string(a.Name))
		c.SetSessionId(a.SessionID)
		ctx.SetAgent(c)
	}

	return ctx
}

// ciProviders maps a provider to the API. A provider that a tool adds and
// that the API does not list is UNSPECIFIED.
var ciProviders = map[environment.CIProvider]controltowerv1.EndpointCIProvider{
	environment.CIProviderGitHubActions: controltowerv1.EndpointCIProvider_ENDPOINT_CI_PROVIDER_GITHUB_ACTIONS,
}

// kubernetesWorkloadKinds maps KUBE_WORKLOAD_KIND to the API. The value is
// the kind of the Kubernetes API, as the Pod spec sets it. A custom
// controller is UNSPECIFIED.
var kubernetesWorkloadKinds = map[string]controltowerv1.EndpointKubernetesWorkloadKind{
	"Deployment":  controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_DEPLOYMENT,
	"DaemonSet":   controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_DAEMON_SET,
	"StatefulSet": controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_STATEFUL_SET,
	"Job":         controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_JOB,
	"CronJob":     controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_CRON_JOB,
	"ReplicaSet":  controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_REPLICA_SET,
	"Pod":         controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_POD,
}
