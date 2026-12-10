package environment

import (
	"bytes"
	"errors"
	"testing"

	drylog "github.com/safedep/dry/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A laptop with KUBE_NAMESPACE set for kubectl must not report itself as a
// Pod, and a Pod must be found with or without the service account mount.
func TestDetectFindsKubernetes(t *testing.T) {
	cases := []struct {
		name      string
		env       map[string]string
		hasNSFile bool
		nsFile    string
		wantNil   bool
	}{
		{
			name: "service host detects Kubernetes",
			env:  map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1"},
		},
		{
			name:      "namespace file detects Kubernetes",
			hasNSFile: true,
			nsFile:    "payments",
		},
		{
			name: "explicit namespace and pod detect Kubernetes",
			env:  map[string]string{"KUBE_NAMESPACE": "payments", "KUBE_POD_NAME": "api-0"},
		},
		{
			name: "explicit namespace and workload detect Kubernetes",
			env:  map[string]string{"KUBE_NAMESPACE": "payments", "KUBE_WORKLOAD_NAME": "api"},
		},
		{
			name:    "namespace alone is not an explicit signal",
			env:     map[string]string{"KUBE_NAMESPACE": "payments"},
			wantNil: true,
		},
		{
			name:    "no signal stays outside Kubernetes",
			wantNil: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			setKubernetesNamespaceFile(t, tc.hasNSFile, tc.nsFile)
			setHostname(t, "host-pod", nil)

			_, found := Detect().Kubernetes()
			if tc.wantNil {
				assert.False(t, found)
				return
			}
			require.True(t, found)
		})
	}
}

func TestDetectReadsKubernetesSourcesInOrder(t *testing.T) {
	clearEnv(t)
	t.Setenv("KUBERNETES_SERVICE_HOST", " 10.0.0.1 ")
	t.Setenv("KUBE_CLUSTER_NAME", " prod-eu ")
	t.Setenv("KUBE_NAMESPACE", " env-namespace ")
	t.Setenv("KUBE_WORKLOAD_NAME", " checkout ")
	t.Setenv("KUBE_WORKLOAD_KIND", " Deployment ")
	t.Setenv("KUBE_POD_NAME", " checkout-explicit ")
	t.Setenv("KUBE_POD_UID", " pod-uid ")
	setKubernetesNamespaceFile(t, true, " file-namespace\n")
	setHostname(t, "hostname-pod", nil)

	ctx, found := Detect().Kubernetes()
	require.True(t, found)
	assert.Equal(t, Kubernetes{
		Cluster:      "prod-eu",
		Namespace:    "file-namespace",
		WorkloadName: "checkout",
		WorkloadKind: "Deployment",
		PodName:      "checkout-explicit",
		PodUID:       "pod-uid",
	}, ctx)
}

func TestDetectUsesKubernetesFallbacks(t *testing.T) {
	t.Run("namespace file error uses explicit namespace", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		t.Setenv("KUBE_NAMESPACE", "payments")
		t.Setenv("KUBE_WORKLOAD_NAME", "api")
		setKubernetesNamespaceFile(t, false, "")
		setHostname(t, "api-host", nil)

		ctx, found := Detect().Kubernetes()
		require.True(t, found)
		assert.Equal(t, "payments", ctx.Namespace)
	})

	t.Run("missing pod environment uses hostname", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		t.Setenv("KUBE_WORKLOAD_NAME", "api")
		setKubernetesNamespaceFile(t, true, "payments")
		setHostname(t, "api-host", nil)

		ctx, found := Detect().Kubernetes()
		require.True(t, found)
		assert.Equal(t, "api-host", ctx.PodName)
	})

	t.Run("hostname error leaves pod empty", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		t.Setenv("KUBE_WORKLOAD_NAME", "api")
		setKubernetesNamespaceFile(t, true, "payments")
		setHostname(t, "", errors.New("hostname unavailable"))

		ctx, found := Detect().Kubernetes()
		require.True(t, found)
		assert.Empty(t, ctx.PodName)
	})

	t.Run("the workload name comes from the Pod name", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		setKubernetesNamespaceFile(t, true, "payments")
		setHostname(t, "checkout-75d84f5bdf-x7p9q", nil)

		ctx, found := Detect().Kubernetes()
		require.True(t, found)
		assert.Equal(t, "k8s:payments/checkout", ctx.EndpointID())
	})
	// A DaemonSet Pod has only a random suffix. KUBE_WORKLOAD_KIND keeps a
	// DaemonSet name that ends in a hash-like segment apart from a Deployment.
	t.Run("the workload kind reaches the derivation", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		t.Setenv("KUBE_WORKLOAD_KIND", "DaemonSet")
		setKubernetesNamespaceFile(t, true, "payments")
		setHostname(t, "scanner-bcdfgh-x7p9q", nil)

		ctx, found := Detect().Kubernetes()
		require.True(t, found)
		assert.Equal(t, "k8s:payments/scanner-bcdfgh", ctx.EndpointID())
	})
}

