package environment

import (
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/safedep/dry/log"
)

// Kubernetes is the Kubernetes Pod that the process runs in. The fields come
// from the service account mount, the host name and the KUBE_* variables of
// the Pod spec.
type Kubernetes struct {
	Cluster      string
	Namespace    string
	WorkloadName string
	WorkloadKind string
	PodName      string
	PodUID       string
}

// kubernetesNamespacePath is a seam. Tests point it at a temp file.
var kubernetesNamespacePath = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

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

// Kind returns HostKindKubernetes.
func (k Kubernetes) Kind() HostKind { return HostKindKubernetes }

type kubernetesDetector struct{}

// DetectHost finds the Pod. The service account namespace file wins over
// KUBE_NAMESPACE. KUBE_POD_NAME wins over the host name. KUBE_WORKLOAD_NAME
// wins over the name that it derives from the Pod name. A namespace alone is
// not enough to detect Kubernetes, because a person can set KUBE_NAMESPACE
// for kubectl on a laptop.
func (kubernetesDetector) DetectHost() (Host, bool) {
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
		return nil, false
	}

	podName := env("KUBE_POD_NAME")
	if podName == "" {
		if name, err := hostname(); err == nil {
			podName = strings.TrimSpace(name)
		}
	}

	workloadKind := env("KUBE_WORKLOAD_KIND")
	workloadName := env("KUBE_WORKLOAD_NAME")
	if workloadName == "" {
		derived, stable := kubernetesWorkloadName(podName, workloadKind)
		workloadName = derived
		if !stable {
			log.Warnf("Cannot derive a stable Kubernetes workload name from Pod %q. Set KUBE_WORKLOAD_NAME.", podName)
		}
	}

	return Kubernetes{
		Cluster:      env("KUBE_CLUSTER_NAME"),
		Namespace:    namespace,
		WorkloadName: workloadName,
		WorkloadKind: workloadKind,
		PodName:      podName,
		PodUID:       env("KUBE_POD_UID"),
	}, true
}

// kubernetesIDEscaper escapes each part of the endpoint id. The variables
// KUBE_CLUSTER_NAME, KUBE_NAMESPACE and KUBE_WORKLOAD_NAME are free text, and
// a "/" in one of them would make two different workloads share one id. The
// escape also escapes its own "%", so prod/eu and prod%2Feu stay apart. A
// usual name has neither character and keeps its id.
var kubernetesIDEscaper = strings.NewReplacer("%", "%25", "/", "%2F")

// EndpointID returns "k8s:<cluster>/<namespace>/<workload>", or
// "k8s:<namespace>/<workload>" with no cluster name. All replicas of one
// workload share the id, so they show as one endpoint. It returns empty with
// no namespace or workload, so that the machine id applies.
func (k Kubernetes) EndpointID() string {
	if k.Namespace == "" || k.WorkloadName == "" {
		return ""
	}
	namespace := kubernetesIDEscaper.Replace(k.Namespace)
	workload := kubernetesIDEscaper.Replace(k.WorkloadName)
	if k.Cluster != "" {
		return fmt.Sprintf("k8s:%s/%s/%s", kubernetesIDEscaper.Replace(k.Cluster), namespace, workload)
	}
	return fmt.Sprintf("k8s:%s/%s", namespace, workload)
}

// kubernetesWorkloadName derives a stable workload name from a Pod name and
// the workload kind. It removes generated controller suffixes in a fixed
// order. The second result reports whether a known suffix was recognized.
// With no match it returns the full Pod name and false, so that the caller
// can warn and still make an endpoint id.
//
// A DaemonSet Pod is <daemonset>-<random5>. With the kind DaemonSet, only
// that rule applies. A DaemonSet name can end in a segment that looks like a
// pod-template hash or a number, such as scanner-bcdfgh or scanner-2026, and
// the rules for two segments would remove it.
//
// A StatefulSet Pod is <statefulset>-<ordinal>. With the kind StatefulSet,
// only the ordinal rule applies, so the StatefulSet db-245678 with the Pod
// db-245678-24567 keeps its whole name. A bare Pod has no controller, and
// with the kind Pod the Pod name is the workload name.
//
// With another kind or no kind, the rules for two segments run before the
// rule for one ordinal. A Deployment Pod is
// <workload>-<pod-template-hash>-<random5>, and the random suffix can be all
// digits. The ordinal rule would remove only that suffix and keep the hash,
// which changes on each rollout. The hash rule needs the random suffix too:
// a StatefulSet named db-245678 has the Pod db-245678-0, and without that
// check the StatefulSets db-245678 and db-245679 would both get the workload
// name db.
//
// The rule for an ordinal and a random suffix is for a CronJob Pod
// <cronjob>-<scheduled time>-<random5> and an indexed Job Pod
// <job>-<index>-<random5>.
//
// With no kind, the Pod name of a DaemonSet whose name ends in a hash-like
// segment or a number has the form of a Deployment Pod or a CronJob Pod. So
// has a Pod of a StatefulSet with such a name when its ordinal has five
// characters of the generated alphabet. Such a workload must set
// KUBE_WORKLOAD_KIND or KUBE_WORKLOAD_NAME.
func kubernetesWorkloadName(podName, kind string) (string, bool) {
	segments := strings.Split(podName, "-")
	last := len(segments) - 1

	switch kind {
	case "Pod":
		return podName, podName != ""
	case "DaemonSet":
		if len(segments) >= 2 && kubernetesGeneratedPodSuffix.MatchString(segments[last]) {
			return strings.Join(segments[:last], "-"), true
		}
		return podName, false
	case "StatefulSet":
		if len(segments) >= 2 && kubernetesOrdinalPattern.MatchString(segments[last]) {
			return strings.Join(segments[:last], "-"), true
		}
		return podName, false
	}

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
