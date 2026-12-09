package environment

import (
	"os"
	"regexp"
	"strings"
)

// CIProvider names a CI service.
type CIProvider string

// CIProviderGitHubActions is GitHub Actions.
const CIProviderGitHubActions CIProvider = "github-actions"

// CI is a job on a CI runner.
type CI struct {
	Provider CIProvider
	// Hosted reports whether the job runs on a runner of the provider that
	// lives for one job, and not on a self-hosted runner.
	Hosted     bool
	RunID      string
	Repository string
	Branch     string
	CommitSHA  string
	Actor      string
	PRNumber   string
	// Metadata holds the values of the provider that have no field, such as
	// the workflow and the job of GitHub Actions.
	Metadata map[string]string
}

// Kind returns HostKindCI.
func (c CI) Kind() HostKind { return HostKindCI }

// EndpointID returns "<prefix>:<repository>" on a hosted runner, such as
// "gh:safedep/vet". The machine id of a hosted runner changes on each job,
// so each job would make a new endpoint. A self-hosted runner gets no id: it
// is a persistent machine with a stable machine id, and it builds many
// repositories. An ephemeral self-hosted fleet sets SAFEDEP_ENDPOINT_ID.
func (c CI) EndpointID() string {
	p, ok := ciProviders[c.Provider]
	if !ok || !c.Hosted || c.Repository == "" {
		return ""
	}
	return p.idPrefix + ":" + c.Repository
}

// ciProvider is one CI service that dry knows. A new provider is a new entry
// in ciProviders and in ciProviderOrder.
type ciProvider struct {
	// idPrefix starts the endpoint id of a hosted runner. It must not change,
	// because SafeDep Cloud stores the endpoints under the id.
	idPrefix string
	// read returns the job, or false outside the provider.
	read func() (CI, bool)
}

var ciProviders = map[CIProvider]ciProvider{
	CIProviderGitHubActions: {idPrefix: "gh", read: readGitHubActions},
}

// ciProviderOrder fixes the order of detection. A map has no order.
var ciProviderOrder = []CIProvider{CIProviderGitHubActions}

type ciDetector struct{}

func (ciDetector) DetectHost() (Host, bool) {
	for _, name := range ciProviderOrder {
		if ci, ok := ciProviders[name].read(); ok {
			return ci, true
		}
	}
	return nil, false
}

var githubPRRef = regexp.MustCompile(`^refs/pull/(\d+)/merge$`)

// githubMetadata maps the metadata keys to the variables of GitHub Actions.
var githubMetadata = []struct{ key, variable string }{
	{"workflow", "GITHUB_WORKFLOW"},
	{"job", "GITHUB_JOB"},
	{"run_attempt", "GITHUB_RUN_ATTEMPT"},
	{"run_number", "GITHUB_RUN_NUMBER"},
	{"event_name", "GITHUB_EVENT_NAME"},
	{"runner_environment", "RUNNER_ENVIRONMENT"},
	{"server_url", "GITHUB_SERVER_URL"},
}

func readGitHubActions() (CI, bool) {
	if os.Getenv("GITHUB_ACTIONS") == "" || os.Getenv("GITHUB_RUN_ID") == "" {
		return CI{}, false
	}

	branch := os.Getenv("GITHUB_HEAD_REF")
	if branch == "" {
		branch = os.Getenv("GITHUB_REF_NAME")
	}

	prNumber := ""
	if m := githubPRRef.FindStringSubmatch(os.Getenv("GITHUB_REF")); len(m) == 2 {
		prNumber = m[1]
	}

	metadata := map[string]string{}
	for _, e := range githubMetadata {
		if v := os.Getenv(e.variable); v != "" {
			metadata[e.key] = v
		}
	}
	// The host name of a hosted runner names the runner of the job.
	if hostname, err := os.Hostname(); err == nil && hostname != "" {
		metadata["hostname"] = hostname
	}

	return CI{
		Provider:   CIProviderGitHubActions,
		Hosted:     strings.EqualFold(os.Getenv("RUNNER_ENVIRONMENT"), "github-hosted"),
		RunID:      os.Getenv("GITHUB_RUN_ID"),
		Repository: os.Getenv("GITHUB_REPOSITORY"),
		Branch:     branch,
		CommitSHA:  os.Getenv("GITHUB_SHA"),
		Actor:      os.Getenv("GITHUB_ACTOR"),
		PRNumber:   prNumber,
		Metadata:   metadata,
	}, true
}