// All replicas of a workload must share one endpoint id, and the id must not
// change on a rollout. A generated suffix that stays in the name would make
// a new endpoint for each Pod.
func TestKubernetesWorkloadName(t *testing.T) {
	cases := []struct {
		name       string
		podName    string
		kind       string
		want       string
		wantStable bool
	}{
		{name: "Deployment", podName: "checkout-75d84f5bdf-x7p9q", want: "checkout", wantStable: true},
		{name: "Deployment all-numeric suffix", podName: "checkout-75d84f5bdf-24567", want: "checkout", wantStable: true},
		{name: "StatefulSet", podName: "database-2", want: "database", wantStable: true},
		{name: "StatefulSet hyphenated", podName: "user-db-2", want: "user-db", wantStable: true},
		{name: "StatefulSet whose name ends in a hash-like segment", podName: "db-245678-0", want: "db-245678", wantStable: true},
		{name: "CronJob", podName: "cleanup-4111706356-x7p9q", want: "cleanup", wantStable: true},
		{name: "indexed Job", podName: "worker-12-x7p9q", want: "worker", wantStable: true},
		{name: "DaemonSet", podName: "scanner-x7p9q", want: "scanner", wantStable: true},
		// With no kind, the Pod name cannot tell these DaemonSets from a CronJob
		// and a Deployment. The kind DaemonSet keeps the whole name.
		{name: "DaemonSet whose name ends in a number, with no kind", podName: "scanner-2026-x7p9q", want: "scanner", wantStable: true},
		{name: "DaemonSet whose name ends in a number", podName: "scanner-2026-x7p9q", kind: "DaemonSet", want: "scanner-2026", wantStable: true},
		{name: "DaemonSet whose name ends in a hash-like segment, with no kind", podName: "scanner-bcdfgh-x7p9q", want: "scanner", wantStable: true},
		{name: "DaemonSet whose name ends in a hash-like segment", podName: "scanner-bcdfgh-x7p9q", kind: "DaemonSet", want: "scanner-bcdfgh", wantStable: true},
		{name: "DaemonSet Pod with no generated suffix", podName: "scanner", kind: "DaemonSet", want: "scanner", wantStable: false},
		{name: "Deployment with its kind", podName: "checkout-75d84f5bdf-x7p9q", kind: "Deployment", want: "checkout", wantStable: true},
		// With no kind, the hash rule takes the StatefulSet name apart.
		{name: "StatefulSet whose name ends in a hash-like segment and a high ordinal, with no kind", podName: "db-245678-24567", want: "db", wantStable: true},
		{name: "StatefulSet whose name ends in a hash-like segment and an ordinal with a 0, with no kind", podName: "db-245678-24570", want: "db-245678", wantStable: true},
		{name: "StatefulSet whose name ends in a hash-like segment and a high ordinal", podName: "db-245678-24567", kind: "StatefulSet", want: "db-245678", wantStable: true},
		{name: "StatefulSet Pod with no ordinal", podName: "db", kind: "StatefulSet", want: "db", wantStable: false},
		{name: "bare Pod", podName: "worker-1", kind: "Pod", want: "worker-1", wantStable: true},
		{name: "bare Pod with a generated-looking suffix", podName: "worker-x7p9q", kind: "Pod", want: "worker-x7p9q", wantStable: true},
		{name: "bare Pod with no name", podName: "", kind: "Pod", want: "", wantStable: false},
		{name: "bare name", podName: "unusualpod", want: "unusualpod", wantStable: false},
		{name: "unrecognized suffix", podName: "my-pod", want: "my-pod", wantStable: false},
		{name: "vowel word suffix stays whole", podName: "redis-cache", want: "redis-cache", wantStable: false},
		{name: "empty", podName: "", want: "", wantStable: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, stable := kubernetesWorkloadName(tc.podName, tc.kind)
			assert.Equal(t, tc.want, name)
			assert.Equal(t, tc.wantStable, stable)
		})
	}
}

