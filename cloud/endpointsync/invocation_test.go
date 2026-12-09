package endpointsync

import (
	"testing"

	controltowerv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/controltower/v1"
	"github.com/safedep/dry/environment"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type fixedAgentDetector struct{ agent environment.Agent }

func (d fixedAgentDetector) DetectAgent() (environment.Agent, bool) { return d.agent, true }

// SafeDep Cloud links the events of one CI run, one Pod and one agent
// session across tools. Each field of the environment must reach the API
// message, or the link breaks for the tool that drops it.
func TestInvocationContextCarriesTheEnvironment(t *testing.T) {
	env := environment.Detect(
		environment.WithHostDetectors(
			fixedHostDetector{host: environment.CI{
				Provider:   environment.CIProviderGitHubActions,
				Hosted:     true,
				RunID:      "12345",
				Repository: "safedep/pmg",
				Branch:     "feature",
				CommitSHA:  "abc123",
				Actor:      "octocat",
				PRNumber:   "42",
				Metadata:   map[string]string{"workflow": "CI"},
			}},
			fixedHostDetector{host: environment.Kubernetes{
				Cluster:      "prod-eu",
				Namespace:    "payments",
				WorkloadName: "checkout",
				WorkloadKind: "StatefulSet",
				PodName:      "checkout-0",
				PodUID:       "uid-1",
			}},
		),
		environment.WithAgentDetectors(fixedAgentDetector{agent: environment.Agent{
			Name:      environment.AgentClaudeCode,
			SessionID: "session-1",
		}}),
	)

	got := InvocationContext(env)

	want := controltowerv1.EndpointInvocationContext_builder{
		Ci: controltowerv1.EndpointCIContext_builder{
			Provider:   controltowerv1.EndpointCIProvider_ENDPOINT_CI_PROVIDER_GITHUB_ACTIONS,
			RunId:      "12345",
			Repository: "safedep/pmg",
			Branch:     "feature",
			CommitSha:  "abc123",
			Actor:      "octocat",
			PrNumber:   "42",
			Metadata:   map[string]string{"workflow": "CI"},
		}.Build(),
		Kubernetes: controltowerv1.EndpointKubernetesContext_builder{
			Cluster:      "prod-eu",
			Namespace:    "payments",
			WorkloadName: "checkout",
			WorkloadKind: controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_STATEFUL_SET,
			PodName:      "checkout-0",
			PodUid:       "uid-1",
		}.Build(),
		Agent: controltowerv1.EndpointAgentContext_builder{
			AgentName: "claude-code",
			SessionId: "session-1",
		}.Build(),
	}.Build()
	assert.True(t, proto.Equal(want, got), "got %v", got)
}

// A provider or a workload kind that the API does not list must still send
// the rest of its context, with the enum UNSPECIFIED.
func TestInvocationContextSendsAnUnknownKindAsUnspecified(t *testing.T) {
	env := environment.Detect(environment.WithHostDetectors(
		fixedHostDetector{host: environment.CI{Provider: "gitlab-ci", RunID: "7"}},
		fixedHostDetector{host: environment.Kubernetes{Namespace: "payments", WorkloadKind: "Rollout"}},
	))

	got := InvocationContext(env)

	require.NotNil(t, got.GetCi())
	assert.Equal(t, controltowerv1.EndpointCIProvider_ENDPOINT_CI_PROVIDER_UNSPECIFIED, got.GetCi().GetProvider())
	assert.Equal(t, "7", got.GetCi().GetRunId())
	require.NotNil(t, got.GetKubernetes())
	assert.Equal(t, controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_UNSPECIFIED,
		got.GetKubernetes().GetWorkloadKind())
	assert.Equal(t, "payments", got.GetKubernetes().GetNamespace())
}

func TestInvocationContextOfANilEnvironmentIsEmpty(t *testing.T) {
	got := InvocationContext(nil)

	assert.True(t, proto.Equal(&controltowerv1.EndpointInvocationContext{}, got), "got %v", got)
}

// pmg sends KUBE_WORKLOAD_KIND as the enum of the API. Each kind must map to
// its own value, or SafeDep Cloud shows a workload with the wrong kind.
func TestInvocationContextMapsEachKubernetesWorkloadKind(t *testing.T) {
	cases := map[string]controltowerv1.EndpointKubernetesWorkloadKind{
		"Deployment":  controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_DEPLOYMENT,
		"DaemonSet":   controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_DAEMON_SET,
		"StatefulSet": controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_STATEFUL_SET,
		"Job":         controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_JOB,
		"CronJob":     controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_CRON_JOB,
		"ReplicaSet":  controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_REPLICA_SET,
		"Pod":         controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_POD,
		"daemonset":   controltowerv1.EndpointKubernetesWorkloadKind_ENDPOINT_KUBERNETES_WORKLOAD_KIND_UNSPECIFIED,
	}

	for kind, want := range cases {
		t.Run(kind, func(t *testing.T) {
			env := environment.Detect(environment.WithHostDetectors(
				fixedHostDetector{host: environment.Kubernetes{Namespace: "payments", WorkloadKind: kind}},
			))

			assert.Equal(t, want, InvocationContext(env).GetKubernetes().GetWorkloadKind())
		})
	}
}
