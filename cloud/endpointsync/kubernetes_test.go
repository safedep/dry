package endpointsync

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
func TestDetectKubernetesContextDetection(t *testing.T) {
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
			clearEndpointIDEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			setKubernetesNamespaceFile(t, tc.hasNSFile, tc.nsFile)
			setKubernetesHostname(t, "host-pod", nil)

			ctx := DetectKubernetesContext()
			if tc.wantNil {
				assert.Nil(t, ctx)
				return
			}
			require.NotNil(t, ctx)
		})
	}
}

func TestDetectKubernetesContextSourcePrecedence(t *testing.T) {
	clearEndpointIDEnv(t)
	t.Setenv("KUBERNETES_SERVICE_HOST", " 10.0.0.1 ")
	t.Setenv("KUBE_CLUSTER_NAME", " prod-eu ")
	t.Setenv("KUBE_NAMESPACE", " env-namespace ")
	t.Setenv("KUBE_WORKLOAD_NAME", " checkout ")
	t.Setenv("KUBE_WORKLOAD_KIND", " Deployment ")
	t.Setenv("KUBE_POD_NAME", " checkout-explicit ")
	t.Setenv("KUBE_POD_UID", " pod-uid ")
	setKubernetesNamespaceFile(t, true, " file-namespace\n")
	setKubernetesHostname(t, "hostname-pod", nil)

	ctx := DetectKubernetesContext()
	require.NotNil(t, ctx)
	assert.Equal(t, KubernetesContext{
		Cluster:      "prod-eu",
		Namespace:    "file-namespace",
		WorkloadName: "checkout",
		WorkloadKind: "Deployment",
		PodName:      "checkout-explicit",
		PodUID:       "pod-uid",
	}, *ctx)
}

func TestDetectKubernetesContextUsesFallbacks(t *testing.T) {
	t.Run("namespace file error uses explicit namespace", func(t *testing.T) {
		clearEndpointIDEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		t.Setenv("KUBE_NAMESPACE", "payments")
		t.Setenv("KUBE_WORKLOAD_NAME", "api")
		setKubernetesNamespaceFile(t, false, "")
		setKubernetesHostname(t, "api-host", nil)

		ctx := DetectKubernetesContext()
		require.NotNil(t, ctx)
		assert.Equal(t, "payments", ctx.Namespace)
	})

	t.Run("missing pod environment uses hostname", func(t *testing.T) {
		clearEndpointIDEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		t.Setenv("KUBE_WORKLOAD_NAME", "api")
		setKubernetesNamespaceFile(t, true, "payments")
		setKubernetesHostname(t, "api-host", nil)

		ctx := DetectKubernetesContext()
		require.NotNil(t, ctx)
		assert.Equal(t, "api-host", ctx.PodName)
	})

	t.Run("hostname error leaves pod empty", func(t *testing.T) {
		clearEndpointIDEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		t.Setenv("KUBE_WORKLOAD_NAME", "api")
		setKubernetesNamespaceFile(t, true, "payments")
		setKubernetesHostname(t, "", errors.New("hostname unavailable"))

		ctx := DetectKubernetesContext()
		require.NotNil(t, ctx)
		assert.Empty(t, ctx.PodName)
	})

	t.Run("the workload name comes from the Pod name", func(t *testing.T) {
		clearEndpointIDEnv(t)
		t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
		setKubernetesNamespaceFile(t, true, "payments")
		setKubernetesHostname(t, "checkout-75d84f5bdf-x7p9q", nil)

		ctx := DetectKubernetesContext()
		require.NotNil(t, ctx)
		assert.Equal(t, "k8s:payments/checkout", ctx.EndpointID())
	})
}

// All replicas of a workload must share one endpoint id, and the id must not
// change on a rollout. A generated suffix that stays in the name would make
// a new endpoint for each Pod.
func TestKubernetesWorkloadName(t *testing.T) {
	cases := []struct {
		name       string
		podName    string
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
		// The Pod name cannot tell this DaemonSet from a CronJob scanner. Such a
		// DaemonSet sets KUBE_WORKLOAD_NAME.
		{name: "DaemonSet whose name ends in a number", podName: "scanner-2026-x7p9q", want: "scanner", wantStable: true},
		{name: "DaemonSet", podName: "scanner-x7p9q", want: "scanner", wantStable: true},
		{name: "bare name", podName: "unusualpod", want: "unusualpod", wantStable: false},
		{name: "unrecognized suffix", podName: "my-pod", want: "my-pod", wantStable: false},
		{name: "vowel word suffix stays whole", podName: "redis-cache", want: "redis-cache", wantStable: false},
		{name: "empty", podName: "", want: "", wantStable: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, stable := kubernetesWorkloadName(tc.podName)
			assert.Equal(t, tc.want, name)
			assert.Equal(t, tc.wantStable, stable)
		})
	}
}

func TestDetectKubernetesContextWarns(t *testing.T) {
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
			clearEndpointIDEnv(t)
			t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
			t.Setenv("KUBE_POD_NAME", tc.podName)
			t.Setenv("KUBE_WORKLOAD_NAME", tc.workloadName)
			setKubernetesNamespaceFile(t, true, "payments")

			var logs bytes.Buffer
			restore := drylog.SwapGlobalForTest(&logs)
			defer restore()

			ctx := DetectKubernetesContext()
			require.NotNil(t, ctx)
			assert.Equal(t, tc.wantWorkload, ctx.WorkloadName)
			if tc.wantWarning {
				assert.Contains(t, logs.String(), "KUBE_WORKLOAD_NAME")
			} else {
				assert.Empty(t, logs.String())
			}
		})
	}
}

func TestKubernetesContextEndpointID(t *testing.T) {
	cases := []struct {
		name string
		ctx  *KubernetesContext
		want string
	}{
		{"namespace and workload", &KubernetesContext{Namespace: "payments", WorkloadName: "checkout"}, "k8s:payments/checkout"},
		{"with a cluster", &KubernetesContext{Cluster: "prod-eu", Namespace: "payments", WorkloadName: "checkout"}, "k8s:prod-eu/payments/checkout"},
		{"a slash in the cluster", &KubernetesContext{Cluster: "prod/eu", Namespace: "payments", WorkloadName: "checkout"}, "k8s:prod%2Feu/payments/checkout"},
		{"an underscore in the cluster stays apart from a slash", &KubernetesContext{Cluster: "prod_eu", Namespace: "payments", WorkloadName: "checkout"}, "k8s:prod_eu/payments/checkout"},
		{"an escaped slash in the cluster stays apart from a slash", &KubernetesContext{Cluster: "prod%2Feu", Namespace: "payments", WorkloadName: "checkout"}, "k8s:prod%252Feu/payments/checkout"},
		{"no workload", &KubernetesContext{Namespace: "payments"}, ""},
		{"no namespace", &KubernetesContext{WorkloadName: "checkout"}, ""},
		{"nil", nil, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.ctx.EndpointID())
		})
	}
}