func TestDetectWarnsOnAnUnstableWorkloadName(t *testing.T) {
	cases := []struct {
		name         string
		podName      string
		workloadName string
		wantWorkload string
		wantWarning  bool
	}{
		{name: "full pod-name fallback warns and names KUBE_WORKLOAD_NAME", podName: "my-pod", wantWorkload: "my-pod", wantWarning: true},
		{name: "recognized suffix does not warn", podName: "checkout-75d84f5bdf-x7p9q", wantWorkload: "checkout"},
		{name: "explicit workload does not warn", podName: "my-pod", workloadName: "checkout", wantWorkload: "checkout"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
			t.Setenv("KUBE_POD_NAME", tc.podName)
			t.Setenv("KUBE_WORKLOAD_NAME", tc.workloadName)
			setKubernetesNamespaceFile(t, true, "payments")

			var logs bytes.Buffer
			restore := drylog.SwapGlobalForTest(&logs)
			defer restore()

			ctx, found := Detect().Kubernetes()
			require.True(t, found)
			assert.Equal(t, tc.wantWorkload, ctx.WorkloadName)
			if tc.wantWarning {
				assert.Contains(t, logs.String(), "KUBE_WORKLOAD_NAME")
			} else {
				assert.Empty(t, logs.String())
			}
		})
	}
}

func TestKubernetesEndpointID(t *testing.T) {
	cases := []struct {
		name string
		ctx  Kubernetes
		want string
	}{
		{"namespace and workload", Kubernetes{Namespace: "payments", WorkloadName: "checkout"}, "k8s:payments/checkout"},
		{"with a cluster", Kubernetes{Cluster: "prod-eu", Namespace: "payments", WorkloadName: "checkout"}, "k8s:prod-eu/payments/checkout"},
		{"a slash in the cluster", Kubernetes{Cluster: "prod/eu", Namespace: "payments", WorkloadName: "checkout"}, "k8s:prod%2Feu/payments/checkout"},
		{"an underscore in the cluster stays apart from a slash", Kubernetes{Cluster: "prod_eu", Namespace: "payments", WorkloadName: "checkout"}, "k8s:prod_eu/payments/checkout"},
		{"an escaped slash in the cluster stays apart from a slash", Kubernetes{Cluster: "prod%2Feu", Namespace: "payments", WorkloadName: "checkout"}, "k8s:prod%252Feu/payments/checkout"},
		// KUBE_NAMESPACE and KUBE_WORKLOAD_NAME are free text too. Without the
		// escape, namespace a/b with no cluster and cluster a with namespace b
		// would share one id.
		{"a slash in the namespace", Kubernetes{Namespace: "a/b", WorkloadName: "checkout"}, "k8s:a%2Fb/checkout"},
		{"a slash in the workload", Kubernetes{Namespace: "a", WorkloadName: "b/checkout"}, "k8s:a/b%2Fcheckout"},
		{"the cluster form stays apart from a slash in the namespace", Kubernetes{Cluster: "a", Namespace: "b", WorkloadName: "checkout"}, "k8s:a/b/checkout"},
		{"no workload", Kubernetes{Namespace: "payments"}, ""},
		{"no namespace", Kubernetes{WorkloadName: "checkout"}, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.ctx.EndpointID())
		})
	}
}
