package endpointsync

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/safedep/dry/log"
)

// KubernetesContext describes the Kubernetes Pod that the process runs in.
type KubernetesContext struct {
	Cluster      string
	Namespace    string
	WorkloadName string
	WorkloadKind string
	PodName      string
	PodUID       string
}

// Kubernetes runtime seams. Tests point them at temp files and fixed names.
var (
	kubernetesNamespacePath = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
	kubernetesHostname      = os.Hostname
)

// Kubernetes builds the pod-template hash and the five-character Pod suffix
// from one reduced alphabet with no vowels and no 0, 1 or 3, so a random
// tail never spells a word. The patterns use that alphabet, so a word
// segment such as "cache" does not look like a generated suffix.
var (
	kubernetesGeneratedAlphabet  = `bcdfghjklmnpqrstvwxz2456789`
	kubernetesOrdinalPattern     = regexp.MustCompile(`^\d+$`)
	kubernetesPodTemplateHash    = regexp.MustCompile(`^[` + kubernetesGeneratedAlphabet + `]{6,10}$`)
	kubernetesGeneratedPodSuffix = regexp.MustCompile(`^[` + kubernetesGeneratedAlphabet + `]{5}$`)
)

// DetectKubernetesContext returns the Kubernetes context of the process, or
// nil outside Kubernetes. The service account namespace file wins over
// KUBE_NAMESPACE. KUBE_POD_NAME wins over the host name. KUBE_WORKLOAD_NAME
// wins over the name that it derives from the Pod name. A namespace alone is
// not enough to detect Kubernetes, because a person can set KUBE_NAMESPACE
// for kubectl on a laptop.
func DetectKubernetesContext() *KubernetesContext {
	env := func(key string) string {
		return strings.TrimSpace(os.Getenv(key))
	}

	fileNamespace := ""
	if data, err := os.ReadFile(kubernetesNamespacePath); err == nil {
		fileNamespace = strings.TrimSpace(string(data))
	}

	namespace := fileNamespace
	if namespace == "" {
		namespace = env("KUBE_NAMESPACE")
	}

	explicitContext := namespace != "" &&
		(env("KUBE_POD_NAME") != "" || env("KUBE_WORKLOAD_NAME") != "")
	if env("KUBERNETES_SERVICE_HOST") == "" && fileNamespace == "" && !explicitContext {
		return nil
	}

	podName := env("KUBE_POD_NAME")
	if podName == "" {
		if hostname, err := kubernetesHostname(); err == nil {
			podName = strings.TrimSpace(hostname)
		}
	}

	workloadName := env("KUBE_WORKLOAD_NAME")
	if workloadName == "" {
		derived, stable := kubernetesWorkloadName(podName)
		workloadName = derived
		if !stable {
			log.Warnf("Cannot derive a stable Kubernetes workload name from Pod %q. Set KUBE_WORKLOAD_NAME.", podName)
		}
	}

	return &KubernetesContext{
		Cluster:      env("KUBE_CLUSTER_NAME"),
		Namespace:    namespace,
		WorkloadName: workloadName,
		WorkloadKind: env("KUBE_WORKLOAD_KIND"),
		PodName:      podName,
		PodUID:       env("KUBE_POD_UID"),
	}
}

var clusterEscaper = strings.NewReplacer("%", "%25", "/", "%2F")

// EndpointID returns "k8s:<cluster>/<namespace>/<workload>", or
// "k8s:<namespace>/<workload>" with no cluster name. All replicas of one
// workload share the id, so they show as one endpoint. It returns empty for
// a nil context or with no namespace or workload, so that the caller falls
// back to the machine id.
func (c *KubernetesContext) EndpointID() string {
	if c == nil || c.Namespace == "" || c.WorkloadName == "" {
		return ""
	}
	if c.Cluster != "" {
		// KUBE_CLUSTER_NAME is free text from the operator. A "/" in it
		// would make the id ambiguous against the form with no cluster.
		// A namespace and a workload name cannot hold a "/". The escape
		// keeps two different cluster names apart, such as prod/eu and
		// prod_eu, and leaves a usual cluster name as it is.
		return fmt.Sprintf("k8s:%s/%s/%s", clusterEscaper.Replace(c.Cluster), c.Namespace, c.WorkloadName)
	}
	return fmt.Sprintf("k8s:%s/%s", c.Namespace, c.WorkloadName)
}

// kubernetesWorkloadName derives a stable workload name from a Pod name. It
// removes generated controller suffixes in a fixed order. The second result
// reports whether a known suffix was recognized. With no match it returns
// the full Pod name and false, so that the caller can warn and still make an
// endpoint id.
//
// The rules for two segments run before the rule for one ordinal. A
// Deployment Pod is <workload>-<pod-template-hash>-<random5>, and the random
// suffix can be all digits. The ordinal rule would remove only that suffix
// and keep the hash, which changes on each rollout. The hash rule needs the
// random suffix too: a StatefulSet named db-245678 has the Pod db-245678-0,
// and without that check the StatefulSets db-245678 and db-245679 would
// both get the workload name db.
//
// The rule for an ordinal and a random suffix is for a CronJob Pod
// <cronjob>-<scheduled time>-<random5> and an indexed Job Pod
// <job>-<index>-<random5>. A DaemonSet whose name ends in a number, such as
// scanner-2026, has Pods of the same form, and the Pod name cannot tell the
// two apart. Such a DaemonSet gets the name scanner and shares it with
// scanner-2027. It must set KUBE_WORKLOAD_NAME.
func kubernetesWorkloadName(podName string) (string, bool) {
	segments := strings.Split(podName, "-")
	last := len(segments) - 1

	switch {
	case len(segments) >= 3 && kubernetesPodTemplateHash.MatchString(segments[last-1]) && kubernetesGeneratedPodSuffix.MatchString(segments[last]):
		return strings.Join(segments[:last-1], "-"), true
	case len(segments) >= 3 && kubernetesOrdinalPattern.MatchString(segments[last-1]) && kubernetesGeneratedPodSuffix.MatchString(segments[last]):
		return strings.Join(segments[:last-1], "-"), true
	case len(segments) >= 2 && kubernetesOrdinalPattern.MatchString(segments[last]):
		return strings.Join(segments[:last], "-"), true
	case len(segments) >= 2 && kubernetesGeneratedPodSuffix.MatchString(segments[last]):
		return strings.Join(segments[:last], "-"), true
	default:
		return podName, false
	}
}
